package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage/file"
)

func loadRec(o Options) (*rollback.Record, error) {
	return o.Store.(interface {
		LoadRun(context.Context, string) (*rollback.Record, error)
	}).LoadRun(context.Background(), o.RunID)
}

// failingStore wraps a store and fails saves for which fail returns true.
type failingStore struct {
	inner rollback.Saver
	fail  func(r *rollback.Record) bool
}

func (f *failingStore) SaveRun(ctx context.Context, r *rollback.Record) error {
	if f.fail(r) {
		return errors.New("disk full")
	}
	return f.inner.SaveRun(ctx, r)
}

// ---- fakes ----

type fakeInjector struct {
	mu          sync.Mutex
	targets     []plugins.Target
	resolveErr  error
	failInjectN int   // fail the Nth injection (1-based), 0 = never
	injectErr   error // how it fails; nil = "boom"
	rollbackErr error
	verifyErr   func(n int) error // n = verify call number
	active      map[string]bool   // target ID → fault active
	injected    []string
	rolledBack  []string
	verifyCalls int
	onInject    func()
	lost        func(n int) error // CheckActive result by call number (nil = still active)
	checkCalls  int
}

func (f *fakeInjector) Info() plugins.Info {
	return plugins.Info{Name: "fake.fault", TargetKind: "docker", UsesBlastRadius: true}
}
func (f *fakeInjector) ValidateParams(map[string]any) error { return nil }
func (f *fakeInjector) Resolve(context.Context, experiment.Target, map[string]any) ([]plugins.Target, error) {
	return f.targets, f.resolveErr
}
func (f *fakeInjector) Inject(_ context.Context, _ string, t plugins.Target, _ map[string]any) (plugins.Undo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onInject != nil {
		f.onInject()
	}
	if f.failInjectN > 0 && len(f.injected)+1 == f.failInjectN {
		f.injected = append(f.injected, "FAILED:"+t.ID)
		if f.injectErr != nil {
			return nil, f.injectErr
		}
		return nil, errors.New("boom")
	}
	f.injected = append(f.injected, t.ID)
	f.active[t.ID] = true
	return plugins.Undo{"id": t.ID}, nil
}
func (f *fakeInjector) Rollback(_ context.Context, _ string, t plugins.Target, _ plugins.Undo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rollbackErr != nil {
		return f.rollbackErr
	}
	f.rolledBack = append(f.rolledBack, t.ID)
	delete(f.active, t.ID)
	return nil
}
func (f *fakeInjector) Verify(context.Context, string, plugins.Target, plugins.Undo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verifyCalls++
	if f.verifyErr != nil {
		return f.verifyErr(f.verifyCalls)
	}
	return nil
}
func (f *fakeInjector) CheckActive(context.Context, string, plugins.Target, plugins.Undo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkCalls++
	if f.lost != nil {
		return f.lost(f.checkCalls)
	}
	return nil
}
func (f *fakeInjector) Sweep(context.Context, string) ([]string, error) { return nil, nil }
func (f *fakeInjector) ManualSteps(_ string, t plugins.Target, _ plugins.Undo) string {
	return "undo " + t.ID
}

// fakeMetrics returns values from a function of (query, call number).
type fakeMetrics struct {
	mu    sync.Mutex
	calls int
	fn    func(q string, n int) (float64, error)
}

func (m *fakeMetrics) Query(_ context.Context, q string) (float64, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	return m.fn(q, n)
}

func healthy() *fakeMetrics {
	return &fakeMetrics{fn: func(string, int) (float64, error) { return 0.001, nil }}
}

func pf(v float64) *float64 { return &v }

func targets(n int) []plugins.Target {
	out := make([]plugins.Target, n)
	for i := range out {
		out[i] = plugins.Target{Kind: "docker", ID: fmt.Sprintf("c%d", i+1), Name: fmt.Sprintf("c%d", i+1), Ready: true, OptedIn: true}
	}
	return out
}

func newExp(dur time.Duration) *experiment.Experiment {
	return &experiment.Experiment{
		Metadata: experiment.Metadata{Name: "test"},
		Version:  "v1",
		Spec: experiment.Spec{
			Environment: "local",
			Target:      experiment.Target{Kind: "docker", Selector: map[string]string{"app": "x"}},
			Fault:       &experiment.Fault{Type: "fake.fault"},
			BlastRadius: &experiment.BlastRadius{Mode: experiment.BlastPercent, Value: 50, MinHealthyRemaining: 1},
			Duration:    experiment.Duration(dur),
			SteadyState: []experiment.Check{{Name: "errors", Query: "q", Max: pf(0.01)}},
			AbortWhen:   []experiment.AbortRule{{Ref: "errors", Max: pf(0.1), For: experiment.Duration(30 * time.Millisecond)}},
			Recovery:    experiment.Recovery{Within: experiment.Duration(200 * time.Millisecond)},
			Observation: experiment.Observation{Interval: experiment.Duration(10 * time.Millisecond), MaxGaps: 3},
		},
	}
}

func setup(t *testing.T, inj *fakeInjector, m plugins.MetricSource, exp *experiment.Experiment) Options {
	t.Helper()
	if inj.active == nil {
		inj.active = map[string]bool{}
	}
	store, err := file.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return Options{
		RunID: "r1", Experiment: exp, Injector: inj, Registry: plugins.NewRegistry(inj),
		Metrics: m, Store: store, Seed: 42,
		PrecheckRetries: 2, PrecheckBackoff: time.Millisecond,
		RollbackRetries: 3, RollbackBackoff: time.Millisecond,
		VerifyInterval: 5 * time.Millisecond,
	}
}

// assertNothingActive is the core safety invariant: whatever happened, no fault remains.
func assertNothingActive(t *testing.T, inj *fakeInjector) {
	t.Helper()
	if len(inj.active) != 0 {
		t.Fatalf("fault left active on %v", inj.active)
	}
}

func assertStatus(t *testing.T, res *Result, want Status) {
	t.Helper()
	if res.Status != want {
		t.Fatalf("status = %s (%s), want %s", res.Status, res.Reason, want)
	}
	if res.ExitCode != want.ExitCode() {
		t.Fatalf("exit code = %d, want %d", res.ExitCode, want.ExitCode())
	}
}

// ---- tests ----

func TestHappyPathPasses(t *testing.T) {
	inj := &fakeInjector{targets: targets(4)}
	o := setup(t, inj, healthy(), newExp(50*time.Millisecond))
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusPassed)
	if len(inj.injected) != 2 {
		t.Fatalf("50%% of 4 should inject 2, got %v", inj.injected)
	}
	assertNothingActive(t, inj)
	rec, err := loadRec(o)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Final || len(rec.Pending()) != 0 {
		t.Fatalf("record not closed cleanly: final=%v pending=%d", rec.Final, len(rec.Pending()))
	}
}

func TestSameSeedSameTargets(t *testing.T) {
	pick := func() []string {
		inj := &fakeInjector{targets: targets(6)}
		Run(context.Background(), setup(t, inj, healthy(), newExp(20*time.Millisecond)))
		return inj.injected
	}
	a, b := pick(), pick()
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("same seed picked different targets: %v vs %v", a, b)
	}
}

func TestPrecheckEmptyQueryIsErrorNotZero(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	m := &fakeMetrics{fn: func(string, int) (float64, error) { return 0, plugins.ErrNoData }}
	res := Run(context.Background(), setup(t, inj, m, newExp(time.Second)))
	assertStatus(t, res, StatusError)
	if len(inj.injected) != 0 {
		t.Fatal("must not inject when pre-check has no data")
	}
}

func TestPrecheckMetricsDownRetriesThenError(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	m := &fakeMetrics{fn: func(string, int) (float64, error) { return 0, plugins.ErrMetricsUnavailable }}
	res := Run(context.Background(), setup(t, inj, m, newExp(time.Second)))
	assertStatus(t, res, StatusError)
	if m.calls != 2 {
		t.Fatalf("expected 2 attempts, got %d", m.calls)
	}
	if len(inj.injected) != 0 {
		t.Fatal("must not inject when metrics are down")
	}
}

func TestPrecheckUnhealthySkips(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	m := &fakeMetrics{fn: func(string, int) (float64, error) { return 0.5, nil }}
	res := Run(context.Background(), setup(t, inj, m, newExp(time.Second)))
	assertStatus(t, res, StatusSkipped)
	if len(inj.injected) != 0 {
		t.Fatal("must not inject into an unhealthy system")
	}
}

func TestBlastRadiusOutcomes(t *testing.T) {
	cases := []struct {
		name    string
		targets []plugins.Target
		want    Status
	}{
		{"no targets", nil, StatusError},
		{"single replica keeps min healthy", targets(1), StatusSkipped},
		{"not opted in", []plugins.Target{{ID: "a", Name: "a", Ready: true}}, StatusRejected},
		{"none ready", []plugins.Target{{ID: "a", Name: "a", OptedIn: true}, {ID: "b", Name: "b", OptedIn: true}}, StatusSkipped},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inj := &fakeInjector{targets: c.targets}
			res := Run(context.Background(), setup(t, inj, healthy(), newExp(time.Second)))
			assertStatus(t, res, c.want)
			if len(inj.injected) != 0 {
				t.Fatalf("injected %v", inj.injected)
			}
		})
	}
}

func TestDryRunInjectsNothing(t *testing.T) {
	inj := &fakeInjector{targets: targets(4)}
	o := setup(t, inj, healthy(), newExp(time.Second))
	o.DryRun = true
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusDryRun)
	if len(inj.injected) != 0 {
		t.Fatal("dry run injected")
	}
	if _, err := loadRec(o); err == nil {
		t.Fatal("dry run must not leave a rollback record")
	}
}

func TestPartialInjectionRollsBackAppliedOnes(t *testing.T) {
	inj := &fakeInjector{targets: targets(6), failInjectN: 2}
	exp := newExp(time.Second)
	exp.Spec.BlastRadius.Value = 50 // 3 targets
	res := Run(context.Background(), setup(t, inj, healthy(), exp))
	assertStatus(t, res, StatusError)
	if len(inj.injected) != 2 {
		t.Fatalf("should stop after the failed injection, got %v", inj.injected)
	}
	// Both the applied one AND the failed one ("maybe applied") get a rollback attempt.
	if len(inj.rolledBack) != 2 {
		t.Fatalf("expected rollback of applied + maybe-applied, got %v", inj.rolledBack)
	}
	assertNothingActive(t, inj)
}

// A disruption budget refused: that is no error, and nothing to roll back there.
func TestARefusedTargetIsNotHit(t *testing.T) {
	refused := fmt.Errorf("%w: t1 is protected", plugins.ErrRefused)
	for n, want := range map[int]struct {
		status     Status
		reason     string
		rolledBack int
	}{
		1: {StatusSkipped, "refused: t1 is protected — nothing injected", 0},
		3: {StatusInconclusive, "only 2 of 3 targets could be hit, then refused: t1 is protected — applied injections were rolled back", 2},
	} {
		inj := &fakeInjector{targets: targets(6), failInjectN: n, injectErr: refused}
		exp := newExp(time.Second)
		exp.Spec.BlastRadius.Value = 50 // 3 targets
		res := Run(context.Background(), setup(t, inj, healthy(), exp))
		assertStatus(t, res, want.status)
		if res.Reason != want.reason || len(inj.rolledBack) != want.rolledBack {
			t.Errorf("refused at %d: %q, rolled back %v", n, res.Reason, inj.rolledBack)
		}
		if hit := res.Selection.Selected; len(hit) != want.rolledBack {
			t.Errorf("refused at %d: the report says that %v were hit", n, hit)
		}
		assertNothingActive(t, inj)
	}
}

func TestAbortRuleFiresAndFails(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	// Healthy for pre-check, then error rate 0.5 (breaches abort rule max 0.1),
	// then healthy again during recovery.
	var injectedAt time.Time
	inj.onInject = func() { injectedAt = time.Now() }
	m := &fakeMetrics{fn: func(string, int) (float64, error) {
		if !injectedAt.IsZero() && len(inj.active) > 0 {
			return 0.5, nil
		}
		return 0.001, nil
	}}
	res := Run(context.Background(), setup(t, inj, m, newExp(5*time.Second)))
	assertStatus(t, res, StatusFailed)
	if res.FinishedAt.Sub(res.StartedAt) > 3*time.Second {
		t.Fatal("abort rule should have stopped the run early")
	}
	assertNothingActive(t, inj)
}

func TestHypothesisBrokenWithoutAbortRuleFails(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	exp := newExp(60 * time.Millisecond)
	exp.Spec.AbortWhen = nil
	m := &fakeMetrics{fn: func(string, int) (float64, error) {
		if len(inj.active) > 0 {
			return 0.05, nil // above steady-state max 0.01
		}
		return 0.001, nil
	}}
	res := Run(context.Background(), setup(t, inj, m, exp))
	assertStatus(t, res, StatusFailed)
	assertNothingActive(t, inj)
}

func TestMetricsLostMidRunAbortsInconclusive(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	m := &fakeMetrics{fn: func(string, int) (float64, error) {
		if len(inj.active) > 0 {
			return 0, plugins.ErrMetricsUnavailable
		}
		return 0.001, nil
	}}
	res := Run(context.Background(), setup(t, inj, m, newExp(5*time.Second)))
	assertStatus(t, res, StatusInconclusive)
	if res.FinishedAt.Sub(res.StartedAt) > 3*time.Second {
		t.Fatal("blind run should abort early")
	}
	assertNothingActive(t, inj)
}

func TestUserAbortDuringObservationRollsBack(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	ctx, cancel := context.WithCancel(context.Background())
	inj.onInject = func() { time.AfterFunc(30*time.Millisecond, cancel) }
	res := Run(ctx, setup(t, inj, healthy(), newExp(5*time.Second)))
	assertStatus(t, res, StatusInconclusive)
	assertNothingActive(t, inj)
}

func TestRollbackFailureNeedsManualIntervention(t *testing.T) {
	inj := &fakeInjector{targets: targets(2), rollbackErr: errors.New("api down")}
	o := setup(t, inj, healthy(), newExp(30*time.Millisecond))
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusNeedsManualIntervention)
	if len(res.ManualSteps) == 0 {
		t.Fatal("expected manual undo steps")
	}
	rec, _ := loadRec(o)
	if len(rec.Pending()) == 0 {
		t.Fatal("record must still list the item that could not be rolled back (for cleanup)")
	}
}

func TestStillFaultyAfterRollbackNeedsManualIntervention(t *testing.T) {
	inj := &fakeInjector{targets: targets(2), verifyErr: func(int) error { return fmt.Errorf("%w: still paused", plugins.ErrStillFaulty) }}
	res := Run(context.Background(), setup(t, inj, healthy(), newExp(30*time.Millisecond)))
	assertStatus(t, res, StatusNeedsManualIntervention)
}

func TestSlowRecoveryFails(t *testing.T) {
	inj := &fakeInjector{targets: targets(2), verifyErr: func(int) error { return errors.New("1/2 ready") }}
	res := Run(context.Background(), setup(t, inj, healthy(), newExp(30*time.Millisecond)))
	assertStatus(t, res, StatusFailed)
	assertNothingActive(t, inj)
}

func TestRecoveryWaitsForTargets(t *testing.T) {
	inj := &fakeInjector{targets: targets(2), verifyErr: func(n int) error {
		if n < 3 {
			return errors.New("not ready yet")
		}
		return nil
	}}
	res := Run(context.Background(), setup(t, inj, healthy(), newExp(30*time.Millisecond)))
	assertStatus(t, res, StatusPassed)
	if res.RecoveredIn == nil {
		t.Fatal("recovery time not recorded")
	}
}

func TestExitCodes(t *testing.T) {
	want := map[Status]int{
		StatusPassed: 0, StatusDryRun: 0, StatusFailed: 1, StatusInconclusive: 2, StatusSkipped: 2,
		StatusRejected: 2, StatusCancelled: 2, StatusError: 3, StatusNeedsManualIntervention: 4,
	}
	for s, code := range want {
		if s.ExitCode() != code {
			t.Errorf("%s → %d, want %d", s, s.ExitCode(), code)
		}
		if !s.Final() {
			t.Errorf("%s should be final", s)
		}
	}
}

func TestRecoveryUnmeasurableIsInconclusive(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	rolledBack := false
	m := &fakeMetrics{fn: func(string, int) (float64, error) {
		if len(inj.rolledBack) > 0 {
			rolledBack = true
		}
		if rolledBack {
			return 0, plugins.ErrMetricsUnavailable
		}
		return 0.001, nil
	}}
	res := Run(context.Background(), setup(t, inj, m, newExp(30*time.Millisecond)))
	assertStatus(t, res, StatusInconclusive)
	assertNothingActive(t, inj)
}

// ---- fixes from the code review ----

// Open point 1: a fault must never be applied without its intent stored.
func TestNoInjectionWithoutStoredIntent(t *testing.T) {
	inj := &fakeInjector{targets: targets(4)}
	o := setup(t, inj, healthy(), newExp(50*time.Millisecond))
	// The second target's intent cannot be stored.
	o.Store = &failingStore{inner: o.Store, fail: func(r *rollback.Record) bool {
		return len(r.Items) == 2 && r.Items[1].State == rollback.ItemIntent
	}}
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusError)
	if len(inj.injected) != 1 {
		t.Fatalf("injected %v, want only the first target (its intent was stored)", inj.injected)
	}
	assertNothingActive(t, inj)
}

func TestStoreDownAtStartInjectsNothing(t *testing.T) {
	inj := &fakeInjector{targets: targets(4)}
	m := healthy()
	o := setup(t, inj, m, newExp(50*time.Millisecond))
	o.Store = &failingStore{inner: o.Store, fail: func(*rollback.Record) bool { return true }}
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusError)
	if len(inj.injected) != 0 || m.calls != 0 {
		t.Fatalf("store down: injected %v, %d metric queries; want nothing at all", inj.injected, m.calls)
	}
}

// Open point 3: maxTargets caps percent mode too.
func TestMaxTargetsCapsPercentMode(t *testing.T) {
	inj := &fakeInjector{targets: targets(10)}
	o := setup(t, inj, healthy(), newExp(30*time.Millisecond))
	o.MaxTargets = 2
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusPassed)
	if len(inj.injected) != 2 || res.Selection.CappedBy == "" {
		t.Fatalf("50%% of 10 capped at 2: injected %v, cappedBy %q", inj.injected, res.Selection.CappedBy)
	}
}

// Open point 4: "for" on a steady-state check tolerates a short blip but
// still fails a sustained violation.
func TestSteadyStateForToleratesShortBlip(t *testing.T) {
	blip := func(bad func(n int) bool) *fakeMetrics {
		return &fakeMetrics{fn: func(_ string, n int) (float64, error) {
			if bad(n) {
				return 0.5, nil
			}
			return 0.001, nil
		}}
	}
	exp := func(f time.Duration) *experiment.Experiment {
		e := newExp(300 * time.Millisecond)
		e.Spec.AbortWhen = nil
		e.Spec.SteadyState[0].For = experiment.Duration(f)
		return e
	}
	// One bad sample (call 3 = the 2nd observation tick).
	one := func(n int) bool { return n == 3 }
	res := Run(context.Background(), setup(t, &fakeInjector{targets: targets(2)}, blip(one), exp(0)))
	assertStatus(t, res, StatusFailed) // strict default: one sample fails
	res = Run(context.Background(), setup(t, &fakeInjector{targets: targets(2)}, blip(one), exp(100*time.Millisecond)))
	assertStatus(t, res, StatusPassed) // tolerated by for: 100ms
	// Bad from the 2nd tick on, for the rest of the run: fails even with for.
	res = Run(context.Background(), setup(t, &fakeInjector{targets: targets(2)}, blip(func(n int) bool { return n >= 3 && n < 40 }), exp(100*time.Millisecond)))
	assertStatus(t, res, StatusFailed)
	if !strings.Contains(res.Reason, "for 100ms") {
		t.Fatalf("reason %q should say the violation lasted the 'for' duration", res.Reason)
	}
}

// Gap G3: if the platform can't be reached while checking recovery, the
// result is unknown (Inconclusive), not a recovery failure (Failed).
func TestPlatformUnreachableDuringVerifyIsInconclusive(t *testing.T) {
	inj := &fakeInjector{targets: targets(2), verifyErr: func(int) error {
		return plugins.Unavailable(errors.New("dial tcp: connection refused"))
	}}
	res := Run(context.Background(), setup(t, inj, healthy(), newExp(30*time.Millisecond)))
	assertStatus(t, res, StatusInconclusive)
	if !strings.Contains(res.Reason, "could not be measured") {
		t.Fatalf("reason %q should say recovery could not be measured", res.Reason)
	}
	assertNothingActive(t, inj)
}

// Gap G4: a fault that vanishes on its own (Toxiproxy restarted) must not
// end in Passed — the observation after that proves nothing.
func TestFaultLostMidRunIsInconclusive(t *testing.T) {
	inj := &fakeInjector{targets: targets(2), lost: func(n int) error {
		if n >= 3 {
			return fmt.Errorf("%w: toxic gone", plugins.ErrFaultLost)
		}
		return nil
	}}
	res := Run(context.Background(), setup(t, inj, healthy(), newExp(300*time.Millisecond)))
	assertStatus(t, res, StatusInconclusive)
	if !strings.Contains(res.Reason, "disappeared") {
		t.Fatalf("reason %q should say the fault disappeared", res.Reason)
	}
	if len(inj.rolledBack) != 1 {
		t.Fatalf("rollback must still run (idempotent): rolled back %v", inj.rolledBack)
	}
	assertNothingActive(t, inj)

	// A check that can't reach the platform only warns.
	inj = &fakeInjector{targets: targets(2), lost: func(int) error { return plugins.Unavailable(errors.New("timeout")) }}
	res = Run(context.Background(), setup(t, inj, healthy(), newExp(50*time.Millisecond)))
	assertStatus(t, res, StatusPassed)
}

// Gap G4, found live: restarting Toxiproxy both removes the toxic and drops
// every connection. A break seen after the fault was last confirmed in place
// is not evidence (Inconclusive); a break seen while it was confirmed is (Failed).
func TestBreakAfterFaultLostIsNotEvidence(t *testing.T) {
	run := func(badFromCall int) *Result {
		inj := &fakeInjector{targets: targets(2), lost: func(n int) error {
			switch {
			case n == 1:
				return nil // tick 1: confirmed in place
			case n == 2:
				return plugins.Unavailable(errors.New("EOF")) // tick 2: restarting
			default:
				return fmt.Errorf("%w: toxic gone", plugins.ErrFaultLost) // tick 3: back, empty
			}
		}}
		m := &fakeMetrics{fn: func(_ string, n int) (float64, error) {
			if len(inj.rolledBack) == 0 && n >= badFromCall {
				return 0.05, nil // breaks the hypothesis (max 0.01), not the abort rule (0.1)
			}
			return 0.001, nil
		}}
		e := newExp(time.Second)
		return Run(context.Background(), setup(t, inj, m, e))
	}
	// Metric calls: 1 = pre-check, 2 = tick 1, 3 = tick 2. Each tick checks the
	// fault before sampling, so a break in tick 1 follows tick 1's confirmation.
	res := run(3) // breaks at tick 2, after the last confirmation (tick 1)
	assertStatus(t, res, StatusInconclusive)
	if !strings.Contains(res.Reason, "not evidence") {
		t.Fatalf("reason %q", res.Reason)
	}
	res = run(2) // breaks at tick 1, while the fault was confirmed
	assertStatus(t, res, StatusFailed)
}

// Review finding: an abort rule that fires while the fault cannot be confirmed
// (Toxiproxy restarting) is the tool's outage, not the system's: Inconclusive.
func TestAbortWhileFaultUnconfirmedIsNotEvidence(t *testing.T) {
	inj := &fakeInjector{targets: targets(2), lost: func(n int) error {
		if n == 1 {
			return nil // tick 1: confirmed
		}
		return plugins.Unavailable(errors.New("connection refused")) // restarting from tick 2 on
	}}
	m := &fakeMetrics{fn: func(_ string, n int) (float64, error) {
		if len(inj.rolledBack) == 0 && n >= 3 {
			return 0.5, nil // over the abort rule (max 0.1) from tick 2 on
		}
		return 0.001, nil
	}}
	res := Run(context.Background(), setup(t, inj, m, newExp(time.Second)))
	assertStatus(t, res, StatusInconclusive)
	if !strings.Contains(res.Reason, "abort rule") || !strings.Contains(res.Reason, "connection refused") {
		t.Fatalf("reason %q", res.Reason)
	}
}

// The report must say who stopped a run, not always "user".
func TestAbortCauseIsReported(t *testing.T) {
	inj := &fakeInjector{targets: targets(2)}
	ctx, cancel := context.WithCancelCause(context.Background())
	inj.onInject = func() {
		time.AfterFunc(30*time.Millisecond, func() { cancel(errors.New("kill switch pressed by sara")) })
	}
	res := Run(ctx, setup(t, inj, healthy(), newExp(5*time.Second)))
	assertStatus(t, res, StatusInconclusive)
	assertNothingActive(t, inj)
	if !strings.Contains(res.Reason, "kill switch pressed by sara") {
		t.Fatalf("reason = %q", res.Reason)
	}
}
