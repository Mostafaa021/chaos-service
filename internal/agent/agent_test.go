package agent_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/agent"
	"github.com/Mostafaa021/chaos-service/internal/api"
	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
)

// These tests run the real server and real agents over HTTP, on the in-memory
// store and a fake platform. Only the targets are fake.

const token = "0123456789abcdef0123456789abcdef"

// platform is one target system that remembers which run's fault is active.
type platform struct {
	mu       sync.Mutex
	active   map[string]string // run ID → target
	injected int
	located  string // target kind given to Locate
	onInject func(runID string) error
	stuck    atomic.Bool // rollback does not work
	bad      atomic.Bool // the metric is out of bounds
}

func (p *platform) Info() plugins.Info {
	return plugins.Info{Name: "fake.fault", TargetKind: "toxiproxy"}
}
func (p *platform) ValidateParams(map[string]any) error { return nil }
func (p *platform) Resolve(context.Context, experiment.Target, map[string]any) ([]plugins.Target, error) {
	return []plugins.Target{{Kind: "toxiproxy", ID: "payments", Name: "payments", Ready: true, OptedIn: true}}, nil
}
func (p *platform) Inject(_ context.Context, runID string, t plugins.Target, _ map[string]any) (plugins.Undo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.onInject != nil {
		if err := p.onInject(runID); err != nil {
			return nil, err
		}
	}
	p.injected++
	p.active[runID] = t.ID
	return plugins.Undo{}, nil
}
func (p *platform) Rollback(_ context.Context, runID string, _ plugins.Target, _ plugins.Undo) error {
	if p.stuck.Load() {
		return errors.New("platform says no")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, runID)
	return nil
}
func (p *platform) Verify(_ context.Context, runID string, _ plugins.Target, _ plugins.Undo) error {
	if p.has(runID) {
		return plugins.ErrStillFaulty
	}
	return nil
}
func (p *platform) Sweep(ctx context.Context, runID string) ([]string, error) {
	if !p.has(runID) {
		return nil, nil
	}
	return []string{"payments"}, p.Rollback(ctx, runID, plugins.Target{}, nil)
}
func (p *platform) Locate(t experiment.Target) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.located = t.Kind
}
func (p *platform) ManualSteps(runID string, t plugins.Target, _ plugins.Undo) string {
	return "undo " + t.ID + " by hand"
}
func (p *platform) Query(context.Context, string) (float64, error) {
	if p.bad.Load() {
		return 1, nil
	}
	return 0, nil
}
func (p *platform) has(runID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active[runID] != ""
}
func (p *platform) count() (active, injected int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.active), p.injected
}

type world struct {
	t       *testing.T
	store   *memory.Store
	p       *platform
	svc     *control.Service
	srv     *httptest.Server
	down    atomic.Bool // the server answers nobody
	cfg     *safety.Config
	load    *load
	cluster func() (string, error) // where the next agent runs
	// maxTargets is what the runner of the last run was told.
	maxTargets atomic.Int64
}

// load is a traffic generator that sends exactly what was asked for.
type load struct {
	mu  sync.Mutex
	url string
	on  int // streams that run now
}

type stream struct {
	l     *load
	rate  int
	began time.Time
	once  sync.Once
}

func (l *load) Start(_ context.Context, p plugins.LoadPlan) (plugins.LoadStream, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.url = p.URL
	l.on++
	return &stream{l: l, rate: p.Highest(), began: time.Now()}, nil
}

func (l *load) running() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.on
}

func (s *stream) Resume(context.Context) error { return nil }
func (s *stream) Stats(context.Context) (plugins.LoadStats, error) {
	return plugins.LoadStats{Sent: int64(float64(s.rate) * time.Since(s.began).Seconds())}, nil
}
func (s *stream) Stop() <-chan struct{} {
	s.once.Do(func() { s.l.mu.Lock(); s.l.on--; s.l.mu.Unlock() })
	gone := make(chan struct{})
	close(gone)
	return gone
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, store: memory.New(), p: &platform{active: map[string]string{}}, load: &load{}}
	w.cfg = &safety.Config{
		Environments: map[string]safety.Environment{"mesh": {Load: &safety.TrafficConfig{StartLimit: 100, HardLimit: 1000,
			Targets: []safety.LoadTarget{{Name: "gateway", URL: "http://gateway/work"}}}}, "other": {}},
		Guardrails: safety.Guardrails{MaxDuration: experiment.Duration(time.Minute), MaxBlastRadiusPercent: 50, MaxTargets: 1, AllowedFaults: []string{"fake.fault"}},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w.svc = &control.Service{Store: w.store, Config: w.cfg, Log: log,
		Plugins: func(string) *plugins.Registry { return plugins.NewRegistry(w.p) },
		// Short, but long enough for a busy CI machine to renew in time.
		Timings: control.Timings{Lease: 4 * time.Second, Renew: 100 * time.Millisecond, SelfAbort: 2 * time.Second, MaxWait: time.Minute}}
	acc := &control.Accounts{Store: w.store, Audit: w.svc.Audit, Cost: 4}
	s, err := api.New(api.Options{Service: w.svc, Accounts: acc, PublicURL: "http://localhost:1",
		AgentTokens: map[string]string{"mesh": token, "other": token + "2"}})
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if w.down.Load() {
			panic(http.ErrAbortHandler)
		}
		h.ServeHTTP(rw, r)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	go w.svc.Reap(ctx)
	t.Cleanup(func() { cancel(); w.srv.Close() })
	return w
}

// agent starts an agent; stop ends it and waits, kill makes it vanish mid-call.
func (w *world) agent(name string) (stop func()) {
	a := w.newAgent(name)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := a.Run(ctx); err != nil {
			w.t.Error(err)
		}
	}()
	stop = func() { cancel(); <-done }
	w.t.Cleanup(stop)
	return stop
}

func (w *world) newAgent(name string) *agent.Agent {
	return &agent.Agent{Server: w.srv.URL, Token: token, Name: name, Version: "test", Config: w.cfg,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Poll: 10 * time.Millisecond, Retry: 20 * time.Millisecond, Seen: 50 * time.Millisecond, RecoveryBackoff: time.Millisecond,
		Platform: agent.Platform{
			Registry: func(safety.Environment, string) *plugins.Registry { return plugins.NewRegistry(w.p) },
			Metrics:  func(safety.Environment) plugins.MetricSource { return w.p },
			Load:     w.load,
			Cluster:  func(context.Context, safety.Environment) (string, error) { return w.cluster() },
		},
		Tune: func(o *runner.Options) {
			o.PrecheckBackoff, o.RollbackBackoff, o.RollbackRetries = time.Millisecond, time.Millisecond, 2
			o.VerifyInterval = 10 * time.Millisecond
			w.maxTargets.Store(int64(o.MaxTargets))
			o.LoadRampUp, o.LoadHold, o.LoadPoll = time.Millisecond, 10*time.Millisecond, 10*time.Millisecond
		}}
}

func doc(duration string) []byte {
	return []byte(`{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"slow payments","team":"payments"},"spec":{
	"environment":"mesh","target":{"kind":"toxiproxy"},"fault":{"type":"fake.fault","params":{"proxy":"payments"}},
	"duration":"` + duration + `","steadyState":[{"name":"errors","query":"q","max":0.01}],
	"abortWhen":[{"ref":"errors","max":0.5,"for":"1ms"}],"recovery":{"within":"1s"},"observation":{"interval":"1s","maxGaps":3}}}`)
}

func (w *world) start(duration string) storage.Job {
	w.t.Helper()
	return w.startDoc(doc(duration))
}

func (w *world) startDoc(d []byte) storage.Job {
	w.t.Helper()
	e, err := w.svc.CreateExperiment(context.Background(), "sara", d)
	if err != nil {
		w.t.Fatal(err)
	}
	j, created, err := w.svc.Start(context.Background(), "sara", control.StartRequest{ExperimentID: e.ID})
	if err != nil || !created {
		w.t.Fatal(created, err)
	}
	return j
}

func (w *world) until(what string, cond func() bool) {
	w.t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	w.t.Fatalf("timed out waiting until %s", what)
}

func (w *world) job(id string) storage.Job {
	w.t.Helper()
	j, err := w.store.GetJob(context.Background(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return j
}

func (w *world) finished(id string) storage.Job {
	w.t.Helper()
	w.until("the run is done", func() bool { return w.job(id).State == storage.JobDone })
	return w.job(id)
}

func (w *world) want(j storage.Job, status runner.Status, reason string) {
	w.t.Helper()
	if j.Status != string(status) || j.ExitCode != status.ExitCode() || !strings.Contains(j.Reason, reason) {
		w.t.Fatalf("%s (exit %d): %s; want %s with %q", j.Status, j.ExitCode, j.Reason, status, reason)
	}
	if n, _ := w.p.count(); n != 0 && status != runner.StatusNeedsManualIntervention {
		w.t.Fatalf("%d fault(s) left active", n)
	}
}

func (w *world) locked() bool {
	exp, _ := experiment.Parse(doc("1s"))
	l, ok, err := w.store.TryLock(context.Background(), safety.TargetKey(exp), "probe", time.Minute)
	if err != nil {
		w.t.Fatal(err)
	}
	_ = w.store.ReleaseLock(context.Background(), l.Key, "probe")
	return !ok
}

func TestRunPassesAndIsFullyRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.agent("a1")
	id := w.start("1s").RunID
	w.want(w.finished(id), runner.StatusPassed, "")
	ctx := context.Background()
	ev, err := w.store.Events(ctx, id, 0, 1000)
	if err != nil || len(ev) < 5 {
		t.Fatalf("%d events (%v)", len(ev), err)
	}
	for i, e := range ev {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has number %d", i, e.Seq)
		}
	}
	var last runner.Event
	if err := json.Unmarshal(ev[len(ev)-1].Data, &last); err != nil || last.Status != runner.StatusPassed {
		t.Fatalf("the last event must be stored before the run is done: %+v %v", last, err)
	}
	b, err := w.store.LoadReport(ctx, id)
	if err != nil || !bytes.Contains(b, []byte(`"version":"1"`)) {
		t.Fatalf("report %s %v", b, err)
	}
	rec, err := w.store.LoadRun(ctx, id)
	if err != nil || !rec.Final || len(rec.Items) != 1 || len(rec.Pending()) != 0 {
		t.Fatalf("%+v %v", rec, err)
	}
	if w.locked() {
		t.Fatal("the target must be free again")
	}
}

func TestAbortRuleFails(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.p.onInject = func(string) error { w.p.bad.Store(true); return nil }
	w.agent("a1")
	id := w.start("20s").RunID
	w.until("rollback started", func() bool { n, i := w.p.count(); return i == 1 && n == 0 })
	w.p.bad.Store(false)
	w.want(w.finished(id), runner.StatusFailed, "")
}

func TestDryRunShowsTargetsAndInjectsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.agent("a1")
	running := w.start("20s")
	w.until("a run is active", func() bool { n, _ := w.p.count(); return n == 1 })
	j, err := w.svc.DryRun(context.Background(), "sara", doc("5s")) // same target: a dry run takes no lock
	if err != nil {
		t.Fatal(err)
	}
	if j = w.finished(j.RunID); j.Status != string(runner.StatusDryRun) {
		t.Fatalf("%+v", j)
	}
	b, err := w.store.LoadReport(context.Background(), j.RunID)
	if err != nil || !bytes.Contains(b, []byte(`"payments"`)) || !bytes.Contains(b, []byte(`"precheck"`)) {
		t.Fatalf("the report must show targets and current values: %s %v", b, err)
	}
	if _, i := w.p.count(); i != 1 {
		t.Fatalf("%d injections, want only the running experiment's", i)
	}
	_, _ = w.svc.Abort(context.Background(), "sara", running.RunID, "")
	w.finished(running.RunID)
}

func TestAbortNamesWhoAndWhy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.agent("a1")
	id := w.start("30s").RunID
	w.until("the fault is active", func() bool { return w.p.has(id) })
	if _, err := w.svc.Abort(context.Background(), "omar", id, "wrong target"); err != nil {
		t.Fatal(err)
	}
	w.want(w.finished(id), runner.StatusInconclusive, "aborted by omar: wrong target")
}

func TestKillSwitchStopsEverything(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.agent("a1")
	id := w.start("30s").RunID
	w.until("the fault is active", func() bool { return w.p.has(id) })
	if _, err := w.svc.ActivateKillSwitch(ctx, "sara", "site down"); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.ResetKillSwitch(ctx, "root"); !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("reset while rolling back = %v", err)
	}
	w.want(w.finished(id), runner.StatusInconclusive, "kill switch pressed by sara: site down")
	es, _ := w.store.ListExperiments(ctx, false)
	_, _, err := w.svc.Start(ctx, "sara", control.StartRequest{ExperimentID: es[0].ID})
	if rej, ok := safety.AsRejection(err); !ok || rej.Code != safety.CodeKillSwitch {
		t.Fatalf("start = %v", err)
	}
	if w.locked() {
		t.Fatal("a refused start must not keep the target")
	}
	if err := w.svc.ResetKillSwitch(ctx, "root"); err != nil {
		t.Fatal(err)
	}
}

func TestRunWithoutARecordIsSweptAtItsTarget(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	j := w.start("30s")
	if as, err := w.svc.Claim(context.Background(), "mesh", "dead", storage.JobRun); err != nil || as == nil {
		t.Fatal(as, err)
	}
	w.agent("a2") // the first agent died before it stored anything
	w.want(w.finished(j.RunID), runner.StatusInconclusive, "rolled back by agent a2")
	w.p.mu.Lock()
	defer w.p.mu.Unlock()
	if w.p.located != "toxiproxy" {
		t.Fatalf("the sweep must know the target of the experiment, got %q", w.p.located)
	}
}

// The heart of Phase 2: an agent dies while its fault is active, and another
// one undoes it. What the dead one sends later changes nothing.
func TestDeadAgentIsReplacedAndFenced(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	j := w.start("30s")
	// The "agent": it claimed the run, stored its record, injected, and died.
	as, err := w.svc.Claim(ctx, "mesh", "dead", storage.JobRun)
	if err != nil || as == nil {
		t.Fatal(as, err)
	}
	rec := deadRecord(j, w)
	if err := w.store.SaveRunFenced(ctx, rec, as.Token); err != nil {
		t.Fatal(err)
	}
	if err := w.store.AppendEvents(ctx, j.RunID, as.Token, []storage.StoredEvent{{Seq: 1, Data: json.RawMessage(`{"message":"from the dead agent"}`)}}); err != nil {
		t.Fatal(err)
	}
	w.agent("a2")
	w.want(w.finished(j.RunID), runner.StatusInconclusive, "rolled back by agent a2")
	if _, i := w.p.count(); i != 1 {
		t.Fatalf("the experiment must not be started again: %d injections", i)
	}
	ev, _ := w.store.Events(ctx, j.RunID, 0, 100)
	if len(ev) < 2 || ev[1].Seq != 2 {
		t.Fatalf("the new agent must continue the numbering: %+v", ev)
	}
	for _, call := range []string{"heartbeat", "record", "events", "report"} {
		in := map[string]any{"token": as.Token}
		switch call {
		case "record":
			in["record"] = rec
		case "events":
			in["events"] = []any{}
		case "report":
			in["status"] = "Passed"
		}
		body, _ := json.Marshal(in)
		if code := w.post(token, "/agent/runs/"+j.RunID+"/"+call, body); code != 409 {
			t.Fatalf("%s with the old token = %d, want 409", call, code)
		}
	}
	w.want(w.job(j.RunID), runner.StatusInconclusive, "rolled back by agent a2")
}

func (w *world) post(tok, path string, body []byte) int {
	w.t.Helper()
	req, _ := http.NewRequest("POST", w.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestServerGoneMakesTheAgentRollBackByItself(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.agent("a1")
	id := w.start("30s").RunID
	w.until("the fault is active", func() bool { return w.p.has(id) })
	w.down.Store(true)
	w.until("the agent rolled back alone", func() bool { return !w.p.has(id) })
	w.down.Store(false)
	j := w.finished(id)
	if j.ExitCode != 2 || !strings.Contains(j.Reason, "lost contact") && !strings.Contains(j.Reason, "rolled back by agent") {
		t.Fatalf("%+v", j)
	}
	if n, _ := w.p.count(); n != 0 {
		t.Fatal("fault left active")
	}
}

// An agent frozen between "intent saved" and "inject" (a paused VM) wakes up
// after its run was recovered and injects. Nobody else will undo that.
func TestFaultInjectedAfterTheLeaseWasLostIsUndone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	frozen, resume := make(chan struct{}), make(chan struct{})
	w.p.onInject = func(string) error {
		w.p.mu.Unlock()
		close(frozen)
		<-resume
		w.p.mu.Lock()
		return nil
	}
	w.agent("a1")
	id := w.start("30s").RunID
	<-frozen
	ctx := context.Background()
	w.store.Advance(time.Minute) // a1's lease ran out; take the run away from it
	var as any
	w.until("the run was recovered elsewhere", func() bool {
		if _, err := w.store.Reap(ctx, time.Hour, time.Hour); err != nil {
			t.Fatal(err)
		}
		j := w.job(id)
		as = j
		return j.State == storage.JobDone
	})
	close(resume)
	w.until("the late fault was injected and undone", func() bool { n, i := w.p.count(); return i == 1 && n == 0 })
	time.Sleep(100 * time.Millisecond)
	if j := w.job(id); !strings.Contains(j.Reason, "rolled back by agent") {
		t.Fatalf("the late agent must not change the result: %+v (before: %+v)", j, as)
	}
}

func TestShutdownRollsBackAndReportsFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	stop := w.agent("a1")
	id := w.start("30s").RunID
	w.until("the fault is active", func() bool { return w.p.has(id) })
	stop()
	j := w.job(id) // no waiting: Run returns only after the report
	if j.State != storage.JobDone || w.p.has(id) || j.ExitCode != 2 {
		t.Fatalf("%+v", j)
	}
	if !strings.HasPrefix(j.Reason, "the agent was stopped") {
		t.Fatalf("nobody aborted it, but people read %q", j.Reason)
	}
}

func TestFailedRollbackNeedsAttentionUntilRetried(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.p.stuck.Store(true)
	w.agent("a1")
	id := w.start("1s").RunID
	w.want(w.finished(id), runner.StatusNeedsManualIntervention, "")
	if !w.locked() {
		t.Fatal("the target must stay locked while a fault may be active")
	}
	steps, err := w.svc.ManualSteps(ctx, w.job(id))
	if err != nil || !slices.Contains(steps, "undo payments by hand") {
		t.Fatalf("%v %v", steps, err)
	}
	if _, err := w.svc.RetryRollback(ctx, "sara", id); err != nil {
		t.Fatal(err)
	}
	w.want(w.finished(id), runner.StatusNeedsManualIntervention, "cleanup")
	w.p.stuck.Store(false)
	if _, err := w.svc.RetryRollback(ctx, "sara", id); err != nil {
		t.Fatal(err)
	}
	w.want(w.finished(id), runner.StatusInconclusive, "rolled back by agent a1")
	if w.locked() {
		t.Fatal("the target must be free after a clean rollback")
	}
}

func TestRunsOfOneEnvironmentTakeTurns(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.agent("a1")
	w.agent("a2")
	first := w.start("1s")
	other := bytes.Replace(doc("1s"), []byte(`"proxy":"payments"`), []byte(`"proxy":"orders"`), 1)
	e, err := w.svc.CreateExperiment(ctx, "sara", other)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := w.svc.Start(ctx, "sara", control.StartRequest{ExperimentID: e.ID})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.svc.QueuePosition(ctx, second); err != nil || n != 1 {
		t.Fatalf("position %d %v", n, err)
	}
	a, b := w.finished(first.RunID), w.finished(second.RunID)
	if b.StartedAt.Before(*a.FinishedAt) {
		t.Fatalf("overlap: first ended %s, second started %s", a.FinishedAt, b.StartedAt)
	}
}

// Guardrails can get stricter while a run waits.
func TestClaimChecksTheRulesAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	j := w.start("30s")
	w.cfg.Guardrails.MaxDuration = experiment.Duration(time.Second)
	w.agent("a1")
	w.want(w.finished(j.RunID), runner.StatusRejected, safety.CodeGuardrailExceeded)
	if _, i := w.p.count(); i != 0 || w.locked() {
		t.Fatal("a rejected run must inject nothing and free its target")
	}
}

func TestRulesMadeStricterWhileWaitingAreRespected(t *testing.T) {
	w := newWorld(t)
	j := w.start("30s")
	if _, err := w.svc.SetRules(context.Background(), "anna", "mesh", 0, safety.Rules{BlockedFaults: []string{"fake.fault"}}); err != nil {
		t.Fatal(err)
	}
	w.agent("a1")
	w.want(w.finished(j.RunID), runner.StatusRejected, safety.CodeFaultNotAllowed)
	if _, i := w.p.count(); i != 0 || w.locked() {
		t.Fatal("a rejected run must inject nothing and free its target")
	}
}

func TestARunningExperimentKeepsItsRules(t *testing.T) {
	w := newWorld(t)
	w.agent("a1")
	j := w.start("1s")
	w.until("the fault is in place", func() bool { n, _ := w.p.count(); return n == 1 })
	if _, err := w.svc.SetRules(context.Background(), "anna", "mesh", 0, safety.Rules{BlockedFaults: []string{"fake.fault"}}); err != nil {
		t.Fatal(err)
	}
	w.want(w.finished(j.RunID), runner.StatusPassed, "")
}

func TestOfFileAndServerTheAgentTakesTheFewerTargets(t *testing.T) {
	for name, tc := range map[string]struct{ file, app, want int }{
		"set in the app":       {3, 2, 2},
		"the file is stricter": {1, 2, 1},
		"nothing set":          {3, 0, 3},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			server := *w.cfg // the server's copy of the file allows more
			server.Guardrails.MaxTargets = 3
			w.svc.Config = &server
			w.cfg.Guardrails.MaxTargets = tc.file
			if _, err := w.svc.SetRules(context.Background(), "anna", "mesh", 0, safety.Rules{MaxTargets: tc.app}); err != nil {
				t.Fatal(err)
			}
			w.agent("a1")
			w.want(w.finished(w.start("1s").RunID), runner.StatusPassed, "")
			if got := int(w.maxTargets.Load()); got != tc.want {
				t.Fatalf("at most %d targets, want %d", got, tc.want)
			}
		})
	}
}

func trafficDoc(duration, rate string) []byte {
	return []byte(strings.Replace(string(doc(duration)), `"duration":`, `"load":{"type":"k6","params":{"target":"gateway","pattern":"steady","rate":`+rate+`}},"duration":`, 1))
}

func TestTrafficGoesToTheAddressOfTheAgentAndIsReported(t *testing.T) {
	w := newWorld(t)
	w.agent("a1")
	j := w.finished(w.startDoc(trafficDoc("1s", "100")).RunID)
	w.want(j, runner.StatusPassed, "")
	if w.load.url != "http://gateway/work" || w.load.running() != 0 {
		t.Fatalf("%q, %d running", w.load.url, w.load.running())
	}
	b, err := w.store.LoadReport(context.Background(), j.RunID)
	if err != nil || !strings.Contains(string(b), `"traffic":{"target":"gateway","pattern":"steady","rate":100,`) {
		t.Fatalf("%v %s", err, b)
	}
}

func TestStopEverythingAlsoStopsTheTraffic(t *testing.T) {
	w := newWorld(t)
	w.agent("a1")
	j := w.startDoc(trafficDoc("30s", "100"))
	w.until("the fault is in place", func() bool { n, _ := w.p.count(); return n == 1 })
	if w.load.running() != 1 {
		t.Fatal("no traffic")
	}
	if _, err := w.svc.ActivateKillSwitch(context.Background(), "sara", "site down"); err != nil {
		t.Fatal(err)
	}
	w.until("the traffic is off", func() bool { return w.load.running() == 0 })
	w.want(w.finished(j.RunID), runner.StatusInconclusive, "kill switch pressed by sara")
}

func TestLimitLoweredWhileWaitingIsRespected(t *testing.T) {
	w := newWorld(t)
	j := w.startDoc(trafficDoc("1s", "100"))
	if _, err := w.svc.SetTrafficLimit(context.Background(), "anna", "mesh", 0, 50); err != nil {
		t.Fatal(err)
	}
	w.agent("a1")
	w.want(w.finished(j.RunID), runner.StatusRejected, "exceed the limit of 50")
	if w.load.url != "" {
		t.Fatal("traffic was sent")
	}
}

func TestAgentKeepsItsOwnHardLimit(t *testing.T) {
	w := newWorld(t)
	server := *w.cfg // the agent's copy of the file is stricter than the server's
	server.Environments = map[string]safety.Environment{"mesh": w.cfg.Environments["mesh"], "other": {}}
	w.svc.Config = &server
	w.cfg = &safety.Config{Guardrails: server.Guardrails, Environments: map[string]safety.Environment{"mesh": {
		Load: &safety.TrafficConfig{StartLimit: 10, HardLimit: 20, Targets: server.Environments["mesh"].Load.Targets}}}}
	w.agent("a1")
	w.want(w.finished(w.startDoc(trafficDoc("1s", "100")).RunID), runner.StatusRejected, "exceed the limit of 20")
}

func TestAgentKeepsItsOwnTimeWindow(t *testing.T) {
	w := newWorld(t)
	server := *w.cfg // the server's copy of the file has no windows
	server.Environments = map[string]safety.Environment{"mesh": w.cfg.Environments["mesh"]}
	w.svc.Config = &server
	env := w.cfg.Environments["mesh"]
	later := strings.ToLower(time.Now().UTC().AddDate(0, 0, 3).Format("Mon"))
	env.Windows = &safety.WindowsConfig{Timezone: "UTC", Open: []safety.Window{{Days: []string{later}, From: "08:00", To: "18:00"}}}
	w.cfg = &safety.Config{Guardrails: server.Guardrails, Environments: map[string]safety.Environment{"mesh": env}}
	w.agent("a1")
	w.want(w.finished(w.start("1s").RunID), runner.StatusRejected, safety.CodeOutsideWindow)
	if _, i := w.p.count(); i != 0 {
		t.Fatal("something was injected")
	}
	j, err := w.svc.DryRun(context.Background(), "sara", doc("1s"))
	if err != nil {
		t.Fatal(err)
	}
	w.want(w.finished(j.RunID), runner.StatusDryRun, "")
}

// searchDoc looks for the traffic limit: 10, 20 requests/s, 40 s each.
func searchDoc() []byte {
	return []byte(`{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"limit","team":"qa"},"spec":{"environment":"mesh",
	"load":{"type":"k6","params":{"target":"gateway","pattern":"steps","rate":10,"step":10,"peak":20,"stepFor":"40s"}},
	"steadyState":[{"name":"errors","query":"q","max":0.01}],"recovery":{"within":"20s"},"observation":{"interval":"1s","maxGaps":3}}}`)
}

func TestASearchForTheLimitRunsWithoutAFault(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.cfg.Guardrails.MaxDuration = experiment.Duration(2 * time.Minute)
	w.agent("a1")
	j := w.startDoc(searchDoc())
	if j.Fault != "" || j.TargetKey != "mesh/load/gateway" {
		t.Fatalf("%+v", j)
	}
	w.until("traffic", func() bool { return w.load.running() == 1 })
	w.p.bad.Store(true)
	w.until("the traffic is off", func() bool { return w.load.running() == 0 })
	w.p.bad.Store(false)
	j = w.finished(j.RunID)
	w.want(j, runner.StatusMeasured, "holds less than 10 extra requests/s")
	if _, injected := w.p.count(); injected != 0 {
		t.Fatal("nothing may be injected")
	}
	b, err := w.store.LoadReport(context.Background(), j.RunID)
	if err != nil || !strings.Contains(string(b), `"limit":{"held":0,"brokeAt":10,`) {
		t.Fatalf("%v %s", err, b)
	}
	if ok, err := w.svc.DryRun(context.Background(), "sara", searchDoc()); err != nil {
		t.Fatal(err)
	} else {
		w.want(w.finished(ok.RunID), runner.StatusDryRun, "no traffic sent")
	}
}

func TestASearchWhoseAgentDiedIsClosedByTheNextOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.cfg.Guardrails.MaxDuration = experiment.Duration(2 * time.Minute)
	id := w.startDoc(searchDoc()).RunID
	// An agent took it and was never heard of again.
	if _, err := w.store.Claim(ctx, storage.ClaimRequest{Environment: "mesh", Owner: "dead", Kind: storage.JobRun, Lease: time.Millisecond, MaxConcurrent: 1}); err != nil {
		t.Fatal(err)
	}
	w.agent("a1")
	w.want(w.finished(id), runner.StatusInconclusive, "rolled back by agent a1")
	if l, ok, err := w.store.TryLock(ctx, "mesh/load/gateway", "probe", time.Second); err != nil || !ok {
		t.Fatalf("the target must be free again: %+v %v", l, err)
	}
}

func TestTokenOfAnotherEnvironmentGivesNoAccess(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	j := w.start("5s")
	as, err := w.svc.Claim(context.Background(), "mesh", "a1", storage.JobRun)
	if err != nil {
		t.Fatal(err)
	}
	hb := []byte(fmt.Sprintf(`{"token":%d}`, as.Token))
	for tok, want := range map[string]int{token + "2": 404, "wrong": 401, "": 401, token: 200} {
		if got := w.post(tok, "/agent/runs/"+j.RunID+"/heartbeat", hb); got != want {
			t.Errorf("token %q: %d, want %d", tok, got, want)
		}
	}
	if got := w.post(token+"2", "/agent/claim", []byte(`{"name":"x","kind":"run"}`)); got != 204 {
		t.Errorf("claim from another environment = %d, want 204 (nothing for it)", got)
	}
}

func TestLiveEventsResume(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	acc := &control.Accounts{Store: w.store, Audit: w.svc.Audit, Cost: 4}
	if _, err := acc.CreateUser(ctx, "test", "vera", "viewer", "long enough password"); err != nil {
		t.Fatal(err)
	}
	tok, _, err := acc.SignIn(ctx, "vera", "long enough password")
	if err != nil {
		t.Fatal(err)
	}
	w.agent("a1")
	id := w.start("2s").RunID
	// read returns the event numbers seen, and whether the end was announced.
	read := func(last string, max int) (ids []string, ended bool) {
		req, _ := http.NewRequest("GET", w.srv.URL+"/api/runs/"+id+"/events", nil)
		req.AddCookie(&http.Cookie{Name: "chaos_session", Value: tok})
		if last != "" {
			req.Header.Set("Last-Event-ID", last)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatal(res.Status)
		}
		for sc := bufio.NewScanner(res.Body); sc.Scan(); {
			if v, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
				if ids = append(ids, v); len(ids) == max {
					return ids, false
				}
			}
			ended = ended || sc.Text() == "event: end"
		}
		return ids, ended
	}
	a, _ := read("", 3) // the connection drops after 3 events
	b, ended := read(a[2], 1000)
	if !ended {
		t.Fatal("the stream must announce the end")
	}
	for i, v := range append(a, b...) {
		if v != fmt.Sprint(i+1) {
			t.Fatalf("gap or duplicate at %d: %v then %v", i, a, b)
		}
	}
	all, _ := w.store.Events(ctx, id, 0, 1000)
	if len(a)+len(b) != len(all) {
		t.Fatalf("saw %d of %d events", len(a)+len(b), len(all))
	}
}
