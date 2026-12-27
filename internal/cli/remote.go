package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/report"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// tokenEnv holds the token of a pipeline. There is no flag for it: arguments
// end up in build logs and process lists.
const tokenEnv = "CHAOS_TOKEN"

// remote talks to the chaos server (design §17). The server owns the runs: if
// this process dies, they end as planned.
type remote struct {
	base, token string
	http        *http.Client
	out         io.Writer
	jsonEvents  bool

	backoff []time.Duration // between the tries of one call
	away    time.Duration   // how long the server may stay away during a run
	silence time.Duration   // it sends something every 15 s, else the connection is dead
	again   time.Duration   // between two connections
}

func newRemote(server string) (*remote, error) {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return nil, exitf(3, "--server %q must be the address of the app, such as https://chaos.example.com", server)
	}
	token := strings.TrimSpace(os.Getenv(tokenEnv))
	if token == "" {
		return nil, exitf(3, "set %s to the token of this pipeline: an administrator creates it on the page Users", tokenEnv)
	}
	if h := u.Hostname(); u.Scheme == "http" && h != "localhost" && h != "127.0.0.1" && h != "::1" {
		fmt.Fprintln(os.Stderr, "chaosctl: warning: the token travels unencrypted, use https outside of one machine")
	}
	return &remote{
		base: u.Scheme + "://" + u.Host, token: token, out: os.Stdout,
		// A redirect could carry the token to another host.
		http:    &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		backoff: []time.Duration{time.Second, 4 * time.Second}, away: 5 * time.Minute, silence: 45 * time.Second, again: 2 * time.Second,
	}, nil
}

// refusal is an answer of the server that a second try would not change.
type refusal struct {
	status       int
	Code, Detail string
	Problems     []string
}

func (r *refusal) Error() string {
	s := r.Detail
	for _, p := range r.Problems {
		s += "\n  - " + p
	}
	if r.Code == "" {
		return s
	}
	return r.Code + ": " + s
}

// request sends one request. An error that is not a refusal may be gone soon.
func (r *remote) request(ctx context.Context, method, path string, in any, headers map[string]string) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "chaosctl/"+Version)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := r.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	no := &refusal{status: res.StatusCode}
	_ = json.Unmarshal(b, no)
	switch {
	case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("HTTP %d %s", res.StatusCode, no.Detail)
	case res.StatusCode < 400:
		no.Detail = "the server sends us on to " + res.Header.Get("Location") + ": give that address to --server"
	case no.Code == "":
		no.Detail = fmt.Sprintf("HTTP %d: is this the address of the chaos server?", res.StatusCode)
	}
	return nil, no
}

// call repeats a request that got no answer. Every call here can be repeated:
// a start carries its key, and ending a run twice changes nothing.
func (r *remote) call(ctx context.Context, method, path string, in, out any, headers map[string]string) (status int, err error) {
	for try := 0; ; try++ {
		status, err = func() (int, error) {
			ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			res, err := r.request(ctx, method, path, in, headers)
			if err != nil {
				return 0, err
			}
			defer res.Body.Close()
			if err := json.NewDecoder(res.Body).Decode(out); err != nil {
				return 0, fmt.Errorf("read the answer: %w", err)
			}
			return res.StatusCode, nil
		}()
		var no *refusal
		if err == nil || errors.As(err, &no) {
			return status, err
		}
		if try == len(r.backoff) {
			return 0, fmt.Errorf("%s can't be reached: %w", r.base, err)
		}
		time.Sleep(r.backoff[try])
	}
}

// find returns the ID of a saved experiment by its name or ID.
func (r *remote) find(ctx context.Context, name string) (storage.SavedExperiment, error) {
	var all, found []storage.SavedExperiment
	if _, err := r.call(ctx, "GET", "/api/experiments", nil, &all, nil); err != nil {
		return storage.SavedExperiment{}, err
	}
	for _, e := range all {
		if e.ID == name {
			return e, nil
		}
		if strings.EqualFold(e.Name, name) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return storage.SavedExperiment{}, fmt.Errorf("there is no experiment %q in the app (archived ones don't count)", name)
	}
	var ids []string
	for _, e := range found {
		ids = append(ids, e.ID+" ("+e.Environment+")")
	}
	return storage.SavedExperiment{}, fmt.Errorf("%d experiments are called %q, give the ID of one: %s", len(found), name, strings.Join(ids, ", "))
}

func (r *remote) page(runID string) string { return r.base + "/runs/" + url.PathEscape(runID) }

func runPath(runID string) string { return "/api/runs/" + url.PathEscape(runID) }

// follow waits until the run has ended and hands over every event once. It
// connects again where it stopped, until the server was away for too long.
func (r *remote) follow(ctx context.Context, runID string, onEvent func(runner.Event), onStatus func(storage.Job)) error {
	after, heard := int64(0), time.Now()
	for {
		ended, err := r.stream(ctx, runID, &after, &heard, onEvent, onStatus)
		var no *refusal
		if ended || errors.As(err, &no) {
			return err
		}
		if time.Since(heard) > r.away {
			return fmt.Errorf("lost contact with the server for %s: %w. The run goes on without us", r.away, err)
		}
		time.Sleep(r.again)
	}
}

func (r *remote) stream(ctx context.Context, runID string, after *int64, heard *time.Time, onEvent func(runner.Event), onStatus func(storage.Job)) (ended bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(r.silence, cancel)
	defer quiet.Stop()
	h := map[string]string{"Accept": "text/event-stream"}
	if *after > 0 {
		h["Last-Event-ID"] = strconv.FormatInt(*after, 10)
	}
	res, err := r.request(ctx, "GET", runPath(runID)+"/events", nil, h)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	lines := bufio.NewReader(res.Body)
	var event, data string
	var id int64
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			return false, fmt.Errorf("the connection ended: %w", err)
		}
		*heard = time.Now()
		quiet.Reset(r.silence)
		field, value, _ := strings.Cut(strings.TrimRight(line, "\r\n"), ": ")
		switch field {
		case "id":
			id, _ = strconv.ParseInt(value, 10, 64)
		case "event":
			event = value
		case "data":
			data = value
		case "":
			if line != "\n" && line != "\r\n" { // ": ping"
				continue
			}
			switch event {
			case "run":
				var e runner.Event
				if err := json.Unmarshal([]byte(data), &e); err != nil {
					return false, fmt.Errorf("read event %d: %w", id, err)
				}
				*after = id
				onEvent(e)
			case "status":
				var j storage.Job
				if err := json.Unmarshal([]byte(data), &j); err != nil {
					return false, fmt.Errorf("read the state of the run: %w", err)
				}
				onStatus(j)
			case "end":
				return true, nil
			}
			event, data = "", ""
		}
	}
}

// result is what a run on this computer would have returned.
func (r *remote) result(ctx context.Context, runID, key string) (*runner.Result, error) {
	var v struct {
		storage.Job
		ManualSteps []string `json:"manualSteps"`
	}
	if _, err := r.call(ctx, "GET", runPath(runID), nil, &v, nil); err != nil {
		return nil, err
	}
	res := &runner.Result{}
	_, err := r.call(ctx, "GET", runPath(runID)+"/report", nil, res, nil)
	var no *refusal
	if errors.As(err, &no) && no.status == http.StatusNotFound { // it ended before an agent could write one
		*res = runner.Result{Seed: v.Seed, StartedAt: v.CreatedAt, FinishedAt: v.CreatedAt}
		if v.FinishedAt != nil {
			res.FinishedAt = *v.FinishedAt
		}
	} else if err != nil {
		return nil, err
	}
	// The queue has the last word: another agent may have ended the run.
	res.RunID, res.IdempotencyKey, res.Experiment, res.Environment, res.Fault = v.RunID, key, v.Name, v.Environment, v.Fault
	res.Version, res.Status, res.Reason, res.ExitCode = strconv.Itoa(v.ExperimentVersion), runner.Status(v.Status), v.Reason, v.ExitCode
	res.ManualSteps, res.Page = v.ManualSteps, r.page(v.RunID)
	return res, nil
}

// ruled are the refusals that a rule gives: the tool works, and says no.
var ruled = map[string]bool{
	safety.CodeEnvNotAllowed: true, safety.CodeFaultNotAllowed: true, safety.CodeInvalidParams: true, safety.CodeGuardrailExceeded: true,
	safety.CodeTargetNotOptedIn: true, safety.CodeTargetBusy: true, safety.CodeKillSwitch: true, safety.CodeNeedsApproval: true, safety.CodeOutsideWindow: true,
}

func (r *remote) printEvent(e runner.Event) {
	if r.jsonEvents {
		b, _ := json.Marshal(e)
		fmt.Fprintln(r.out, string(b))
		return
	}
	report.PrintEvent(r.out, e)
}

// waits tells people why nothing happens yet.
func (r *remote) waits() func(storage.Job) {
	var last storage.JobState
	return func(j storage.Job) {
		if j.State == last || r.jsonEvents {
			return
		}
		last = j.State
		switch j.State {
		case storage.JobPending:
			fmt.Fprintln(r.out, "waiting for its turn, and for an agent of "+j.Environment)
		case storage.JobRecoveryPending:
			fmt.Fprintln(r.out, "its agent is gone: another one undoes the fault")
		}
	}
}

func (r *remote) run(ctx context.Context, f *runFlags, name string) error {
	for _, ext := range []string{".yaml", ".yml", ".json"} {
		if strings.HasSuffix(strings.ToLower(name), ext) {
			return exitf(3, "with --server, give the name of an experiment that is saved in the app, not a file. The app can import %s", name)
		}
	}
	// Not cancelled with ctx: a start whose answer nobody read would go on.
	bg := context.WithoutCancel(ctx)
	exp, err := r.find(bg, name)
	if err != nil {
		return exitf(3, "%v", err)
	}
	key := f.idempotencyKey
	if key == "" {
		key = "chaosctl:" + newRunID() + ":" + strconv.FormatInt(randomSeed(), 36) // so that a second try can't start a second run
	}
	var j storage.Job
	status, err := r.call(bg, "POST", "/api/runs", map[string]any{"experimentId": exp.ID, "seed": strconv.FormatInt(f.seed, 10), "buildUrl": f.buildURL}, &j,
		map[string]string{"Idempotency-Key": key})
	var no *refusal
	if errors.As(err, &no) && ruled[no.Code] {
		now := time.Now()
		res := &runner.Result{Experiment: exp.Name, Version: strconv.Itoa(exp.Version), Environment: exp.Environment, Fault: exp.Fault, IdempotencyKey: f.idempotencyKey,
			Status: runner.StatusRejected, Reason: no.Error(), ExitCode: runner.StatusRejected.ExitCode(), StartedAt: now, FinishedAt: now, RunID: "not started"}
		return r.finish(f, res)
	}
	if errors.As(err, &no) {
		return exitf(3, "start %s: %v", exp.Name, err)
	}
	if err != nil {
		return exitf(3, "start %s: %v. If it did start, it ends by itself: look at %s/runs, or call chaosctl abort --idempotency-key %s", exp.Name, err, r.base, key)
	}
	if status == http.StatusOK {
		fmt.Fprintf(r.out, "idempotency key %q was used before: this is its run\n", key)
	}
	fmt.Fprintf(r.out, "run %s · %s version %d · env %s · %s\n", j.RunID, j.Name, j.ExperimentVersion, j.Environment, r.page(j.RunID))

	// The build was stopped: the server ends the run and undoes its fault. We
	// stay to show it, as long as we are allowed to.
	defer context.AfterFunc(ctx, func() {
		if err := r.abort(bg, j.RunID, "the build was stopped"); err != nil {
			fmt.Fprintf(os.Stderr, "chaosctl: end the run: %v. It ends by itself after its duration\n", err)
		}
	})()
	if err := r.follow(bg, j.RunID, r.printEvent, r.waits()); err != nil {
		return exitf(3, "%v. See %s", err, r.page(j.RunID))
	}
	res, err := r.result(bg, j.RunID, f.idempotencyKey)
	if err != nil {
		return exitf(3, "read the result: %v. See %s", err, r.page(j.RunID))
	}
	return r.finish(f, res)
}

// finish writes what was asked for and turns the result into an exit code.
func (r *remote) finish(f *runFlags, res *runner.Result) error {
	if f.reportPath != "" {
		if err := report.WriteJSON(f.reportPath, res); err != nil {
			fmt.Fprintf(os.Stderr, "chaosctl: write report: %v\n", err)
		}
	}
	if f.junitPath != "" {
		if err := report.WriteJUnit(f.junitPath, res); err != nil {
			fmt.Fprintf(os.Stderr, "chaosctl: write junit: %v\n", err)
		}
	}
	fmt.Fprintln(r.out)
	fmt.Fprint(r.out, report.Summary(res))
	if res.ExitCode != 0 {
		return &ExitError{Code: res.ExitCode}
	}
	return nil
}

// abort asks the server to end a run. A server that is restarting must not make us
// forget it: we ask for as long as follow waits.
func (r *remote) abort(ctx context.Context, runID, reason string) error {
	var j storage.Job
	return r.insist(func() error {
		_, err := r.call(ctx, "POST", runPath(runID)+"/abort", map[string]string{"reason": reason}, &j, nil)
		return err
	})
}

// insist repeats do until the server answers, or was away for too long.
func (r *remote) insist(do func() error) error {
	start := time.Now()
	for {
		err := do()
		var no *refusal
		if err == nil || errors.As(err, &no) || time.Since(start) > r.away {
			return err
		}
		time.Sleep(r.again)
	}
}

func newAbortCmd() *cobra.Command {
	var server, key, reason string
	cmd := &cobra.Command{
		Use:   "abort [RUN_ID]",
		Short: "End a run on the chaos server and wait until its fault is undone",
		Long: `For the end of a build that was stopped: gives the run by its ID or by the key
it was started with. A run that has ended already stays as it is.
Exit codes: 0 nothing is active any more · 3 Error · 4 a fault may still be active`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if (len(args) == 1) == (key != "") {
				return exitf(3, "give a run ID or --idempotency-key, and not both")
			}
			r, err := newRemote(server)
			if err != nil {
				return err
			}
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			return r.end(context.Background(), id, key, reason)
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "address of the app, such as https://chaos.example.com")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "the key that the run was started with")
	cmd.Flags().StringVar(&reason, "reason", "the build was stopped", "shown to people")
	_ = cmd.MarkFlagRequired("server")
	return cmd
}

func (r *remote) end(ctx context.Context, runID, key, reason string) error {
	if key != "" {
		var found []storage.Job
		err := r.insist(func() error {
			_, err := r.call(ctx, "GET", "/api/runs?key="+url.QueryEscape(key), nil, &found, nil)
			return err
		})
		if err != nil {
			return exitf(3, "%v", err)
		}
		if len(found) == 0 {
			fmt.Fprintf(r.out, "no run was started with the key %q: nothing to end\n", key)
			return nil
		}
		runID = found[0].RunID
	}
	if err := r.abort(ctx, runID, reason); err != nil {
		return exitf(3, "%v", err)
	}
	if err := r.follow(ctx, runID, func(runner.Event) {}, func(storage.Job) {}); err != nil {
		return exitf(3, "%v. See %s", err, r.page(runID))
	}
	res, err := r.result(ctx, runID, key)
	if err != nil {
		return exitf(3, "%v", err)
	}
	fmt.Fprint(r.out, report.Summary(res))
	if res.Status == runner.StatusNeedsManualIntervention {
		return &ExitError{Code: res.ExitCode}
	}
	return nil
}
