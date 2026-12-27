package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/blast"
	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
)

// Options configure one run. Admission (internal/safety) has already passed.
type Options struct {
	RunID          string
	IdempotencyKey string
	Experiment     *experiment.Experiment
	Injector       plugins.Injector
	Registry       *plugins.Registry // used by the rollback executor
	Metrics        plugins.MetricSource
	Store          rollback.Saver // where the rollback record lives (internal/storage)
	Seed           int64
	DryRun         bool
	// MaxTargets is guardrails.maxTargets: the hard cap on how many targets a
	// run may hit, whatever the blast radius mode (0 = no cap).
	MaxTargets int
	// KubeContext is recorded so cleanup talks to the same cluster.
	KubeContext string
	// Load sends the experiment's extra traffic to LoadURL. Only needed if the
	// experiment has any.
	Load    plugins.LoadGenerator
	LoadURL string

	// Tunables (zero = default). Tests shrink these.
	PrecheckRetries int           // default 3
	PrecheckBackoff time.Duration // default 2s, doubles
	InjectTimeout   time.Duration // default 30s
	RollbackRetries int           // default 5
	RollbackBackoff time.Duration // default 1s, doubles
	VerifyInterval  time.Duration // default = observation interval
	LoadRampUp      time.Duration // default 10s: from nothing to the asked rate
	LoadReach       time.Duration // default 30s: after that the rate must be reached
	LoadHold        time.Duration // default 30s: how far the ready-made checks look back
	LoadPoll        time.Duration // default 1s

	// OnEvent receives every event as it happens (CLI prints them; Phase 2 streams them over SSE).
	OnEvent func(Event)
}

// Event is one line of the run timeline.
type Event struct {
	Time    time.Time `json:"time"`
	Type    string    `json:"type"` // state | sample | traffic | step | info | warn
	Status  Status    `json:"status,omitempty"`
	Check   string    `json:"check,omitempty"`
	Value   *float64  `json:"value,omitempty"`
	Traffic *Traffic  `json:"traffic,omitempty"`
	Step    *Step     `json:"step,omitempty"`
	Message string    `json:"message"`
}

// CheckStats summarises one steady-state check over a phase.
type CheckStats struct {
	Samples    int     `json:"samples"`
	Gaps       int     `json:"gaps"`
	Violations int     `json:"violations"`
	Min        float64 `json:"min"`
	Max        float64 `json:"max"`
	Last       float64 `json:"last"`
}

func (c *CheckStats) add(v float64, ok bool) {
	if c.Samples == 0 || v < c.Min {
		c.Min = v
	}
	if c.Samples == 0 || v > c.Max {
		c.Max = v
	}
	c.Samples++
	c.Last = v
	if !ok {
		c.Violations++
	}
}

// Result is the outcome of a run; internal/report renders it.
type Result struct {
	RunID          string                            `json:"runId"`
	IdempotencyKey string                            `json:"idempotencyKey,omitempty"`
	Experiment     string                            `json:"experiment"`
	Version        string                            `json:"version"`
	Environment    string                            `json:"environment"`
	Fault          string                            `json:"fault"`
	Status         Status                            `json:"status"`
	Reason         string                            `json:"reason"`
	ExitCode       int                               `json:"exitCode"`
	StartedAt      time.Time                         `json:"startedAt"`
	FinishedAt     time.Time                         `json:"finishedAt"`
	Seed           int64                             `json:"seed"`
	Selection      *blast.Selection                  `json:"selection,omitempty"`
	Checks         map[string]map[string]*CheckStats `json:"checks"` // phase → check → stats
	Traffic        *TrafficResult                    `json:"traffic,omitempty"`
	Limit          *LimitResult                      `json:"limit,omitempty"` // of a search for the traffic limit
	RecoveredIn    *time.Duration                    `json:"recoveredInNs,omitempty"`
	Rollback       *rollback.Outcome                 `json:"rollback,omitempty"`
	ManualSteps    []string                          `json:"manualSteps,omitempty"`
	Notes          []string                          `json:"notes,omitempty"` // what else changed at the target meanwhile
	Events         []Event                           `json:"events"`
	Page           string                            `json:"page,omitempty"` // its page in the app, if a server ran it
}

type run struct {
	o   Options
	exp *experiment.Experiment
	rec *rollback.Record
	res *Result
	tr  *traffic // nil = no extra traffic
	oth others
}

// Run executes one experiment run. ctx cancellation means "user aborted"
// (Ctrl+C, SIGTERM from Jenkins): the run still rolls back before returning.
func Run(ctx context.Context, o Options) *Result {
	o.defaults()
	exp := o.Experiment
	r := &run{o: o, exp: exp}
	r.res = &Result{
		RunID: o.RunID, IdempotencyKey: o.IdempotencyKey,
		Experiment: exp.Metadata.Name, Version: exp.Version, Environment: exp.Spec.Environment,
		Fault: exp.FaultType(), Seed: o.Seed, StartedAt: time.Now(),
		Checks: map[string]map[string]*CheckStats{},
	}
	r.rec = &rollback.Record{
		RunID: o.RunID, IdempotencyKey: o.IdempotencyKey,
		Experiment: exp.Metadata.Name, Version: exp.Version, Environment: exp.Spec.Environment,
		Fault:  exp.FaultType(),
		Target: exp.Spec.Target, KubeContext: o.KubeContext,
		PID: os.Getpid(), CreatedAt: time.Now().UTC(),
	}
	if f := exp.Spec.Fault; f != nil {
		r.rec.Params = f.Params
	}
	if !o.DryRun && o.Store != nil {
		// Prove the store works before anything else: every injection depends on it.
		if err := r.trySave(StatusPreCheck); err != nil {
			r.finish(StatusError, "cannot write the rollback record ("+err.Error()+") — "+r.untouched())
			r.res.FinishedAt = time.Now()
			r.res.ExitCode = r.res.Status.ExitCode()
			return r.res
		}
	}
	if exp.SearchesLimit() {
		r.searchLimit(ctx)
	} else {
		r.execute(ctx)
	}
	r.res.FinishedAt = time.Now()
	r.res.ExitCode = r.res.Status.ExitCode()
	if !o.DryRun {
		r.rec.Final, r.rec.ExitCode, r.rec.Reason = true, r.res.ExitCode, r.res.Reason
		r.save(r.res.Status)
	}
	return r.res
}

func (o *Options) defaults() {
	if o.PrecheckRetries <= 0 {
		o.PrecheckRetries = 3
	}
	if o.PrecheckBackoff <= 0 {
		o.PrecheckBackoff = 2 * time.Second
	}
	if o.InjectTimeout <= 0 {
		o.InjectTimeout = 30 * time.Second
	}
	if o.RollbackRetries <= 0 {
		o.RollbackRetries = 5
	}
	if o.RollbackBackoff <= 0 {
		o.RollbackBackoff = time.Second
	}
	if o.VerifyInterval <= 0 {
		o.VerifyInterval = o.Experiment.Spec.Observation.Interval.D()
	}
	if o.LoadRampUp <= 0 {
		o.LoadRampUp = experiment.TrafficRise
	}
	if o.LoadReach <= 0 {
		o.LoadReach = experiment.TrafficReach
	}
	if o.LoadHold <= 0 {
		o.LoadHold = experiment.TrafficHold
	}
	if o.LoadPoll <= 0 {
		o.LoadPoll = time.Second
	}
}

func (r *run) execute(ctx context.Context) {
	spec := r.exp.Spec

	// ---- PreCheck (§9): is the system healthy before we touch it? ----
	r.state(StatusPreCheck, "checking steady state before injecting")
	if done := r.precheck(ctx, "system already unhealthy"); done {
		return
	}

	// ---- Extra traffic (§15): starts before the fault, ends after the recovery. ----
	if spec.Load != nil {
		if r.o.DryRun {
			r.info("a real run would send %s", spec.Load.Params)
		} else {
			defer r.endTraffic()
			if done := r.startTraffic(ctx); done {
				return
			}
		}
	}

	// ---- Target resolution & blast radius (§8) ----
	cands, err := r.o.Injector.Resolve(ctx, spec.Target, spec.Fault.Params)
	if err != nil {
		if ctx.Err() != nil {
			r.finish(StatusCancelled, abortedBy(ctx)+" before injection")
			return
		}
		r.finish(StatusError, "resolve targets: "+err.Error())
		return
	}
	sel := blast.Select(cands, spec.BlastRadius, r.o.Injector.Info().UsesBlastRadius, r.o.MaxTargets, r.o.Seed)
	r.res.Selection = &sel
	for _, t := range sel.Excluded {
		r.info("not targeted: %s (%s)", t.Name, t.Reason)
	}
	switch sel.Outcome {
	case blast.NoTargets:
		r.finish(StatusError, sel.Reason+" — nothing injected")
		return
	case blast.NotOptedIn:
		r.finish(StatusRejected, "TARGET_NOT_OPTED_IN: "+sel.Reason)
		return
	case blast.NoHealthy, blast.TooFew:
		r.finish(StatusSkipped, sel.Reason+" — nothing injected")
		return
	}
	names := make([]string, len(sel.Selected))
	for i, t := range sel.Selected {
		names[i] = t.Name
	}
	r.info("selected %d of %d eligible target(s): %s (seed %d)", len(sel.Selected), sel.Eligible, strings.Join(names, ", "), r.o.Seed)
	if sel.CappedBy != "" {
		r.info("blast radius capped by %s", sel.CappedBy)
	}

	if r.o.DryRun {
		r.finish(StatusDryRun, fmt.Sprintf("dry run: would inject %s into %s for %s — nothing injected", spec.Fault.Type, strings.Join(names, ", "), spec.Duration))
		return
	}
	if w, ok := r.o.Injector.(plugins.ChangeWatcher); ok {
		if r.oth.look, err = w.WatchChanges(ctx, spec.Target, sel.Selected); err != nil && ctx.Err() == nil {
			r.finish(StatusError, "look at the target before the fault: "+err.Error()+" — nothing injected")
			return
		}
	}
	if ctx.Err() != nil {
		r.finish(StatusCancelled, abortedBy(ctx)+" before injection")
		return
	}

	// ---- Injecting (§10). From here on, every path goes through rollback. ----
	r.state(StatusInjecting, fmt.Sprintf("injecting %s into %d target(s)", spec.Fault.Type, len(sel.Selected)))
	failure, as := r.inject(ctx, sel.Selected)

	var obs observation
	if failure == "" && r.tr != nil {
		if err := r.tr.faultInPlace(ctx); err != nil && ctx.Err() == nil {
			failure, as = "could not start the peak of the traffic: "+err.Error(), StatusError
		}
	}
	if failure == "" {
		// ---- Observing ----
		r.state(StatusObserving, fmt.Sprintf("observing for %s", spec.Duration))
		obs = r.observe(ctx)
		if obs.abortReason != "" {
			r.state(StatusAborting, obs.abortReason)
		}
	}
	if r.tr != nil {
		r.tr.observed(ctx, obs.abortRule != "")
	}

	// ---- RollingBack (§11): always. ----
	r.state(StatusRollingBack, "rolling back")
	x := &rollback.Executor{
		Registry: r.o.Registry, Store: r.o.Store,
		Retries: r.o.RollbackRetries, Backoff: r.o.RollbackBackoff,
		Log: func(f string, a ...any) { r.info(f, a...) },
	}
	out := x.Run(ctx, r.rec)
	r.res.Rollback = &out
	if !out.OK() {
		for _, it := range out.Failed {
			if inj, err := r.o.Registry.Get(it.Plugin); err == nil {
				r.res.ManualSteps = append(r.res.ManualSteps, inj.ManualSteps(r.o.RunID, it.Target, it.Undo))
			}
		}
		reason := fmt.Sprintf("rollback failed for %d item(s) — fault may still be active", len(out.Failed))
		if out.SweepError != "" {
			reason += "; " + out.SweepError
		}
		r.finish(StatusNeedsManualIntervention, reason)
		return
	}
	if failure != "" {
		if len(r.rec.Items) == 0 {
			r.finish(as, failure+" — nothing injected")
		} else {
			r.finish(as, failure+" — applied injections were rolled back")
		}
		return
	}

	// ---- Verifying: nothing can recover if the target was deleted. ----
	ver := verification{recovered: true}
	if r.oth.gone == "" {
		r.state(StatusVerifying, fmt.Sprintf("waiting up to %s for recovery", spec.Recovery.Within))
		ver = r.verify(ctx)
		r.watchOthers(context.WithoutCancel(ctx))
	}
	if ver.stillFaulty != "" {
		for _, it := range r.rec.Items {
			r.res.ManualSteps = append(r.res.ManualSteps, r.o.Injector.ManualSteps(r.o.RunID, it.Target, it.Undo))
		}
		r.finish(StatusNeedsManualIntervention, ver.stillFaulty)
		return
	}

	// ---- Verdict: evidence of failure beats "inconclusive", which beats "passed". ----
	meanwhile := r.oth.gone
	if r.oth.deploy != "" {
		meanwhile = r.oth.deploy
	}
	switch {
	case obs.abortRule != "" && obs.evidence(obs.abortTick):
		r.note(meanwhile)
		r.finish(StatusFailed, obs.abortRule)
	case obs.hypothesisBroken != "" && obs.evidence(obs.hypothesisTick):
		r.note(meanwhile)
		r.finish(StatusFailed, "steady-state hypothesis broken: "+obs.hypothesisBroken)
	case r.oth.gone != "":
		r.finish(StatusError, "the target was deleted during the run: "+r.oth.gone)
	case r.oth.deploy != "" && (!obs.userAborted || !ver.recovered):
		r.finish(StatusInconclusive, "a deploy happened during the run ("+r.oth.deploy+") — what was measured after that is not evidence")
	case !ver.recovered && ver.unmeasured:
		r.finish(StatusInconclusive, "recovery could not be measured: "+ver.reason)
	case !ver.recovered:
		r.finish(StatusFailed, ver.reason)
	case obs.abortRule != "" || obs.hypothesisBroken != "":
		broke := obs.abortRule
		if broke == "" {
			broke = "steady-state hypothesis broken: " + obs.hypothesisBroken
		}
		r.finish(StatusInconclusive, broke+" — but only after the fault was last confirmed in place ("+obs.unconfirmed+
			"); whatever removed or hid the fault may have caused it, so it is not evidence")
	case obs.userAborted:
		r.finish(StatusInconclusive, obs.abortReason+" — fault rolled back")
	case obs.blind:
		r.finish(StatusInconclusive, obs.abortReason+" — fault rolled back")
	case obs.faultLost != "":
		r.finish(StatusInconclusive, "the fault disappeared during observation ("+obs.faultLost+") — what was observed after that is not evidence")
	case obs.trafficLost != "":
		r.finish(StatusInconclusive, "the extra traffic ended during observation ("+obs.trafficLost+") — fault rolled back")
	case ver.trafficLost != "":
		r.finish(StatusInconclusive, "the recovery was not measured under the extra traffic: "+ver.trafficLost)
	case r.tr != nil && r.tr.short != "":
		r.finish(StatusInconclusive, r.tr.short)
	case obs.gaps > 0:
		r.finish(StatusInconclusive, fmt.Sprintf("%d metric gap(s) during observation — result not trustworthy", obs.gaps))
	default:
		r.finish(StatusPassed, fmt.Sprintf("steady state held during %s and recovered in %s", spec.Duration, ver.took.Round(time.Second)))
	}
}

// precheck returns true if the run ended (nothing injected).
// unhealthy says what a check out of bounds means at this point.
func (r *run) precheck(ctx context.Context, unhealthy string) bool {
	for _, c := range r.exp.Spec.SteadyState {
		var v float64
		var err error
		wait := r.o.PrecheckBackoff
		for attempt := 1; ; attempt++ {
			v, err = r.o.Metrics.Query(ctx, c.Query)
			if err == nil || !errors.Is(err, plugins.ErrMetricsUnavailable) || attempt >= r.o.PrecheckRetries || ctx.Err() != nil {
				break
			}
			r.warn("pre-check %s: %v — retrying in %s", c.Name, err, wait)
			if sleep(ctx, wait) != nil {
				break
			}
			wait *= 2
		}
		if ctx.Err() != nil {
			r.finish(StatusCancelled, abortedBy(ctx)+" during pre-check — "+r.untouched())
			return true
		}
		if err != nil {
			msg := fmt.Sprintf("pre-check %s: %v — %s", c.Name, err, r.untouched())
			if errors.Is(err, plugins.ErrNoData) {
				msg += " (empty is never treated as zero: check the query, or that the service has traffic)"
			}
			r.finish(StatusError, msg)
			return true
		}
		ok := c.Within(v)
		r.stats("precheck", c.Name).add(v, ok)
		r.sample(c.Name, v, ok, c.Bounds())
		if !ok {
			r.finish(StatusSkipped, fmt.Sprintf("%s: %s = %g (%s) — %s", unhealthy, c.Name, v, c.Bounds(), r.untouched()))
			return true
		}
	}
	return false
}

// untouched says that a run ended before it did anything.
func (r *run) untouched() string {
	if r.exp.SearchesLimit() {
		return "no traffic sent"
	}
	return "nothing injected"
}

// inject applies the fault target by target. If it could not be applied to all of
// them, it says why, and how the run ends.
func (r *run) inject(ctx context.Context, targets []plugins.Target) (failure string, as Status) {
	name := r.o.Injector.Info().Name
	params := r.exp.Spec.Fault.Params
	expirer, _ := r.o.Injector.(plugins.Expirer)
	for n, t := range targets {
		if ctx.Err() != nil {
			return abortedBy(ctx) + " during injection", StatusInconclusive
		}
		i := r.rec.AddIntent(name, t)
		// The intent must be stored BEFORE we touch anything: if it can't be,
		// don't inject. Otherwise a crash now would leave a fault nobody knows about.
		if err := r.trySave(StatusInjecting); err != nil {
			r.rec.Items = r.rec.Items[:i]
			r.warn("not injecting into %s: could not store the rollback record: %v", t.Name, err)
			return fmt.Sprintf("could not store the rollback record before injecting into %s (%v)", t.Name, err), StatusError
		}
		if expirer != nil {
			// Late enough that this run always undoes the fault first.
			left := time.Duration(len(targets)-n) * r.o.InjectTimeout
			expirer.ExpireAt(time.Now().Add(left + r.exp.Spec.Duration.D() + expiryMargin))
		}
		callCtx, cancel := context.WithTimeout(ctx, r.o.InjectTimeout)
		undo, err := r.o.Injector.Inject(callCtx, r.o.RunID, t, params)
		cancel()
		if errors.Is(err, plugins.ErrRefused) {
			r.rec.Items = r.rec.Items[:i] // nothing was changed there
			r.res.Selection.Selected = targets[:n]
			r.save(StatusInjecting)
			if n == 0 {
				return err.Error(), StatusSkipped
			}
			return fmt.Sprintf("only %d of %d targets could be hit, then %v", n, len(targets), err), StatusInconclusive
		}
		if err != nil {
			// Timeout = "maybe applied": the item stays in intent, rollback is attempted anyway.
			r.rec.Items[i].LastError = err.Error()
			r.save(StatusInjecting)
			if ctx.Err() != nil {
				return abortedBy(ctx) + " during injection", StatusInconclusive
			}
			r.warn("inject into %s failed: %v", t.Name, err)
			return fmt.Sprintf("partial injection: %s failed on %s", name, t.Name), StatusError
		}
		r.rec.Items[i].Undo, r.rec.Items[i].State, r.rec.Items[i].UpdatedAt = undo, rollback.ItemApplied, time.Now()
		r.save(StatusInjecting)
		r.info("injected %s into %s", name, t.Name)
	}
	return "", ""
}

// abortedBy says who or what cancelled the run. The agent cancels with a cause
// ("aborted by sara: wrong target", "kill switch ..."); Ctrl+C has none.
func abortedBy(ctx context.Context) string {
	if c := context.Cause(ctx); c != nil && !errors.Is(c, context.Canceled) && !errors.Is(c, context.DeadlineExceeded) {
		return c.Error()
	}
	return "aborted by user"
}

// expiryMargin is how long after the planned end of a fault the watchdog may
// remove it. It also covers clocks that differ.
const expiryMargin = time.Minute

type observation struct {
	abortReason      string // why observation stopped early (empty = ran full duration)
	abortRule        string // an abort rule fired → Failed
	hypothesisBroken string // a steady-state check was violated → Failed
	userAborted      bool
	blind            bool   // metrics lost → Inconclusive
	faultLost        string // the fault vanished on its own mid-run → Inconclusive
	trafficLost      string // the extra traffic ended on its own mid-run → Inconclusive
	gaps             int
	// Ticks are numbered from 1. confirmedTick is the last tick at which every
	// fault was confirmed in place (checked before that tick's samples);
	// abortTick and hypothesisTick are the ticks at which the breach or
	// violation that ended up firing began. A break that began after the last
	// confirmation is not evidence: whatever removed or hid the fault (a
	// Toxiproxy restart drops every connection) may have caused it.
	confirmedTick, abortTick, hypothesisTick int
	unconfirmed                              string // why the fault could not be confirmed, last time
}

// evidence reports whether a break that began at tick began while the fault
// was still confirmed in place.
func (o observation) evidence(tick int) bool { return o.confirmedTick >= tick }

func (r *run) observe(ctx context.Context) observation {
	spec := r.exp.Spec
	var o observation
	deadline := time.Now().Add(spec.Duration.D())
	breachSince := make([]time.Time, len(spec.AbortWhen))
	breachTick := make([]int, len(spec.AbortWhen))
	violatingSince := make([]time.Time, len(spec.SteadyState))
	violatingTick := make([]int, len(spec.SteadyState))
	consecutiveGaps := 0
	ticker := time.NewTicker(spec.Observation.Interval.D())
	defer ticker.Stop()

	for tick := 1; ; tick++ {
		r.save(StatusObserving) // heartbeat: a fresh record means "still running"
		// Before the check of the fault: a deploy also replaces the pod with the fault.
		r.watchOthers(ctx)
		if r.oth.gone != "" {
			o.abortReason = "the target was deleted: " + r.oth.gone
			return o
		}
		if r.oth.deploy != "" {
			o.abortReason = "a deploy happened during the run: " + r.oth.deploy
			return o
		}
		// Is the fault still in place? Checked before the samples, so a break
		// in this tick's samples is evidence only if this check confirmed it.
		lost, confirmed, why := r.checkActive(ctx)
		if lost != "" {
			o.faultLost, o.unconfirmed = lost, lost
			o.abortReason = "fault no longer active: " + lost
			return o
		}
		if confirmed {
			o.confirmedTick = tick
		} else if why != "" {
			o.unconfirmed = why
		}
		// Also before the samples: they must have been taken under the traffic.
		if r.tr != nil {
			if lost := r.tr.sample(ctx); lost != "" {
				o.trafficLost, o.abortReason = lost, "extra traffic lost: "+lost
				return o
			}
		}
		gapThisTick := false
		values := map[string]float64{}
		for ci, c := range spec.SteadyState {
			v, err := r.o.Metrics.Query(ctx, c.Query)
			if ctx.Err() != nil {
				break
			}
			st := r.stats("observe", c.Name)
			if err != nil {
				st.Gaps++
				gapThisTick = true
				r.warn("sample %s: %v", c.Name, err)
				continue
			}
			ok := c.Within(v)
			st.add(v, ok)
			values[c.Name] = v
			r.sample(c.Name, v, ok, c.Bounds())
			// A check breaks the hypothesis once it has been out of bounds
			// continuously for its "for" (0 = the first bad sample). Like abort
			// rules, a gap neither starts nor resets the timer.
			switch {
			case ok:
				violatingSince[ci] = time.Time{}
			case violatingSince[ci].IsZero():
				violatingSince[ci], violatingTick[ci] = time.Now(), tick
			}
			if !ok && o.hypothesisBroken == "" && time.Since(violatingSince[ci]) >= c.For.D() {
				o.hypothesisBroken = fmt.Sprintf("%s = %g (%s)", c.Name, v, c.Bounds())
				o.hypothesisTick = violatingTick[ci]
				if c.For > 0 {
					o.hypothesisBroken += fmt.Sprintf(" for %s", c.For)
				}
			}
		}
		if ctx.Err() != nil {
			o.userAborted, o.abortReason = true, abortedBy(ctx)
			return o
		}
		if gapThisTick {
			o.gaps++
			consecutiveGaps++
			if consecutiveGaps >= spec.Observation.MaxGaps {
				o.blind, o.abortReason = true, fmt.Sprintf("metrics lost for %d consecutive samples — blind, aborting", consecutiveGaps)
				return o
			}
		} else {
			consecutiveGaps = 0
		}
		now := time.Now()
		for i, a := range spec.AbortWhen {
			v, have := values[a.Ref]
			if !have {
				continue // a gap neither starts nor resets a breach
			}
			if !a.Breached(v) {
				breachSince[i] = time.Time{}
				continue
			}
			if breachSince[i].IsZero() {
				breachSince[i], breachTick[i] = now, tick
			}
			if now.Sub(breachSince[i]) >= a.For.D() {
				o.abortRule = fmt.Sprintf("abort rule: %s = %g (%s) for %s", a.Ref, v, a.Bounds(), a.For)
				o.abortTick = breachTick[i]
				o.abortReason = o.abortRule
				return o
			}
		}
		if !now.Before(deadline) {
			return o
		}
		select {
		case <-ctx.Done():
			o.userAborted, o.abortReason = true, abortedBy(ctx)
			return o
		case <-ticker.C:
		}
	}
}

// checkActive asks injectors that can tell (plugins.ActiveChecker) whether
// every applied fault is still in place. It returns why one is gone (or ""),
// whether every fault was confirmed in place, and if not, why. If the
// platform can't be asked, it warns and carries on: nothing is confirmed,
// nothing is lost yet. Injectors that can't tell count as confirmed (their
// fault is instant).
func (r *run) checkActive(ctx context.Context) (lost string, confirmed bool, why string) {
	ac, ok := r.o.Injector.(plugins.ActiveChecker)
	if !ok {
		return "", true, ""
	}
	confirmed = true
	for _, it := range r.rec.Items {
		if it.State != rollback.ItemApplied {
			continue
		}
		err := ac.CheckActive(ctx, r.o.RunID, it.Target, it.Undo)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			confirmed = false
		case errors.Is(err, plugins.ErrFaultLost):
			why := strings.TrimPrefix(err.Error(), plugins.ErrFaultLost.Error()+": ")
			r.warn("%s on %s: fault no longer active: %s", it.Plugin, it.Target.Name, why)
			return fmt.Sprintf("%s on %s: %s", it.Plugin, it.Target.Name, why), false, ""
		default:
			confirmed = false
			why = fmt.Sprintf("could not check %s on %s: %v", it.Plugin, it.Target.Name, err)
			r.warn("%s", why)
		}
	}
	return "", confirmed, why
}

// others is what changed at the target during the run, but not because of the
// fault (design §16).
type others struct {
	look         func(context.Context) (plugins.Changes, error) // nil = the injector can't tell
	deploy, gone string
	blind        bool // it could not be asked last time
}

// lookTimeout is short: every tick waits for this.
const lookTimeout = 5 * time.Second

func (r *run) watchOthers(ctx context.Context) {
	if r.oth.look == nil || r.oth.deploy != "" || r.oth.gone != "" {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	c, err := r.oth.look(callCtx)
	for _, n := range c.Notes { // it tells each one once, so also when it fails halfway
		r.note(n)
	}
	if err != nil {
		if ctx.Err() == nil && !r.oth.blind {
			r.oth.blind = true
			r.warn("could not check for a deploy or other changes at the target: %v", err)
		}
		return
	}
	r.oth.blind = false
	r.oth.deploy, r.oth.gone = c.Deploy, c.Gone
}

// note puts a change at the target into the report ("" = nothing).
func (r *run) note(what string) {
	if what != "" {
		r.res.Notes = append(r.res.Notes, what)
		r.warn("changed during the run: %s", what)
	}
}

type verification struct {
	recovered   bool
	unmeasured  bool // recovery could not be measured (metrics missing)
	took        time.Duration
	reason      string
	stillFaulty string
	trafficLost string // recovered, but not under the extra traffic
}

// verify polls until targets are restored and every steady-state check is
// back within bounds, or recovery.within expires. Runs even after a user abort
// (bounded by recovery.within) so the report says whether the system is healthy.
func (r *run) verify(ctx context.Context) (v verification) {
	runCtx := ctx
	ctx = context.WithoutCancel(ctx)
	trafficLost := ""
	watchTraffic := func() {
		if r.tr == nil || trafficLost != "" {
			return
		}
		if trafficLost = r.tr.sample(runCtx); trafficLost == "" && runCtx.Err() != nil {
			trafficLost = abortedBy(runCtx)
		}
	}
	defer func() {
		watchTraffic() // it must have lasted to the end
		v.trafficLost = trafficLost
	}()
	spec := r.exp.Spec
	start := time.Now()
	deadline := start.Add(spec.Recovery.Within.D())
	var lastProblem string
	for {
		r.save(StatusVerifying) // heartbeat
		watchTraffic()
		problem, unmeasured := "", false
		for _, it := range r.rec.Items {
			if err := r.o.Injector.Verify(ctx, r.o.RunID, it.Target, it.Undo); err != nil {
				if errors.Is(err, plugins.ErrStillFaulty) {
					return verification{stillFaulty: fmt.Sprintf("%s on %s: %v", it.Plugin, it.Target.Name, err)}
				}
				problem = fmt.Sprintf("%s not restored yet: %v", it.Target.Name, err)
				// Can't reach the platform: the state is unknown, not "not recovered".
				unmeasured = errors.Is(err, plugins.ErrPlatformUnavailable)
				break
			}
		}
		if problem == "" {
			for _, c := range spec.SteadyState {
				v, err := r.o.Metrics.Query(ctx, c.Query)
				st := r.stats("recovery", c.Name)
				if err != nil {
					st.Gaps++
					problem, unmeasured = fmt.Sprintf("%s: %v", c.Name, err), true
					break
				}
				ok := c.Within(v)
				st.add(v, ok)
				r.sample(c.Name, v, ok, c.Bounds())
				if !ok {
					problem = fmt.Sprintf("%s = %g (%s)", c.Name, v, c.Bounds())
					break
				}
			}
		}
		if problem == "" {
			took := time.Since(start)
			r.res.RecoveredIn = &took
			r.info("recovered in %s", took.Round(time.Millisecond))
			return verification{recovered: true, took: took}
		}
		if problem != lastProblem {
			r.info("waiting for recovery: %s", problem)
			lastProblem = problem
		}
		if time.Now().After(deadline) {
			return verification{unmeasured: unmeasured, reason: fmt.Sprintf("did not recover within %s: %s", spec.Recovery.Within, problem)}
		}
		time.Sleep(r.o.VerifyInterval)
	}
}

// ---- helpers ----

func (r *run) stats(phase, check string) *CheckStats {
	m := r.res.Checks[phase]
	if m == nil {
		m = map[string]*CheckStats{}
		r.res.Checks[phase] = m
	}
	s := m[check]
	if s == nil {
		s = &CheckStats{}
		m[check] = s
	}
	return s
}

func (r *run) state(s Status, msg string) {
	r.emit(Event{Type: "state", Status: s, Message: msg})
	if !r.o.DryRun {
		r.save(s)
	}
}

func (r *run) finish(s Status, reason string) {
	r.res.Status, r.res.Reason = s, reason
	r.emit(Event{Type: "state", Status: s, Message: reason})
}

func (r *run) info(f string, a ...any) { r.emit(Event{Type: "info", Message: fmt.Sprintf(f, a...)}) }
func (r *run) warn(f string, a ...any) { r.emit(Event{Type: "warn", Message: fmt.Sprintf(f, a...)}) }

func (r *run) sample(check string, v float64, ok bool, bounds string) {
	mark := "ok"
	if !ok {
		mark = "VIOLATION"
	}
	val := v
	if math.IsNaN(val) || math.IsInf(val, 0) {
		val = 0
	}
	r.emit(Event{Type: "sample", Check: check, Value: &val, Message: fmt.Sprintf("%s = %.4g (%s) %s", check, v, bounds, mark)})
}

func (r *run) emit(e Event) {
	e.Time = time.Now()
	r.res.Events = append(r.res.Events, e)
	if r.o.OnEvent != nil {
		r.o.OnEvent(e)
	}
}

// save stores the record and only warns on failure: used for heartbeats and
// progress, where stopping would be worse than a stale record.
func (r *run) save(s Status) {
	if err := r.trySave(s); err != nil {
		r.warn("could not save rollback record: %v", err)
	}
}

// trySave stores the record and returns the error. Used where a failure must
// stop the run (before the first injection of each target).
func (r *run) trySave(s Status) error {
	if r.o.Store == nil {
		return nil
	}
	r.rec.Status = string(s)
	// Never the run's context: a user abort must not stop the record being written.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return r.o.Store.SaveRun(ctx, r.rec)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
