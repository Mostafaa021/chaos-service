package rollback

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// Executor undoes the items of a record (design §11):
// reverse order → idempotent Rollback with retries → sweep by run ID.
type Executor struct {
	Registry *plugins.Registry
	Store    Saver
	Retries  int           // attempts per item, default 5
	Backoff  time.Duration // first backoff, doubles each attempt, default 1s
	Log      func(format string, args ...any)
}

// Outcome summarises one rollback pass.
type Outcome struct {
	RolledBack int      `json:"rolledBack"`
	Failed     []Item   `json:"failed,omitempty"`
	Swept      []string `json:"swept,omitempty"`
	SweepError string   `json:"sweepError,omitempty"`
}

// OK reports whether nothing could still be active.
func (o Outcome) OK() bool { return len(o.Failed) == 0 && o.SweepError == "" }

// Run rolls back every pending item of rec. It ignores ctx cancellation for the
// rollback itself (a user abort must never stop a rollback) but keeps ctx values.
func (x *Executor) Run(ctx context.Context, rec *Record) Outcome {
	ctx = context.WithoutCancel(ctx)
	retries, backoff := x.Retries, x.Backoff
	if retries <= 0 {
		retries = 5
	}
	if backoff <= 0 {
		backoff = time.Second
	}
	logf := x.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}

	var out Outcome
	idx := make([]int, 0, len(rec.Items))
	for i, it := range rec.Items {
		if it.State.NeedsRollback() {
			idx = append(idx, i)
		}
	}
	// Reverse order of injection.
	sort.Slice(idx, func(a, b int) bool { return rec.Items[idx[a]].Seq > rec.Items[idx[b]].Seq })

	plugin := map[string]bool{}
	for _, i := range idx {
		it := &rec.Items[i]
		plugin[it.Plugin] = true
		inj, err := x.Registry.Get(it.Plugin)
		if err != nil {
			it.State, it.LastError = ItemFailed, err.Error()
			out.Failed = append(out.Failed, *it)
			x.save(rec)
			continue
		}
		wait := backoff
		for attempt := 1; ; attempt++ {
			it.Attempts++
			callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err = inj.Rollback(callCtx, rec.RunID, it.Target, it.Undo)
			cancel()
			if err == nil {
				it.State, it.LastError, it.UpdatedAt = ItemRolledBack, "", time.Now()
				out.RolledBack++
				logf("rolled back %s on %s", it.Plugin, it.Target.Name)
				break
			}
			it.LastError, it.UpdatedAt = err.Error(), time.Now()
			x.save(rec) // heartbeat between attempts
			if attempt >= retries {
				it.State = ItemFailed
				out.Failed = append(out.Failed, *it)
				logf("rollback of %s on %s FAILED after %d attempts: %v", it.Plugin, it.Target.Name, attempt, err)
				break
			}
			logf("rollback of %s on %s failed (attempt %d/%d): %v — retrying in %s", it.Plugin, it.Target.Name, attempt, retries, err, wait)
			time.Sleep(wait)
			wait *= 2
		}
		x.save(rec)
	}

	// Sweep: anything still tagged with this run, even if the record missed it.
	if rec.Fault != "" {
		plugin[rec.Fault] = true
	}
	names := make([]string, 0, len(plugin))
	for n := range plugin {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		inj, err := x.Registry.Get(n)
		if err != nil {
			// Nothing can sweep for an unknown fault type: that is not "clean".
			out.SweepError = fmt.Sprintf("%s sweep: %v", n, err)
			logf("cannot sweep for %s: %v", n, err)
			continue
		}
		if l, ok := inj.(plugins.Locator); ok {
			l.Locate(rec.Target)
		}
		callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		removed, err := inj.Sweep(callCtx, rec.RunID)
		cancel()
		out.Swept = append(out.Swept, removed...)
		if err != nil {
			out.SweepError = fmt.Sprintf("%s sweep: %v", n, err)
			logf("sweep for %s failed: %v", n, err)
		}
		for _, r := range removed {
			logf("sweep removed leftover %s", r)
		}
	}
	return out
}

// save persists progress between attempts. Errors are ignored on purpose: the
// rollback is already under way, and stopping it because the store is
// unreachable would be worse than an out-of-date record.
func (x *Executor) save(rec *Record) {
	if x.Store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = x.Store.SaveRun(ctx, rec)
	}
}
