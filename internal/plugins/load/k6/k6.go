// Package k6 sends traffic with the k6 program, as a child process of whoever
// runs the experiment (design §15.2), and dies with it.
package k6

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

//go:embed script.js
var script []byte

const (
	requestTimeout = 5 * time.Second
	readyWithin    = 30 * time.Second // thousands of workers take a few seconds

	statusInitialized = 4 // k6's number for "every worker is ready, the test is paused"
)

// finishWithin is how long open requests may take after Stop. Tests shrink it.
var finishWithin = requestTimeout

// workers is how many requests may wait for an answer at once. With room for
// every request to run into its timeout, k6 sends too little only when it runs
// out of CPU itself, never because the service is slow.
func workers(rate int) int { return rate*11/2 + 5 }

// Generator starts k6. The zero value is ready to use.
type Generator struct {
	Path string // the program; "" = k6 from the PATH
}

func (g Generator) Start(ctx context.Context, p plugins.LoadPlan) (plugins.LoadStream, error) {
	path := g.Path
	if path == "" {
		var err error
		if path, err = exec.LookPath("k6"); err != nil {
			return nil, errors.New("the program k6 was not found: it is part of the chaosctl image, or install it and add it to the PATH")
		}
	}
	addr, err := freeAddress()
	if err != nil {
		return nil, err
	}
	type stage struct {
		Target   int    `json:"target"`
		Duration string `json:"duration"`
	}
	stages := make([]stage, len(p.Stages))
	for i, s := range p.Stages {
		stages[i] = stage{s.Rate, strconv.FormatInt(s.For.Milliseconds(), 10) + "ms"}
	}
	b, err := json.Marshal(stages)
	if err != nil {
		return nil, err
	}
	args := []string{"run", "--quiet", "--no-usage-report", "--summary-mode=disabled", "--address", addr,
		"-e", "TARGET=" + p.URL, "-e", "STAGES=" + string(b),
		"-e", "WORKERS=" + strconv.Itoa(workers(p.Highest())), "-e", "TIMEOUT_MS=" + strconv.FormatInt(requestTimeout.Milliseconds(), 10)}
	if p.Paused {
		args = append(args, "--paused")
	}
	s := &stream{addr: addr, done: make(chan struct{}), halted: make(chan struct{})}
	s.cmd = exec.Command(path, append(args, "-")...)
	s.cmd.Stdin = bytes.NewReader(script)
	s.cmd.Stdout, s.cmd.Stderr = &s.out, &s.out
	s.cmd.Env = environment()
	s.cmd.WaitDelay = time.Second
	s.cmd.SysProcAttr = untilParentDies()
	started := make(chan error)
	go func() {
		// On Linux, k6 is killed when the thread that started it ends. So this
		// one stays until k6 is gone.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := s.cmd.Start(); err != nil {
			started <- fmt.Errorf("start k6: %w", err)
			return
		}
		err := tie(s.cmd.Process)
		if err != nil {
			err = fmt.Errorf("k6 would go on if this program is killed: %w", err)
			_ = s.cmd.Process.Kill()
		}
		started <- err
		_ = s.cmd.Wait()
		close(s.done)
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	if err := s.ready(ctx); err != nil {
		_ = s.cmd.Process.Kill() // it has sent nothing worth waiting for
		<-s.done
		return nil, err
	}
	return s, nil
}

// environment is all k6 gets to see: never the agent's token or the database
// password. Windows programs need SYSTEMROOT to open a connection.
func environment() []string {
	env := []string{"K6_NO_USAGE_REPORT=true", "K6_AUTO_EXTENSION_RESOLUTION=false"}
	for _, k := range []string{"SYSTEMROOT", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func freeAddress() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("find a free port for k6: %w", err)
	}
	defer l.Close()
	return l.Addr().String(), nil
}

type stream struct {
	addr string
	cmd  *exec.Cmd
	out  tail
	done chan struct{} // closed when the process has ended

	halted chan struct{} // closed by Stop
	once   sync.Once
}

// ready waits until k6 has its workers and sends, or waits for Resume.
func (s *stream) ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, readyWithin)
	defer cancel()
	for {
		var st struct {
			Data struct {
				Attributes struct {
					Running bool `json:"running"`
					Paused  bool `json:"paused"`
					Status  int  `json:"status"`
				} `json:"attributes"`
			} `json:"data"`
		}
		err := s.call(ctx, http.MethodGet, "/v1/status", nil, &st)
		a := st.Data.Attributes
		if err == nil && (a.Running || a.Paused && a.Status >= statusInitialized) {
			return nil
		}
		select {
		case <-s.done:
			return s.ended()
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("k6 was not ready within %s", readyWithin)
			}
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *stream) Resume(ctx context.Context) error {
	return s.call(ctx, http.MethodPatch, "/v1/status", []byte(`{"data":{"type":"status","id":"default","attributes":{"paused":false}}}`), nil)
}

func (s *stream) Stats(ctx context.Context) (plugins.LoadStats, error) {
	var in struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Sample map[string]float64 `json:"sample"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := s.call(ctx, http.MethodGet, "/v1/metrics", nil, &in); err != nil {
		return plugins.LoadStats{}, err
	}
	m := map[string]map[string]float64{}
	for _, d := range in.Data {
		m[d.ID] = d.Attributes.Sample
	}
	sent := m["http_reqs"]["count"] // a metric without a value yet is missing: 0
	return plugins.LoadStats{
		Sent: int64(sent), Dropped: int64(m["dropped_iterations"]["count"]),
		Failed: int64(math.Round(m["http_req_failed"]["rate"] * sent)), TotalMs: m["http_req_duration"]["avg"] * sent,
	}, nil
}

// Stop freezes k6, so it sends nothing more, while the system still accepts the
// answers to its open requests. Then it kills it: k6 has no way of its own to
// stop without cutting them off. Where a process can't be frozen it is killed
// at once.
func (s *stream) Stop() <-chan struct{} {
	s.once.Do(func() {
		close(s.halted)
		if !freeze(s.cmd.Process) {
			_ = s.cmd.Process.Kill()
			return
		}
		go func() {
			select {
			case <-s.done:
			case <-time.After(finishWithin):
				_ = s.cmd.Process.Kill()
			}
		}()
	})
	return s.done
}

func (s *stream) ended() error {
	if o := s.out.String(); o != "" {
		return fmt.Errorf("%w: %s", plugins.ErrLoadEnded, o)
	}
	return plugins.ErrLoadEnded
}

var client = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}

func (s *stream) call(ctx context.Context, method, path string, body []byte, out any) error {
	select {
	case <-s.done:
		return s.ended()
	case <-s.halted: // it can't answer any more
		return plugins.ErrLoadEnded
	default:
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+s.addr+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		select {
		case <-s.done: // it ended while we asked
			return s.ended()
		default:
			return fmt.Errorf("ask k6: %w", err)
		}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("ask k6: %s", res.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// tail keeps the last lines k6 wrote, for the reason of a failed run. A warning
// per failed request is left out: thousands of them would push the reason away,
// and they name the address, which testers don't get to see.
type tail struct {
	mu   sync.Mutex
	b    []byte
	line []byte // not complete yet
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.line = append(t.line, p...)
	for {
		i := bytes.IndexByte(t.line, '\n')
		if i < 0 {
			break
		}
		t.add(t.line[:i+1])
		t.line = t.line[i+1:]
	}
	return len(p), nil
}

func (t *tail) add(line []byte) {
	if !bytes.Contains(line, []byte("Request Failed")) {
		t.b = append(t.b, line...)
		t.b = t.b[max(0, len(t.b)-500):]
	}
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.add(t.line)
	t.line = nil
	return strings.Join(strings.Fields(strings.ToValidUTF8(string(t.b), "")), " ")
}
