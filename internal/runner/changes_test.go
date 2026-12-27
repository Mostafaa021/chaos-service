package runner

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// watchingInjector is a fakeInjector that also tells what changes at the target.
type watchingInjector struct {
	*fakeInjector
	startErr error
	look     func(n int) (plugins.Changes, error) // n = number of the look
	looks    int
}

func (w *watchingInjector) WatchChanges(_ context.Context, _ experiment.Target, selected []plugins.Target) (func(context.Context) (plugins.Changes, error), error) {
	if len(selected) == 0 {
		return nil, errors.New("the injector must know the targets of the run")
	}
	return func(context.Context) (plugins.Changes, error) { w.looks++; return w.look(w.looks) }, w.startErr
}

// runWatched runs an experiment of the given length; m = nil means healthy.
func runWatched(t *testing.T, dur time.Duration, f *fakeInjector, m plugins.MetricSource, look func(n int) (plugins.Changes, error)) (*Result, *watchingInjector) {
	t.Helper()
	if m == nil {
		m = healthy()
	}
	f.targets = targets(2)
	w := &watchingInjector{fakeInjector: f, look: look}
	o := setup(t, f, m, newExp(dur))
	o.Injector, o.Registry = w, plugins.NewRegistry(w)
	res := Run(context.Background(), o)
	assertNothingActive(t, f)
	return res, w
}

// from returns c from the nth look on.
func from(n int, c plugins.Changes) func(int) (plugins.Changes, error) {
	return func(i int) (plugins.Changes, error) {
		if i < n {
			return plugins.Changes{}, nil
		}
		return c, nil
	}
}

func assertReason(t *testing.T, res *Result, want string) {
	t.Helper()
	if !strings.Contains(res.Reason, want) {
		t.Fatalf("reason %q should contain %q", res.Reason, want)
	}
}

// A deploy replaces the pod with the fault too: the reason must be the deploy.
func TestADeployDuringTheRunEndsItInconclusive(t *testing.T) {
	f := &fakeInjector{lost: func(n int) error {
		if n >= 3 {
			return plugins.ErrFaultLost
		}
		return nil
	}}
	begin := time.Now()
	res, _ := runWatched(t, 30*time.Second, f, nil, from(3, plugins.Changes{Deploy: "Deployment/pay is being rolled out"}))
	assertStatus(t, res, StatusInconclusive)
	assertReason(t, res, "a deploy happened during the run (Deployment/pay is being rolled out)")
	if len(f.rolledBack) != 1 || time.Since(begin) > 10*time.Second {
		t.Fatalf("it must roll back at once: %v after %s", f.rolledBack, time.Since(begin))
	}
}

func TestADeletedTargetEndsTheRunWithAnErrorAndNoWaitForRecovery(t *testing.T) {
	f := &fakeInjector{verifyErr: func(int) error { return errors.New("0/2 pods ready") }}
	res, _ := runWatched(t, 30*time.Second, f, nil, from(2, plugins.Changes{Gone: "namespace shop was deleted"}))
	assertStatus(t, res, StatusError)
	assertReason(t, res, "the target was deleted during the run: namespace shop was deleted")
	if len(f.rolledBack) != 1 || f.verifyCalls != 0 {
		t.Fatalf("rolled back %v, verified %d times", f.rolledBack, f.verifyCalls)
	}
}

func TestAnEvictionIsANoteAndTheRunStillPasses(t *testing.T) {
	res, w := runWatched(t, 60*time.Millisecond, &fakeInjector{}, nil, func(n int) (plugins.Changes, error) {
		if n == 2 {
			return plugins.Changes{Notes: []string{"pod b was evicted"}}, nil
		}
		return plugins.Changes{}, nil
	})
	assertStatus(t, res, StatusPassed)
	if !slices.Equal(res.Notes, []string{"pod b was evicted"}) || w.looks < 3 {
		t.Fatalf("notes %q after %d looks", res.Notes, w.looks)
	}
	if !slices.ContainsFunc(res.Events, func(e Event) bool {
		return e.Type == "warn" && e.Message == "changed during the run: pod b was evicted"
	}) {
		t.Fatalf("not in the timeline: %+v", res.Events)
	}
}

// What broke before the deploy was the fault's doing, and stays a failure.
func TestABreakBeforeTheDeployStaysAFailure(t *testing.T) {
	f := &fakeInjector{}
	m := &fakeMetrics{fn: func(_ string, n int) (float64, error) {
		if n == 2 {
			return 0.05, nil // tick 1: over the hypothesis, below the abort rule
		}
		return 0.001, nil
	}}
	res, _ := runWatched(t, 30*time.Second, f, m, from(3, plugins.Changes{Deploy: "Deployment/pay is being rolled out"}))
	assertStatus(t, res, StatusFailed)
	assertReason(t, res, "hypothesis broken")
	if !slices.Equal(res.Notes, []string{"Deployment/pay is being rolled out"}) {
		t.Fatalf("the report must still tell the deploy: %q", res.Notes)
	}
}

// The deploy or the deletion can also come after the observation, while the run
// waits for the recovery. Then "did not recover" would blame the wrong thing.
func TestAChangeWhileWaitingForTheRecoveryIsNotAFailure(t *testing.T) {
	for name, c := range map[string]struct {
		change plugins.Changes
		want   Status
	}{
		"deploy":  {plugins.Changes{Deploy: "Deployment/pay is being rolled out"}, StatusInconclusive},
		"deleted": {plugins.Changes{Gone: "Deployment/pay was deleted"}, StatusError},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeInjector{verifyErr: func(int) error { return errors.New("1/2 pods ready") }}
			res, _ := runWatched(t, 30*time.Millisecond, f, nil, func(int) (plugins.Changes, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				if len(f.rolledBack) > 0 {
					return c.change, nil
				}
				return plugins.Changes{}, nil
			})
			assertStatus(t, res, c.want)
		})
	}
}

func TestALookThatFailsOnlyWarnsOnceAndKeepsItsNotes(t *testing.T) {
	res, _ := runWatched(t, 80*time.Millisecond, &fakeInjector{}, nil, func(n int) (plugins.Changes, error) {
		if n == 1 {
			return plugins.Changes{Notes: []string{"scaled"}}, errors.New("timeout")
		}
		return plugins.Changes{}, errors.New("timeout")
	})
	assertStatus(t, res, StatusPassed)
	warned := 0
	for _, e := range res.Events {
		if strings.Contains(e.Message, "could not check for a deploy") {
			warned++
		}
	}
	if warned != 1 || !slices.Equal(res.Notes, []string{"scaled"}) {
		t.Fatalf("warned %d times, notes %q", warned, res.Notes)
	}
}

func TestNothingIsInjectedIntoATargetThatCannotBeWatched(t *testing.T) {
	f := &fakeInjector{targets: targets(2)}
	w := &watchingInjector{fakeInjector: f, startErr: errors.New("connection refused")}
	o := setup(t, f, healthy(), newExp(time.Second))
	o.Injector = w
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusError)
	if len(f.injected) != 0 {
		t.Fatalf("injected %v", f.injected)
	}
}

func TestAnAbortedRunStaysAbortedAlsoAfterADeploy(t *testing.T) {
	f := &fakeInjector{targets: targets(2)}
	w := &watchingInjector{fakeInjector: f, look: func(int) (plugins.Changes, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.rolledBack) > 0 {
			return plugins.Changes{Deploy: "Deployment/pay is being rolled out"}, nil
		}
		return plugins.Changes{}, nil
	}}
	ctx, cancel := context.WithCancelCause(context.Background())
	f.onInject = func() { time.AfterFunc(30*time.Millisecond, func() { cancel(errors.New("stopped by sara")) }) }
	o := setup(t, f, healthy(), newExp(5*time.Second))
	o.Injector = w
	res := Run(ctx, o)
	assertStatus(t, res, StatusInconclusive)
	assertReason(t, res, "stopped by sara")
}
