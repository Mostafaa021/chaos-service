package rollback

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

type recInjector struct {
	order     []string
	failFirst int // fail this many calls before succeeding
	calls     int
	sweep     []string
	located   string // namespace given to Locate
}

func (r *recInjector) Locate(t experiment.Target) { r.located = t.Namespace }

func (r *recInjector) Info() plugins.Info                  { return plugins.Info{Name: "f"} }
func (r *recInjector) ValidateParams(map[string]any) error { return nil }
func (r *recInjector) Resolve(context.Context, experiment.Target, map[string]any) ([]plugins.Target, error) {
	return nil, nil
}
func (r *recInjector) Inject(context.Context, string, plugins.Target, map[string]any) (plugins.Undo, error) {
	return nil, nil
}
func (r *recInjector) Rollback(_ context.Context, _ string, t plugins.Target, _ plugins.Undo) error {
	r.calls++
	if r.calls <= r.failFirst {
		return errors.New("transient")
	}
	r.order = append(r.order, t.ID)
	return nil
}
func (r *recInjector) Verify(context.Context, string, plugins.Target, plugins.Undo) error { return nil }
func (r *recInjector) Sweep(context.Context, string) ([]string, error)                    { return r.sweep, nil }
func (r *recInjector) ManualSteps(string, plugins.Target, plugins.Undo) string            { return "" }

type memSaver struct{ saves int }

func (m *memSaver) SaveRun(context.Context, *Record) error { m.saves++; return nil }

func TestMayHaveActiveFault(t *testing.T) {
	r := record() // 3 applied items
	if !r.MayHaveActiveFault() {
		t.Fatal("applied items may be active")
	}
	for i := range r.Items {
		r.Items[i].State = ItemRolledBack
	}
	r.Final, r.ExitCode = true, 0
	if r.MayHaveActiveFault() {
		t.Fatal("all rolled back and passed: nothing active")
	}
	r.ExitCode = 4 // verification found the fault still active after rollback
	if !r.MayHaveActiveFault() {
		t.Fatal("NeedsManualIntervention must count as possibly active")
	}
}

func record() *Record {
	r := &Record{RunID: "r1", Fault: "f"}
	for _, id := range []string{"a", "b", "c"} {
		i := r.AddIntent("f", plugins.Target{ID: id, Name: id})
		r.Items[i].State = ItemApplied
	}
	return r
}

func TestReverseOrderRetriesAndSweep(t *testing.T) {
	inj := &recInjector{failFirst: 2, sweep: []string{"leftover"}}
	store := &memSaver{}
	x := &Executor{Registry: plugins.NewRegistry(inj), Store: store, Retries: 5, Backoff: time.Millisecond}
	rec := record()
	out := x.Run(context.Background(), rec)
	if !out.OK() || out.RolledBack != 3 {
		t.Fatalf("outcome %+v", out)
	}
	if got := inj.order; len(got) != 3 || got[0] != "c" || got[2] != "a" {
		t.Fatalf("rollback order %v, want reverse of injection (c b a)", got)
	}
	if len(out.Swept) != 1 {
		t.Fatal("sweep result missing")
	}
	if len(rec.Pending()) != 0 {
		t.Fatal("items still pending")
	}
	if store.saves == 0 {
		t.Fatal("executor must save progress")
	}
}

func TestGivesUpAfterRetries(t *testing.T) {
	inj := &recInjector{failFirst: 1000}
	x := &Executor{Registry: plugins.NewRegistry(inj), Retries: 3, Backoff: time.Millisecond}
	rec := record()
	out := x.Run(context.Background(), rec)
	if out.OK() || len(out.Failed) != 3 {
		t.Fatalf("outcome %+v", out)
	}
	if rec.Items[0].Attempts != 3 {
		t.Fatalf("attempts = %d, want 3", rec.Items[0].Attempts)
	}
}

func TestRollbackIgnoresCancelledContext(t *testing.T) {
	// A user abort (cancelled ctx) must never stop a rollback.
	inj := &recInjector{}
	x := &Executor{Registry: plugins.NewRegistry(inj), Backoff: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out := x.Run(ctx, record()); !out.OK() || out.RolledBack != 3 {
		t.Fatalf("outcome %+v", out)
	}
}

// Review finding: an unknown fault type can't be swept, so it must not count as clean.
// A run that died before its first injection has no item that would tell the
// plugin where to look.
func TestSweepIsToldWhereTheRunWorked(t *testing.T) {
	inj := &recInjector{}
	x := &Executor{Registry: plugins.NewRegistry(inj)}
	x.Run(context.Background(), &Record{RunID: "r1", Fault: "f", Target: experiment.Target{Namespace: "shop"}})
	if inj.located != "shop" {
		t.Fatalf("located %q", inj.located)
	}
}

func TestSweepOfUnknownFaultIsNotClean(t *testing.T) {
	x := &Executor{Registry: plugins.NewRegistry(&recInjector{}), Backoff: time.Millisecond}
	out := x.Run(context.Background(), &Record{RunID: "r1", Fault: "docker.container_stop"})
	if out.OK() || out.SweepError == "" {
		t.Fatalf("sweep for an unknown fault must fail, got %+v", out)
	}
}

// Review finding: heartbeats come once per observation interval, so the
// longest allowed interval must leave a live run clearly "alive".
func TestHeartbeatIntervalFitsStaleAfter(t *testing.T) {
	if 2*experiment.MaxObservationInterval > StaleAfter {
		t.Fatalf("MaxObservationInterval %s is too close to StaleAfter %s", experiment.MaxObservationInterval, StaleAfter)
	}
}
