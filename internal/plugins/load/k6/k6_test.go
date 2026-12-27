package k6

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// The test program plays k6 when it is started like k6.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "run" {
		fakeK6(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "parent" {
		s, err := Generator{Path: os.Args[0]}.Start(context.Background(), plan)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println(s.(*stream).addr)
		select {}
	}
	finishWithin = 200 * time.Millisecond
	os.Exit(m.Run())
}

func TestK6DiesWithTheProgramThatStartedIt(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("not possible here")
	}
	parent := exec.Command(os.Args[0], "parent")
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	alive := func() bool {
		res, err := client.Get("http://" + strings.TrimSpace(addr) + "/v1/status")
		if err != nil {
			return false
		}
		return res.Body.Close() == nil
	}
	if !alive() {
		t.Fatalf("k6 does not run: %s", addr)
	}
	_ = parent.Process.Kill() // no chance to clean up
	_ = parent.Wait()
	for end := time.Now().Add(5 * time.Second); alive(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("k6 goes on without anyone watching it")
		}
	}
}

func fakeK6(args []string) {
	addr, vars, paused := "", map[string]string{}, false
	for i, a := range args {
		switch a {
		case "--address":
			addr = args[i+1]
		case "-e":
			k, v, _ := strings.Cut(args[i+1], "=")
			vars[k] = v
		case "--paused":
			paused = true
		}
	}
	src, _ := io.ReadAll(os.Stdin)
	if vars["TARGET"] == "http://broken/" {
		fmt.Fprintln(os.Stderr, "level=error msg=\"something is wrong\"")
		os.Exit(107)
	}
	http.HandleFunc("PATCH /v1/status", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		paused = !strings.Contains(string(b), `"paused":false`)
	})
	http.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		status := 7
		if paused {
			status = 4
		}
		fmt.Fprintf(w, `{"data":{"attributes":{"status":%d,"paused":%v,"running":%v}}}`, status, paused, !paused)
	})
	http.HandleFunc("GET /v1/metrics", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"http_reqs","attributes":{"sample":{"count":200,"rate":10}}},{"id":"http_req_failed","attributes":{"sample":{"rate":0.25}}},
			{"id":"http_req_duration","attributes":{"sample":{"avg":30,"p(95)":80}}},{"id":"dropped_iterations","attributes":{"sample":{"count":3,"rate":1}}}]}`)
	})
	http.HandleFunc("GET /seen", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"vars": vars, "env": os.Environ(), "script": string(src), "args": args})
	})
	http.HandleFunc("GET /die", func(http.ResponseWriter, *http.Request) { fmt.Fprintln(os.Stderr, "out of memory"); os.Exit(1) })
	_ = http.ListenAndServe(addr, nil)
}

func start(t *testing.T, p plugins.LoadPlan) *stream {
	t.Helper()
	s, err := Generator{Path: os.Args[0]}.Start(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { <-s.Stop() })
	return s.(*stream)
}

var plan = plugins.LoadPlan{URL: "http://gateway:8080/work", Stages: []plugins.LoadStage{{Rate: 100, For: 10 * time.Second}, {Rate: 100, For: time.Minute}}}

func TestK6GetsThePlanAndNoSecrets(t *testing.T) {
	t.Setenv("CHAOS_AGENT_TOKEN", "very-secret")
	s := start(t, plan)
	var seen struct {
		Vars      map[string]string
		Env, Args []string
		Script    string
	}
	if err := s.call(context.Background(), "GET", "/seen", nil, &seen); err != nil {
		t.Fatal(err)
	}
	if v := seen.Vars; v["TARGET"] != plan.URL || v["WORKERS"] != "555" || v["TIMEOUT_MS"] != "5000" ||
		v["STAGES"] != `[{"target":100,"duration":"10000ms"},{"target":100,"duration":"60000ms"}]` {
		t.Fatalf("%v", v)
	}
	if all := strings.Join(append(seen.Env, seen.Args...), " "); strings.Contains(all, "secret") || !strings.Contains(all, "--no-usage-report") ||
		!strings.Contains(all, "K6_AUTO_EXTENSION_RESOLUTION=false") {
		t.Fatal(all)
	}
	if !strings.Contains(seen.Script, "maxRedirects: 0") {
		t.Fatal("not our script")
	}
}

func TestNumbersOfK6(t *testing.T) {
	s := start(t, plan)
	got, err := s.Stats(context.Background())
	if want := (plugins.LoadStats{Sent: 200, Failed: 50, Dropped: 3, TotalMs: 6000}); err != nil || got != want {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestPausedStreamWaitsForResume(t *testing.T) {
	p := plan
	p.Paused = true
	s := start(t, p)
	state := func() (paused bool) {
		var st struct {
			Data struct{ Attributes struct{ Paused bool } }
		}
		if err := s.call(context.Background(), "GET", "/v1/status", nil, &st); err != nil {
			t.Fatal(err)
		}
		return st.Data.Attributes.Paused
	}
	if !state() {
		t.Fatal("it must wait")
	}
	if err := s.Resume(context.Background()); err != nil || state() {
		t.Fatal("still paused", err)
	}
}

func TestK6ThatDoesNotStartSaysWhy(t *testing.T) {
	p := plan
	p.URL = "http://broken/"
	if _, err := (Generator{Path: os.Args[0]}).Start(context.Background(), p); !errors.Is(err, plugins.ErrLoadEnded) || !strings.Contains(err.Error(), "something is wrong") {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := (Generator{}).Start(context.Background(), plan); err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Fatal(err)
	}
}

func TestK6ThatDiesIsNoticed(t *testing.T) {
	s := start(t, plan)
	_ = s.call(context.Background(), "GET", "/die", nil, nil)
	<-s.done
	if _, err := s.Stats(context.Background()); !errors.Is(err, plugins.ErrLoadEnded) || !strings.Contains(err.Error(), "out of memory") {
		t.Fatal(err)
	}
}

func TestReasonLeavesOutFailedRequestsAndTheirAddress(t *testing.T) {
	var o tail
	fmt.Fprint(&o, "level=error msg=\"no memory\"\n")
	for range 100 {
		fmt.Fprint(&o, "level=warning msg=\"Request ")
		fmt.Fprint(&o, "Failed\" error=\"Get http://secret/work: refused\"\n")
	}
	fmt.Fprint(&o, "killed")
	if got := o.String(); got != "level=error msg=\"no memory\" killed" {
		t.Fatal(got)
	}
}

func TestStopEndsTheProcessAndCanBeRepeated(t *testing.T) {
	s := start(t, plan)
	begin := time.Now()
	s.Stop()
	if _, err := s.Stats(context.Background()); !errors.Is(err, plugins.ErrLoadEnded) || time.Since(begin) > time.Second {
		t.Fatalf("a stopped k6 was asked: %v", err)
	}
	<-s.Stop()
	if time.Since(begin) > 3*time.Second || s.cmd.ProcessState == nil {
		t.Fatal("k6 is still there")
	}
}

// The real wording of k6, so that a new version can't bring the address back.
func TestRealK6KeepsTheAddressOutOfTheReason(t *testing.T) {
	path, err := exec.LookPath("k6")
	if err != nil {
		t.Skip("k6 is not installed")
	}
	st, err := Generator{Path: path}.Start(context.Background(), plugins.LoadPlan{URL: "http://127.0.0.1:1/secret-path",
		Stages: []plugins.LoadStage{{Rate: 20, For: time.Second}, {Rate: 20, For: time.Second}}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Stop()
	s := st.(*stream)
	<-s.done
	if _, err := s.Stats(context.Background()); !errors.Is(err, plugins.ErrLoadEnded) || strings.Contains(err.Error(), "secret-path") {
		t.Fatal(err)
	}
}

func TestCancelledStartLeavesNothingBehind(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (Generator{Path: os.Args[0]}).Start(ctx, plan); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// After a rush the rate is 0 for the rest of the time. k6 ends when it has
// nothing left to send, and the run would count that as lost traffic.
func TestRealK6StaysAfterARush(t *testing.T) {
	path, err := exec.LookPath("k6")
	if err != nil {
		t.Skip("k6 is not installed")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	s, err := Generator{Path: path}.Start(context.Background(), plugins.LoadPlan{URL: srv.URL, Stages: []plugins.LoadStage{
		{Rate: 40, For: 500 * time.Millisecond}, {Rate: 0, For: 500 * time.Millisecond}, {Rate: 0, For: 5 * time.Second}}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	time.Sleep(3500 * time.Millisecond)
	if got, err := s.Stats(context.Background()); err != nil || got.Sent < 10 || got.Dropped != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	select {
	case <-s.(*stream).done: // and it still ends by itself
	case <-time.After(8 * time.Second):
		t.Fatal("k6 outlived its stages")
	}
}

// A service must not count errors only because the traffic ends.
func TestRealK6LetsOpenRequestsFinish(t *testing.T) {
	path, err := exec.LookPath("k6")
	if err != nil {
		t.Skip("k6 is not installed")
	}
	if runtime.GOOS == "windows" {
		t.Skip("a process can't be frozen on Windows")
	}
	finishWithin = 3 * time.Second
	defer func() { finishWithin = 200 * time.Millisecond }()
	var came, cut atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		came.Add(1)
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
			cut.Add(1)
		}
	}))
	defer srv.Close()
	s, err := Generator{Path: path}.Start(context.Background(), plugins.LoadPlan{URL: srv.URL,
		Stages: []plugins.LoadStage{{Rate: 50, For: 200 * time.Millisecond}, {Rate: 50, For: time.Minute}}})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	gone := s.Stop()
	time.Sleep(100 * time.Millisecond) // what was on its way
	n := came.Load()
	<-gone
	if came.Load() != n || n < 50 {
		t.Fatalf("%d requests after Stop, %d before", came.Load()-n, n)
	}
	if cut.Load() != 0 {
		t.Fatalf("%d of %d requests were cut off", cut.Load(), n)
	}
}

// The same with the real program, where it is installed (it is in the image).
func TestRealK6(t *testing.T) {
	path, err := exec.LookPath("k6")
	if err != nil {
		t.Skip("k6 is not installed")
	}
	var hits, elsewhere atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := hits.Add(1); n%2 == 0 {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	ctx := context.Background()
	s, err := Generator{Path: path}.Start(ctx, plugins.LoadPlan{URL: srv.URL, Paused: true,
		Stages: []plugins.LoadStage{{Rate: 0, For: 500 * time.Millisecond}, {Rate: 100, For: 500 * time.Millisecond}, {Rate: 100, For: time.Minute}}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	time.Sleep(time.Second)
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requests while paused", n)
	}
	if err := s.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second)
	got, err := s.Stats(ctx)
	if err != nil || got.Sent < 200 || got.Sent > 400 || got.Dropped != 0 || got.TotalMs <= 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if share := float64(got.Failed) / float64(got.Sent); share < 0.4 || share > 0.6 {
		t.Fatalf("half of the answers were errors: %+v", got)
	}
	if elsewhere.Load() != 0 {
		t.Fatal("k6 followed a redirect")
	}
	s.Stop()
	n := hits.Load()
	time.Sleep(500 * time.Millisecond)
	if hits.Load() != n {
		t.Fatal("traffic after Stop")
	}
}
