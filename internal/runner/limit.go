package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// Results of one step.
const (
	StepRunning    = "running"
	StepHeld       = "held"
	StepBroke      = "broke"
	StepUnmeasured = "unmeasured" // measurements are missing, so it proves nothing
	StepTooLittle  = "tooLittle"  // the generator could not send enough
	StepUnfinished = "unfinished" // the run ended before the step did
)

// Step is one rate of a search for the traffic limit. The numbers are those of
// the part that counts, or of the whole step if it ended before that.
type Step struct {
	Rate      int     `json:"rate"` // extra requests per second
	Result    string  `json:"result"`
	Why       string  `json:"why,omitempty"`
	Sent      float64 `json:"sent"`      // requests per second
	Failed    float64 `json:"failed"`    // share of the requests, 0..1
	AverageMs float64 `json:"averageMs"` // response time
}

// LimitResult is what a search for the traffic limit found (design §15.9).
type LimitResult struct {
	Held    int    `json:"held"`    // highest rate that held, 0 = none
	BrokeAt int    `json:"brokeAt"` // 0 = nothing broke
	Goal    int    `json:"goal,omitempty"`
	Steps   []Step `json:"steps"`
}

// stepRise is how long the traffic takes to reach the next step.
func stepRise(stepFor time.Duration) time.Duration { return min(5*time.Second, stepFor/8) }

// stepStages is the whole climb as one stream. The last rate goes on, because a
// check may still have to decide.
func stepStages(p experiment.LoadParams, rest time.Duration) []plugins.LoadStage {
	rise := stepRise(p.StepFor.D())
	var out []plugins.LoadStage
	for i := range p.StepCount() {
		rate := p.Rate + i*p.Step
		out = append(out, plugins.LoadStage{Rate: rate, For: rise}, plugins.LoadStage{Rate: rate, For: p.StepFor.D() - rise})
	}
	return append(out, plugins.LoadStage{Rate: p.Peak, For: rest})
}

// searchLimit raises the traffic step by step until a check breaks. Nothing is
// injected, so there is nothing to roll back: stopping the traffic is enough.
func (r *run) searchLimit(ctx context.Context) {
	spec := r.exp.Spec
	p := spec.Load.Params
	r.state(StatusPreCheck, "checking steady state before sending traffic")
	if done := r.precheck(ctx, "system already unhealthy"); done {
		return
	}
	if r.o.DryRun {
		r.finish(StatusDryRun, fmt.Sprintf("dry run: would send %s, %s in all — no traffic sent", p, spec.Duration))
		return
	}

	defer r.endTraffic()
	if err := r.startSteps(ctx); err != nil {
		if ctx.Err() != nil {
			r.finish(StatusCancelled, abortedBy(ctx)+" before the first step — no traffic sent")
		} else {
			r.finish(StatusError, "extra traffic: "+err.Error()+" — no traffic sent")
		}
		return
	}
	r.state(StatusObserving, fmt.Sprintf("raising the traffic: %s", p))
	c := &climb{r: r, t: r.tr, p: p, began: r.tr.resumed}
	c.run(ctx)
	r.res.Limit = c.result()
	found := r.res.Limit.describe(p)
	if c.ended != "" {
		r.state(StatusAborting, c.ended)
	}

	r.info("%s; stopping the extra traffic", found)
	r.endTraffic()
	r.tr = nil // from here on its absence is what we want
	r.state(StatusVerifying, fmt.Sprintf("waiting up to %s for recovery, without extra traffic", spec.Recovery.Within))
	ver := r.verify(ctx)
	r.limitVerdict(c, ver, found)
}

// limitVerdict: a service that stays broken is the worst news, then anything
// that makes the number doubtful, then the goal.
func (r *run) limitVerdict(c *climb, ver verification, found string) {
	l := r.res.Limit
	switch {
	case !ver.recovered && ver.unmeasured:
		r.finish(StatusInconclusive, found+" — recovery could not be measured: "+ver.reason)
	case !ver.recovered:
		r.finish(StatusFailed, found+" — "+ver.reason)
	case c.ended != "":
		r.finish(StatusInconclusive, c.ended+" — "+found)
	case l.Goal > 0 && l.Held >= l.Goal:
		r.finish(StatusPassed, fmt.Sprintf("%s (goal: %d)", found, l.Goal))
	case l.Goal > 0 && l.BrokeAt > 0 && l.BrokeAt <= l.Goal:
		r.finish(StatusFailed, fmt.Sprintf("%s (goal: %d)", found, l.Goal))
	case l.Goal > 0:
		r.finish(StatusInconclusive, fmt.Sprintf("%s — the goal of %d was not fully measured", found, l.Goal))
	case l.BrokeAt == 0 && (c.tooLittle || l.Held == 0):
		r.finish(StatusInconclusive, found)
	default:
		r.finish(StatusMeasured, found)
	}
}

// startSteps gets the traffic ready and lets it go.
func (r *run) startSteps(ctx context.Context) error {
	if r.o.Load == nil {
		return errors.New("no traffic generator here")
	}
	spec := r.exp.Spec
	p := spec.Load.Params
	t := &traffic{r: r, p: p, steps: stepStages(p, p.StepFor.D()+loadSlack)}
	r.info("starting extra traffic: %s", p)
	r.save(StatusPreCheck) // still alive: the start may take half a minute
	var err error
	if t.base, err = r.o.Load.Start(ctx, plugins.LoadPlan{URL: r.o.LoadURL, Stages: t.steps, Paused: true}); err != nil {
		return err
	}
	r.tr = t
	t.unhook = context.AfterFunc(ctx, func() { t.stop() })
	if err := t.base.Resume(ctx); err != nil {
		return err
	}
	t.resumed = time.Now()
	return ctx.Err()
}

// climb watches the traffic grow and decides which steps held.
type climb struct {
	r     *run
	t     *traffic
	p     experiment.LoadParams
	began time.Time // of the first step

	steps     []Step
	ended     string // why it stopped before it had an answer
	tooLittle bool   // it stopped because the generator had enough
	violating []bad  // per check: since when it has been out of its limits

	// Of the current step.
	from, countFrom     plugins.LoadStats // totals when it began, and when it began to count
	fromAt, countFromAt time.Time         // countFromAt is zero while it settles
	samples             int               // complete sets of values that count
	gap                 string            // a missing measurement that would have counted
}

func (c *climb) current() *Step { return &c.steps[len(c.steps)-1] }

// open begins a step with the totals of this moment.
func (c *climb) open(now time.Time, s plugins.LoadStats) {
	c.steps = append(c.steps, Step{Rate: c.p.Rate + len(c.steps)*c.p.Step, Result: StepRunning})
	c.from, c.fromAt, c.countFromAt, c.samples, c.gap = s, now, time.Time{}, 0, ""
	st := *c.current()
	c.r.emit(Event{Type: "step", Step: &st, Message: fmt.Sprintf("step %d of %d: %d requests/s", len(c.steps), c.p.StepCount(), st.Rate)})
}

// measure puts what was sent into the current step. It returns the share of
// requests the generator could not send.
func (c *climb) measure(now time.Time, s plugins.LoadStats) (dropped float64) {
	from, at := c.from, c.fromAt
	if !c.countFromAt.IsZero() && now.After(c.countFromAt) {
		from, at = c.countFrom, c.countFromAt
	}
	st := c.current()
	sent, failed, lost := s.Sent-from.Sent, s.Failed-from.Failed, s.Dropped-from.Dropped
	if took := now.Sub(at).Seconds(); took > 0 {
		st.Sent = max(float64(sent), 0) / took
	}
	if sent > 0 {
		// The generator gives shares and averages, so a difference can be a hair off.
		st.Failed = min(max(float64(failed)/float64(sent), 0), 1)
		st.AverageMs = max((s.TotalMs-from.TotalMs)/float64(sent), 0)
	}
	if all := sent + lost; all > 0 && lost > 0 {
		return float64(lost) / float64(all)
	}
	return 0
}

// close judges a step that lasted to its end. A check that went bad in it but
// has not decided yet can still change this: see broke.
func (c *climb) close(now time.Time, s plugins.LoadStats) {
	dropped := c.measure(now, s)
	st := c.current()
	switch {
	case dropped > maxDropped:
		st.Result = StepTooLittle
		st.Why = fmt.Sprintf("the traffic generator could not send %.1f%% of the requests", 100*dropped)
		c.tooLittle = true
	case c.gap != "":
		st.Result, st.Why = StepUnmeasured, c.gap
	case c.samples == 0:
		st.Result, st.Why = StepUnmeasured, "no measurement in the part that counts"
	default:
		st.Result = StepHeld
	}
	c.announce(*st)
}

// broke marks a step as the one that gave way. It may be the one before the
// current step, if a check went bad there and decided later.
func (c *climb) broke(step int, now time.Time, s plugins.LoadStats, why string) {
	if step < len(c.steps)-1 {
		c.current().Result = StepUnfinished
	}
	c.measureIfRunning(now, s)
	if step < len(c.steps)-1 {
		c.announce(*c.current())
	}
	c.steps[step].Result, c.steps[step].Why = StepBroke, why
	c.doubt()
	c.announce(c.steps[step])
}

// doubt takes back "held" from a step whose check was still out of its limits
// when the climb ended.
func (c *climb) doubt() {
	for _, b := range c.violating {
		if !b.since.IsZero() && c.steps[b.step].Result == StepHeld {
			c.steps[b.step].Result, c.steps[b.step].Why = StepUnmeasured, "a check was still out of its limits when the search ended"
			c.announce(c.steps[b.step])
		}
	}
}

func (c *climb) measureIfRunning(now time.Time, s plugins.LoadStats) {
	if r := c.current().Result; r == StepRunning || r == StepUnfinished {
		c.measure(now, s)
	}
}

func (c *climb) announce(st Step) {
	msg := fmt.Sprintf("%d requests/s: %s", st.Rate, st.Result)
	if st.Why != "" {
		msg += " (" + st.Why + ")"
	}
	c.r.emit(Event{Type: "step", Step: &st, Message: msg})
}

// stop ends the climb without an answer for the current step.
func (c *climb) stop(why string) {
	c.ended = why
	c.doubt()
	if len(c.steps) > 0 && c.current().Result == StepRunning {
		c.measure(c.t.lastAt, c.t.last)
		c.current().Result = StepUnfinished
		c.announce(*c.current())
	}
}

// bad is since when, and in which step, a value has been out of bounds.
type bad struct {
	since time.Time
	step  int
}

func (c *climb) run(ctx context.Context) {
	spec := c.r.exp.Spec
	stepFor, settle, count := c.p.StepFor.D(), c.r.o.LoadHold, c.p.StepCount()
	c.violating = make([]bad, len(spec.SteadyState))
	breaching := make([]bad, len(spec.AbortWhen))
	gaps, over := 0, false // over: the last step has lasted long enough

	for {
		began := time.Now()
		c.r.save(StatusObserving) // heartbeat
		// Before the samples: they must have been taken under the traffic.
		s, err := c.t.total(ctx)
		switch {
		case ctx.Err() != nil:
			c.stop(abortedBy(ctx))
			return
		case errors.Is(err, plugins.ErrLoadEnded):
			c.stop("the extra traffic ended: " + err.Error())
			return
		case err != nil:
			c.r.warn("extra traffic: %v", err)
			s = c.t.last
			c.missing("it is unknown how much was sent: " + err.Error())
		}
		now := time.Now()
		if err == nil {
			c.t.report(now, s)
		}

		// Which step is it? One look may be late enough to see more than one end.
		if len(c.steps) == 0 {
			c.open(now, s)
		}
		// A look right at an end still shows the step that ends, so it is judged
		// before that step is closed.
		atEnd := false
		next := func() {
			c.close(now, s)
			if over = len(c.steps) == count || c.tooLittle; !over {
				c.open(now, s)
			}
		}
		for !over && !atEnd {
			late := now.Sub(c.began) - time.Duration(len(c.steps))*stepFor
			if late < 0 {
				break
			}
			if atEnd = late < min(spec.Observation.Interval.D(), time.Second); !atEnd {
				next()
			}
		}
		step := len(c.steps) - 1
		counts := !over && now.Sub(c.began)-time.Duration(step)*stepFor >= settle
		if counts && c.countFromAt.IsZero() {
			c.countFrom, c.countFromAt = s, now
		}

		values := map[string]float64{}
		missing := ""
		for i, chk := range spec.SteadyState {
			v, err := c.r.o.Metrics.Query(ctx, chk.Query)
			if ctx.Err() != nil {
				c.stop(abortedBy(ctx))
				return
			}
			st := c.r.stats("observe", chk.Name)
			if err != nil {
				st.Gaps++
				missing = fmt.Sprintf("%s: %v", chk.Name, err)
				c.r.warn("sample %s", missing)
				continue
			}
			ok := chk.Within(v)
			st.add(v, ok)
			values[chk.Name] = v
			c.r.sample(chk.Name, v, ok, chk.Bounds())
			// Only the part that counts can start a violation, but one that has
			// started goes on into the next step and belongs to the step it began in.
			switch {
			case ok:
				c.violating[i] = bad{}
			case c.violating[i].since.IsZero() && counts:
				c.violating[i] = bad{now, step}
			}
			if b := c.violating[i]; !b.since.IsZero() && time.Since(b.since) >= chk.For.D() {
				c.broke(b.step, now, s, outOfBounds(chk.Name, v, chk.Bounds(), chk.For.D()))
				return
			}
		}
		if missing != "" {
			if gaps++; gaps >= spec.Observation.MaxGaps {
				c.stop(fmt.Sprintf("metrics lost for %d consecutive samples — blind, stopping", gaps))
				return
			}
			if counts {
				c.missing(missing)
			}
		} else {
			gaps = 0
			if counts {
				c.samples++
			}
		}
		for i, a := range spec.AbortWhen {
			v, have := values[a.Ref]
			switch {
			case !have:
				continue // a gap neither starts nor resets a breach
			case !a.Breached(v):
				breaching[i] = bad{}
				continue
			case breaching[i].since.IsZero():
				breaching[i] = bad{now, step}
			}
			if time.Since(breaching[i].since) >= a.For.D() {
				c.broke(breaching[i].step, now, s, "abort rule: "+outOfBounds(a.Ref, v, a.Bounds(), a.For.D()))
				return
			}
		}
		if atEnd {
			next()
			step = len(c.steps) - 1
		}
		if over && !pending(c.violating) {
			return
		}

		// Look again after the interval, and exactly when a step ends or starts to count.
		look := began.Add(spec.Observation.Interval.D())
		if !over {
			for _, at := range []time.Duration{time.Duration(step)*stepFor + settle, time.Duration(step+1) * stepFor} {
				if edge := c.began.Add(at); edge.After(now) && edge.Before(look) {
					look = edge
				}
			}
		}
		if sleep(ctx, time.Until(look)) != nil {
			c.stop(abortedBy(ctx))
			return
		}
	}
}

// missing remembers a gap in the part of the step that counts.
func (c *climb) missing(why string) {
	if c.gap == "" && !c.countFromAt.IsZero() {
		c.gap = why
	}
}

func pending(b []bad) bool {
	for _, x := range b {
		if !x.since.IsZero() {
			return true
		}
	}
	return false
}

func outOfBounds(name string, v float64, bounds string, d time.Duration) string {
	s := fmt.Sprintf("%s = %.4g (%s)", name, v, bounds)
	if d > 0 {
		s += " for " + d.String()
	}
	return s
}

func (c *climb) result() *LimitResult {
	l := &LimitResult{Goal: c.p.Goal, Steps: c.steps}
	for _, s := range c.steps {
		if s.Result == StepBroke {
			l.BrokeAt = s.Rate
			break // what came after it proves nothing
		}
		if s.Result == StepHeld {
			l.Held = s.Rate
		}
	}
	return l
}

// describe is the answer in one sentence.
func (l *LimitResult) describe(p experiment.LoadParams) string {
	var s string
	switch {
	case l.BrokeAt > 0 && l.Held > 0:
		s = fmt.Sprintf("holds %d extra requests/s, breaks at %d", l.Held, l.BrokeAt)
	case l.BrokeAt > 0 && l.BrokeAt == p.Rate:
		s = fmt.Sprintf("holds less than %d extra requests/s", l.BrokeAt)
	case l.BrokeAt > 0:
		s = fmt.Sprintf("breaks at %d extra requests/s", l.BrokeAt)
	case l.Held == p.Peak:
		return fmt.Sprintf("holds at least %d extra requests/s, limit not reached", l.Held)
	case l.Held > 0:
		s = fmt.Sprintf("holds at least %d extra requests/s", l.Held)
	default:
		s = "no step was fully measured"
	}
	var why []string
	for _, st := range l.Steps {
		if st.Rate > l.Held && st.Why != "" && st.Result != StepHeld {
			switch st.Result {
			case StepBroke:
				why = append(why, st.Why)
			case StepUnmeasured:
				why = append(why, fmt.Sprintf("%d was not fully measured (%s)", st.Rate, st.Why))
			default:
				why = append(why, fmt.Sprintf("at %d %s", st.Rate, st.Why))
			}
		}
	}
	if len(why) > 0 {
		s += ": " + strings.Join(why, "; ")
	}
	return s
}
