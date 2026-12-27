package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/api"
	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

// output is written by the client and read by the test at the same time.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

// app is a real chaos server with a store in memory. The test plays the agent.
type app struct {
	*remote
	t     *testing.T
	store *memory.Store
	svc   *control.Service
	acc   *control.Accounts
	out   *output
	srv   *httptest.Server
	h     http.Handler
	// before sees every request first; true = it answered.
	before atomic.Pointer[func(http.ResponseWriter, *http.Request) bool]
}

func newApp(t *testing.T) *app {
	t.Helper()
	bg := context.Background()
	st := memory.New()
	cfg := &safety.Config{
		Environments: map[string]safety.Environment{"mesh": {
			Toxiproxy:     safety.ToxiproxyConfig{URL: "http://toxiproxy:8474", Proxies: []string{"payments", "orders"}},
			AllowedFaults: []string{"toxiproxy.latency"},
		}},
		Guardrails: safety.Guardrails{MaxDuration: experiment.Duration(10 * time.Minute), MaxBlastRadiusPercent: 50, MaxTargets: 3, AllowedFaults: []string{"toxiproxy.latency"}},
	}
	svc := &control.Service{Store: st, Config: cfg, Timings: control.DefaultTimings(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Plugins: func(name string) *plugins.Registry {
			env, _ := cfg.Env(name)
			return wiring.Registry(env, "", cfg.Guardrails.MaxDuration.D())
		}}
	a := &app{t: t, store: st, svc: svc, acc: &control.Accounts{Store: st, Audit: svc.Audit, Cost: 4}, out: &output{}}
	for name, role := range map[string]string{"emil": control.RoleEngineer, "jenkins": control.RolePipeline} {
		pw := ""
		if role != control.RolePipeline {
			pw = "correct horse battery"
		}
		if _, err := a.acc.CreateUser(bg, "test", name, role, pw); err != nil {
			t.Fatal(err)
		}
	}
	h, err := api.New(api.Options{Service: svc, Accounts: a.acc, PublicURL: "https://chaos.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	a.h = h.Handler()
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f := a.before.Load(); f != nil && (*f)(w, r) {
			return
		}
		a.h.ServeHTTP(w, r)
	}))
	t.Cleanup(a.srv.Close)
	token, _, err := a.acc.NewToken(bg, "test", "jenkins", 90)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(tokenEnv, token)
	if a.remote, err = newRemote(a.srv.URL); err != nil {
		t.Fatal(err)
	}
	a.remote.out = a.out
	a.backoff, a.again = []time.Duration{time.Millisecond, time.Millisecond}, time.Millisecond
	return a
}

func (a *app) intercept(f func(http.ResponseWriter, *http.Request) bool) { a.before.Store(&f) }

func (a *app) save(name, proxy string) storage.SavedExperiment {
	a.t.Helper()
	doc := `{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"` + name + `","team":"payments"},"spec":{"environment":"mesh",
	"target":{"kind":"toxiproxy"},"fault":{"type":"toxiproxy.latency","params":{"proxy":"` + proxy + `","latencyMs":2000}},
	"duration":"90s","steadyState":[{"name":"errors","query":"up","max":0.01}]}}`
	e, err := a.svc.CreateExperiment(context.Background(), "emil", []byte(doc))
	if err != nil {
		a.t.Fatal(err)
	}
	return e
}

// agent takes the next run, reports some events and ends it.
func (a *app) agent(events []runner.Event, end storage.JobResult) *storage.Job {
	a.t.Helper()
	j := a.take()
	a.report(j, events...)
	a.finish(j, end)
	return j
}

func (a *app) take() *storage.Job {
	a.t.Helper()
	for range 500 {
		j, err := a.store.Claim(context.Background(), storage.ClaimRequest{Environment: "mesh", Owner: "a1", Kind: storage.JobRun, Lease: time.Hour, MaxConcurrent: 1})
		if err != nil {
			a.t.Fatal(err)
		}
		if j != nil {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.t.Fatal("no run arrived")
	return nil
}

func (a *app) report(j *storage.Job, events ...runner.Event) {
	a.t.Helper()
	var ev []storage.StoredEvent
	for i, e := range events {
		b, _ := json.Marshal(e)
		ev = append(ev, storage.StoredEvent{Seq: int64(i + 1), Data: b})
	}
	if err := a.store.AppendEvents(context.Background(), j.RunID, j.Token, ev); err != nil {
		a.t.Fatal(err)
	}
}

func (a *app) finish(j *storage.Job, end storage.JobResult) {
	a.t.Helper()
	if err := a.store.Finish(context.Background(), j.RunID, j.Token, end); err != nil {
		a.t.Fatal(err)
	}
}

// started runs the client in the background and returns its exit code later.
func (a *app) started(ctx context.Context, f *runFlags, name string) func() (int, error) {
	done := make(chan error, 1)
	go func() { done <- a.run(ctx, f, name) }()
	return func() (int, error) {
		a.t.Helper()
		select {
		case err := <-done:
			return code(err), err
		case <-time.After(20 * time.Second):
			a.t.Fatalf("the client doesn't end. It said:\n%s", a.out)
			return 0, nil
		}
	}
}

func code(err error) int {
	var ee *ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.Code
	}
	return 3
}

func passed(t *testing.T) storage.JobResult {
	t.Helper()
	b, err := json.Marshal(runner.Result{RunID: "of the agent", Status: runner.StatusPassed})
	if err != nil {
		t.Fatal(err)
	}
	return storage.JobResult{Status: "Passed", Reason: "all checks held", Report: b}
}

func says(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%q is missing in:\n%s", w, text)
		}
	}
}

func TestABuildRunsASavedExperimentOnTheServer(t *testing.T) {
	a := newApp(t)
	a.save("slow payments", "payments")
	dir := t.TempDir()
	f := &runFlags{idempotencyKey: "pay:7", seed: 1 << 60, buildURL: "https://jenkins.example.com/7/",
		junitPath: filepath.Join(dir, "out", "junit.xml"), reportPath: filepath.Join(dir, "out", "report.json")}
	wait := a.started(context.Background(), f, "Slow Payments")
	j := a.agent([]runner.Event{{Type: "state", Status: runner.StatusInjecting, Message: "fault is active"}, {Type: "info", Message: "all quiet"}}, passed(t))
	if c, err := wait(); c != 0 {
		t.Fatal(c, err)
	}
	if j.RequestedBy != "jenkins" || j.Seed != 1<<60 || j.BuildURL != f.buildURL || j.IdempotencyKey != "pay:7" {
		t.Fatalf("%+v", j)
	}
	page := a.base + "/runs/" + j.RunID
	says(t, a.out.String(), page, "fault is active", "all quiet", "Passed (exit 0)")
	junit, err := os.ReadFile(f.junitPath)
	if err != nil {
		t.Fatal(err)
	}
	says(t, string(junit), `failures="0"`, page)
	var res runner.Result
	b, err := os.ReadFile(f.reportPath)
	if err != nil || json.Unmarshal(b, &res) != nil {
		t.Fatal(err, string(b))
	}
	if res.RunID != j.RunID || res.Page != page || res.IdempotencyKey != "pay:7" {
		t.Fatalf("%+v", res)
	}

	// A second build step with the same key shows the same run and starts none.
	if c, err := a.started(context.Background(), f, "slow payments")(); c != 0 {
		t.Fatal(c, err)
	}
	says(t, a.out.String(), "was used before")
	if all, _ := a.store.ListJobs(context.Background(), storage.JobFilter{Limit: 10}); len(all) != 1 {
		t.Fatalf("%d runs", len(all))
	}
}

func TestTheExitCodeIsTheOneOfTheRun(t *testing.T) {
	for _, tc := range []struct {
		status runner.Status
		says   string
	}{
		{runner.StatusFailed, "a check broke"}, {runner.StatusInconclusive, "a check broke"},
		{runner.StatusError, "a check broke"}, {runner.StatusNeedsManualIntervention, "Retry rollback"},
	} {
		a := newApp(t)
		a.save("slow", "payments")
		junit := filepath.Join(t.TempDir(), "junit.xml")
		wait := a.started(context.Background(), &runFlags{junitPath: junit}, "slow")
		end := storage.JobResult{Status: string(tc.status), Reason: "a check broke", ExitCode: tc.status.ExitCode()}
		if tc.status == runner.StatusNeedsManualIntervention {
			end.Report, _ = json.Marshal(runner.Result{ManualSteps: []string{"remove the toxic"}})
		}
		a.agent(nil, end) // no report but for the last one: an agent can die before it writes one
		if c, err := wait(); c != tc.status.ExitCode() {
			t.Errorf("%s: exit %d, %v", tc.status, c, err)
		}
		says(t, a.out.String(), string(tc.status), tc.says)
		if strings.Contains(a.out.String(), "chaosctl cleanup") {
			t.Error("a pipeline has no access to the target, so it can't clean up")
		}
		if b, err := os.ReadFile(junit); err != nil || !strings.Contains(string(b), "a check broke") {
			t.Error(err, string(b))
		}
	}
}

func TestARefusalOfARuleIsExit2AndSkipped(t *testing.T) {
	a := newApp(t)
	a.save("slow", "payments")
	if _, err := a.svc.ActivateKillSwitch(context.Background(), "anna", "incident"); err != nil {
		t.Fatal(err)
	}
	junit := filepath.Join(t.TempDir(), "junit.xml")
	if c, err := a.started(context.Background(), &runFlags{junitPath: junit}, "slow")(); c != 2 {
		t.Fatal(c, err)
	}
	says(t, a.out.String(), "Rejected (exit 2)", "KILL_SWITCH_ACTIVE")
	b, _ := os.ReadFile(junit)
	says(t, string(b), `skipped="1"`)
}

func TestWhatTheBuildDidWrongIsExit3(t *testing.T) {
	a := newApp(t)
	one, two := a.save("twice", "payments"), a.save("Twice", "orders")
	a.save("slow", "payments")
	for name, want := range map[string]string{
		"nothing":        `no experiment "nothing"`,
		"twice":          one.ID,
		"TWICE":          two.ID,
		"pay/slow.yaml":  "import",
		"pay/slow.JSON":  "import",
		"slow payments ": "no experiment",
	} {
		c, err := a.started(context.Background(), &runFlags{}, name)()
		if c != 3 || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: exit %d, %v", name, c, err)
		}
	}
	wait := a.started(context.Background(), &runFlags{}, two.ID) // the ID says which one
	if j := a.agent(nil, passed(t)); j.ExperimentID != two.ID {
		t.Fatal(j.ExperimentID)
	}
	if c, err := wait(); c != 0 {
		t.Fatal(c, err)
	}
	if c, err := a.started(context.Background(), &runFlags{buildURL: "javascript:alert(1)"}, "slow")(); c != 2 {
		t.Fatal(c, err)
	}
	// One key for two different experiments is a mistake in the pipeline.
	wait = a.started(context.Background(), &runFlags{idempotencyKey: "k"}, one.ID)
	a.agent(nil, passed(t))
	if c, err := wait(); c != 0 {
		t.Fatal(c, err)
	}
	if c, err := a.started(context.Background(), &runFlags{idempotencyKey: "k"}, two.ID)(); c != 3 || !strings.Contains(err.Error(), "CONFLICT") {
		t.Fatal(c, err)
	}
	a.token = "chaos_wrong"
	if c, err := a.started(context.Background(), &runFlags{}, "slow")(); c != 3 || !strings.Contains(err.Error(), "BAD_TOKEN") || strings.Contains(err.Error(), "wrong,") {
		t.Fatal(c, err)
	}
}

func TestAStoppedBuildEndsTheRunAndStaysUntilTheFaultIsUndone(t *testing.T) {
	a := newApp(t)
	a.save("slow", "payments")
	ctx, stop := context.WithCancel(context.Background())
	wait := a.started(ctx, &runFlags{}, "slow")
	j := a.take()
	stop()
	for range 500 {
		if now, _ := a.store.GetJob(context.Background(), j.RunID); now.AbortRequested {
			if now.AbortReason != "aborted by jenkins: the build was stopped" {
				t.Fatal(now.AbortReason)
			}
			a.report(j, runner.Event{Type: "info", Message: "fault removed"})
			a.finish(j, storage.JobResult{Status: "Cancelled", Reason: now.AbortReason, ExitCode: 2})
			if c, err := wait(); c != 2 {
				t.Fatal(c, err)
			}
			says(t, a.out.String(), "fault removed", "Cancelled (exit 2)")
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the server was never asked to end the run")
}

// The server can be restarting at that moment, for longer than one call is tried.
func TestAStopIsNotForgottenWhileTheServerRestarts(t *testing.T) {
	for name, end := range map[string]func(a *app, stop func(), wait func() (int, error)) (int, error){
		"the build itself": func(_ *app, stop func(), wait func() (int, error)) (int, error) {
			stop()
			return wait()
		},
		"chaosctl abort": func(a *app, _ func(), wait func() (int, error)) (int, error) {
			if err := a.end(context.Background(), "", "pay:7", "stopped"); err != nil {
				t.Error("abort:", err)
			}
			return wait()
		},
	} {
		a := newApp(t)
		a.save("slow", "payments")
		ctx, stop := context.WithCancel(context.Background())
		wait := a.started(ctx, &runFlags{idempotencyKey: "pay:7"}, "slow")
		j := a.take()
		var refused atomic.Int32
		a.intercept(func(w http.ResponseWriter, _ *http.Request) bool {
			if refused.Add(1) > 40 {
				return false
			}
			w.WriteHeader(http.StatusBadGateway)
			return true
		})
		go func() {
			for range 1000 {
				if now, _ := a.store.GetJob(context.Background(), j.RunID); now.AbortRequested {
					_ = a.store.Finish(context.Background(), j.RunID, j.Token, storage.JobResult{Status: "Cancelled", Reason: now.AbortReason, ExitCode: 2})
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		if c, err := end(a, stop, wait); c != 2 {
			t.Errorf("%s: exit %d, %v", name, c, err)
		}
		stop()
	}
}

// A build can be stopped in the moment in which the run starts.
func TestABuildThatStopsWhileItStartsLeavesNoRun(t *testing.T) {
	a := newApp(t)
	a.save("slow", "payments")
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if c, err := a.started(ctx, &runFlags{}, "slow")(); c != 2 {
		t.Fatal(c, err)
	}
	says(t, a.out.String(), "Cancelled")
}

func TestAnAnswerThatGotLostDoesntStartASecondRun(t *testing.T) {
	a := newApp(t)
	a.save("slow", "payments")
	var tries atomic.Int32
	a.intercept(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "POST" || tries.Add(1) > 2 {
			return false
		}
		// The server does its work, but the connection breaks before the answer.
		a.h.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	})
	wait := a.started(context.Background(), &runFlags{}, "slow")
	a.agent(nil, passed(t))
	if c, err := wait(); c != 0 {
		t.Fatal(c, err)
	}
	if all, _ := a.store.ListJobs(context.Background(), storage.JobFilter{Limit: 10}); len(all) != 1 || tries.Load() != 3 {
		t.Fatalf("%d runs after %d tries", len(all), tries.Load())
	}
}

func TestABuildSurvivesARestartOfTheServer(t *testing.T) {
	a := newApp(t)
	a.save("slow", "payments")
	wait := a.started(context.Background(), &runFlags{}, "slow")
	j := a.take()
	a.report(j, runner.Event{Type: "info", Message: "first"})
	for range 500 {
		if strings.Contains(a.out.String(), "first") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Every open connection breaks, and for a while a proxy answers for the server.
	var refused atomic.Int32
	a.intercept(func(w http.ResponseWriter, _ *http.Request) bool {
		if refused.Add(1) > 5 {
			return false
		}
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return true
	})
	a.srv.CloseClientConnections()
	b, _ := json.Marshal(runner.Event{Type: "info", Message: "second"})
	if err := a.store.AppendEvents(context.Background(), j.RunID, j.Token, []storage.StoredEvent{{Seq: 2, Data: b}}); err != nil {
		t.Fatal(err)
	}
	a.finish(j, passed(t))
	if c, err := wait(); c != 0 {
		t.Fatal(c, err)
	}
	if out := a.out.String(); strings.Count(out, "first") != 1 || strings.Count(out, "second") != 1 {
		t.Fatalf("every event is shown once:\n%s", out)
	}
}

func TestABuildGivesUpWhenTheServerStaysAway(t *testing.T) {
	a := newApp(t)
	a.save("slow", "payments")
	a.away = 200 * time.Millisecond
	a.intercept(func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/events") {
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return true
		}
		return false
	})
	c, err := a.started(context.Background(), &runFlags{}, "slow")()
	if c != 3 {
		t.Fatal(c, err)
	}
	says(t, err.Error(), "lost contact", "goes on without us", "/runs/")
}

// A connection can die without a word, for example in a firewall.
func TestASilentConnectionIsReplaced(t *testing.T) {
	a := newApp(t)
	a.save("slow", "payments")
	a.silence = 100 * time.Millisecond
	var streams atomic.Int32
	a.intercept(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/events") || streams.Add(1) > 1 {
			return false
		}
		w.WriteHeader(200)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		return true
	})
	wait := a.started(context.Background(), &runFlags{}, "slow")
	a.agent(nil, passed(t))
	if c, err := wait(); c != 0 || streams.Load() < 2 {
		t.Fatal(c, err, streams.Load())
	}
}

func TestATokenIsNeverSentToAnotherHost(t *testing.T) {
	a := newApp(t)
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer other.Close()
	a.intercept(func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, other.URL, http.StatusFound)
		return true
	})
	c, err := a.started(context.Background(), &runFlags{}, "slow")()
	if c != 3 || leaked.Load() || !strings.Contains(err.Error(), other.URL) {
		t.Fatal(c, err, leaked.Load())
	}
}

func TestTheAddressAndTheTokenAreChecked(t *testing.T) {
	t.Setenv(tokenEnv, "chaos_x")
	for _, bad := range []string{"chaos.example.com", "ftp://chaos.example.com", "https://", "https://chaos.example.com/api", "https://me:secret@chaos.example.com", "https://chaos.example.com?x=1"} {
		if _, err := newRemote(bad); code(err) != 3 {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if r, err := newRemote("https://chaos.example.com/"); err != nil || r.base != "https://chaos.example.com" {
		t.Fatal(r, err)
	}
	t.Setenv(tokenEnv, " ")
	if _, err := newRemote("https://chaos.example.com"); code(err) != 3 || !strings.Contains(err.Error(), tokenEnv) {
		t.Fatal(err)
	}
}

func TestOnlyTheServerDecidesHowItRuns(t *testing.T) {
	for _, flag := range []string{"--dry-run", "--local", "--kube-context=x"} {
		cmd := newRunCmd(&globalFlags{})
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs([]string{"slow", "--server", "https://chaos.example.com", flag})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "none of the others can be") {
			t.Errorf("%s: %v", flag, err)
		}
	}
}

func TestAbortEndsTheRunOfAKey(t *testing.T) {
	a := newApp(t)
	bg := context.Background()
	if err := a.end(bg, "", "pay:7", "stopped"); err != nil {
		t.Fatalf("a build that never came to its run has nothing to end: %v", err)
	}
	a.save("slow", "payments")
	wait := a.started(bg, &runFlags{idempotencyKey: "pay:7"}, "slow")
	j := a.take()
	ended := make(chan error, 1)
	go func() { ended <- a.end(bg, "", "pay:7", "stopped") }()
	for range 500 {
		if now, _ := a.store.GetJob(bg, j.RunID); now.AbortRequested {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-ended:
		t.Fatalf("it has to wait until the fault is undone: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	a.finish(j, storage.JobResult{Status: "Cancelled", Reason: "aborted by jenkins: stopped", ExitCode: 2})
	if err := <-ended; err != nil {
		t.Fatalf("nothing is active any more, so exit 0: %v", err)
	}
	_, _ = wait()
	if err := a.end(bg, j.RunID, "", "again"); err != nil {
		t.Fatalf("a run that is over stays as it is: %v", err)
	}
	if now, _ := a.store.GetJob(bg, j.RunID); now.Status != "Cancelled" || strings.Contains(now.AbortReason, "again") {
		t.Fatalf("%+v", now)
	}
}

func TestAbortSaysWhenAFaultMayStillBeActive(t *testing.T) {
	a := newApp(t)
	bg := context.Background()
	a.save("slow", "payments")
	wait := a.started(bg, &runFlags{idempotencyKey: "pay:7"}, "slow")
	j := a.agent(nil, storage.JobResult{Status: "NeedsManualIntervention", Reason: "the toxic is still there", ExitCode: 4})
	_, _ = wait()
	if err := a.end(bg, "", "pay:7", "stopped"); code(err) != 4 {
		t.Fatal(err)
	}
	if err := a.end(bg, "none", "", "stopped"); code(err) != 3 {
		t.Fatal(err)
	}
	if _, err := a.acc.CreateUser(bg, "test", "other", control.RolePipeline, ""); err != nil {
		t.Fatal(err)
	}
	token, _, err := a.acc.NewToken(bg, "test", "other", 1)
	if err != nil {
		t.Fatal(err)
	}
	a.token = token
	if err := a.end(bg, j.RunID, "", "stopped"); code(err) != 3 || !strings.Contains(err.Error(), "FORBIDDEN") {
		t.Fatal(err)
	}
}
