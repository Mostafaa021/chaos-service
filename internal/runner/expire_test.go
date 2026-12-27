package runner

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// datedInjector notes the end time of each injection and when it was undone.
type datedInjector struct {
	*fakeInjector
	until  time.Time
	untils []time.Time
	undone time.Time
}

func (d *datedInjector) ExpireAt(t time.Time) { d.until = t }
func (d *datedInjector) SweepExpired(context.Context, time.Time) (removed, undated []plugins.Leftover, err error) {
	return nil, nil, nil
}
func (d *datedInjector) Inject(ctx context.Context, runID string, t plugins.Target, p map[string]any) (plugins.Undo, error) {
	d.untils = append(d.untils, d.until)
	time.Sleep(20 * time.Second) // a slow one
	return d.fakeInjector.Inject(ctx, runID, t, p)
}
func (d *datedInjector) Rollback(ctx context.Context, runID string, t plugins.Target, u plugins.Undo) error {
	d.undone = time.Now()
	return d.fakeInjector.Rollback(ctx, runID, t, u)
}

func TestEveryFaultGetsAnEndTimeThatTheRunItselfNeverReaches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeInjector{targets: targets(4)}
		exp := newExp(2 * time.Minute)
		o := setup(t, fake, healthy(), exp)
		inj := &datedInjector{fakeInjector: fake}
		o.Injector, o.Registry = inj, plugins.NewRegistry(inj)
		began := time.Now()
		assertStatus(t, Run(context.Background(), o), StatusPassed)
		if len(inj.untils) < 2 {
			t.Fatalf("needs several targets: %v", inj.untils)
		}
		for i, until := range inj.untils {
			at := time.Duration(i) * 20 * time.Second
			want := at + time.Duration(len(inj.untils)-i)*30*time.Second + 2*time.Minute + time.Minute
			if got := until.Sub(began); got < want || got > want+time.Second {
				t.Errorf("injection %d ends after %s, want %s", i, got, want)
			}
			if !inj.undone.Before(until) {
				t.Errorf("injection %d: undone at %s, after its end time %s", i, inj.undone, until)
			}
		}
	})
}
