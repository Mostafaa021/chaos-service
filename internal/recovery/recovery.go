// Package recovery cleans up a run whose runner is gone: it rolls back what the
// record says may still be active, sweeps by run ID, and checks the targets
// themselves before calling the run clean (design §11–§12). `chaosctl cleanup`
// and the agent (for a run whose lease expired) use the same code.
package recovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/runner"
)

// Store is what recovery needs from storage.
type Store interface {
	rollback.Saver
	ReleaseLocksHeldBy(ctx context.Context, runID string) ([]string, error)
}

// Runner recovers runs of one environment.
type Runner struct {
	Registry *plugins.Registry
	Store    Store
	Log      func(format string, a ...any) // one line each, without a newline
	Backoff  time.Duration                 // before the first retry, doubles (0 = the executor's default)
	By       string                        // named in the run's reason (default "chaosctl cleanup")
}

func (x *Runner) logf(format string, a ...any) {
	if x.Log != nil {
		x.Log(format, a...)
	}
}

// Run rolls back what is pending, then checks every rolled-back item
// on the target itself before calling the run clean: a NeedsManualIntervention
// run usually has nothing pending (its rollback "succeeded", verification
// found the fault still there), so the record alone proves nothing.
func (x *Runner) Run(ctx context.Context, rec *rollback.Record) (clean bool) {
	reg, store := x.Registry, x.Store
	by := x.By
	if by == "" {
		by = "chaosctl cleanup"
	}
	pending := len(rec.Pending())
	x.logf("run %s (%s, status %s): %d pending item(s)", rec.RunID, rec.Experiment, rec.Status, pending)
	ex := &rollback.Executor{Registry: reg, Store: store, Backoff: x.Backoff, Log: func(f string, a ...any) { x.logf("  "+f, a...) }}
	out := ex.Run(ctx, rec)
	if !out.OK() {
		rec.Final, rec.Status, rec.ExitCode = true, string(runner.StatusNeedsManualIntervention), 4
		rec.Reason = fmt.Sprintf("cleanup: %d item(s) could not be rolled back %s", len(out.Failed), out.SweepError)
		_ = store.SaveRun(ctx, rec)
		x.logf("  ✗ %s", rec.Reason)
		for _, it := range out.Failed {
			if inj, err := reg.Get(it.Plugin); err == nil {
				x.logf("    undo by hand: %s", inj.ManualSteps(rec.RunID, it.Target, it.Undo))
			}
		}
		return false
	}
	if bad := x.verifyRolledBack(ctx, rec); len(bad) > 0 {
		rec.Final, rec.Status, rec.ExitCode = true, string(runner.StatusNeedsManualIntervention), 4
		rec.Reason = fmt.Sprintf("cleanup: %d item(s) still faulty or not confirmed clean after rollback", len(bad))
		_ = store.SaveRun(ctx, rec)
		x.logf("  ✗ %s", rec.Reason)
		for _, it := range bad {
			if inj, err := reg.Get(it.Plugin); err == nil {
				x.logf("    undo by hand: %s", inj.ManualSteps(rec.RunID, it.Target, it.Undo))
			}
		}
		return false
	}
	switch {
	case !rec.Final:
		rec.Final, rec.Status, rec.ExitCode = true, string(runner.StatusInconclusive), 2
		rec.Reason = "runner lost mid-run; rolled back by " + by
	case rec.ExitCode == 4:
		// A NeedsManualIntervention run is now clean. The record holds the
		// target's current state (its stored report keeps the original
		// verdict), so it stops counting as "fault may be active" and the
		// target can be locked again.
		rec.ExitCode = 2
		rec.Status = string(runner.StatusInconclusive)
		rec.Reason = "was NeedsManualIntervention; rolled back by " + by
	}
	_ = store.SaveRun(ctx, rec)
	// Nothing of this run is active any more: free its target lock now rather
	// than after the TTL, so a Jenkins retry can run straight away.
	if released, err := store.ReleaseLocksHeldBy(ctx, rec.RunID); err != nil {
		x.logf("  could not release locks of %s: %v", rec.RunID, err)
	} else if len(released) > 0 {
		x.logf("  released target lock %s", strings.Join(released, ", "))
	}
	x.logf("  ✓ clean (%d rolled back, %d swept)", out.RolledBack, len(out.Swept))
	return true
}

// verifyRolledBack checks each rolled-back item on the platform once. It
// returns the items whose fault is still active; for a run that already ended
// in NeedsManualIntervention, also the items it could not check at all (that
// verdict is only lifted on positive evidence). For other runs, a target that
// is merely still recovering (pods not ready yet) is not a fault left behind.
func (x *Runner) verifyRolledBack(ctx context.Context, rec *rollback.Record) []rollback.Item {
	var bad []rollback.Item
	for _, it := range rec.Items {
		if it.State != rollback.ItemRolledBack || it.Undo == nil {
			continue
		}
		inj, err := x.Registry.Get(it.Plugin)
		if err != nil {
			x.logf("  ✗ %s: %v", it.Target.Name, err)
			bad = append(bad, it)
			continue
		}
		vctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = inj.Verify(vctx, rec.RunID, it.Target, it.Undo)
		cancel()
		switch {
		case err == nil:
		case errors.Is(err, plugins.ErrStillFaulty):
			x.logf("  ✗ %s: %v", it.Target.Name, err)
			bad = append(bad, it)
		case rec.ExitCode == 4:
			x.logf("  ✗ %s: could not confirm it is clean: %v", it.Target.Name, err)
			bad = append(bad, it)
		default:
			x.logf("  note: %s not fully recovered yet: %v", it.Target.Name, err)
		}
	}
	return bad
}
