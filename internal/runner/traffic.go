package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// Traffic is what the extra traffic did since the event before.
type Traffic struct {
	Asked     float64 `json:"asked"` // requests per second
	Sent      float64 `json:"sent"`
	Failed    float64 `json:"failed"`    // share of the requests, 0..1
	AverageMs float64 `json:"averageMs"` // response time
}

// TrafficResult is the extra traffic of the whole run.
type TrafficResult struct {
	experiment.LoadParams
	Sent      int64   `json:"sent"`
	Failed    int64   `json:"failed"`
	Dropped   int64   `json:"dropped"` // due, but never sent
	AverageMs float64 `json:"averageMs"`
}

const (
	// maxDropped is the share of requests k6 may fail to send before a result
	// counts as measured under too little traffic.
	maxDropped = 0.01
	// loadSlack is added to the time limit of the generator, for everything
	// around the measured parts: retries, injecting, rolling back.
	loadSlack = 5 * time.Minute
)

// traffic drives the extra traffic of one run. A rush has to meet the fault,
// and nobody knows beforehand when that is in place. So everything above the
// normal rate is a second stream, started when it is.
type traffic struct {
	r          *run
	p          experiment.LoadParams
	base, peak plugins.LoadStream
	steps      []plugins.LoadStage // of a search for the limit; base sends them all

	// The generator is asked from the run, and stopped from wherever the run is
	// cancelled: an abort ends the traffic before the rollback starts.
	mu      sync.Mutex
	stopped bool
	gone    []<-chan struct{} // closed when a stopped generator is gone
	unhook  func() bool

	resumed   time.Time          // when the peak stream started to send
	atFault   *plugins.LoadStats // totals when the fault was in place
	last      plugins.LoadStats
	lastAt    time.Time
	peakTotal plugins.LoadStats // of a peak stream that was ended early
	short     string            // why the traffic was less than asked for, "" = it was not
}

// startTraffic returns true if the run ended (nothing injected).
func (r *run) startTraffic(ctx context.Context) bool {
	p := r.exp.Spec.Load.Params
	fail := func(err error) bool {
		if ctx.Err() != nil {
			r.finish(StatusCancelled, abortedBy(ctx)+" before injection")
		} else {
			r.finish(StatusError, "extra traffic: "+err.Error()+" — nothing injected")
		}
		return true
	}
	if r.o.Load == nil {
		return fail(errors.New("no traffic generator here"))
	}
	spec := r.exp.Spec
	most := r.o.LoadRampUp + r.o.LoadReach + r.o.LoadHold + spec.Duration.D() + spec.Recovery.Within.D() + loadSlack
	t := &traffic{r: r, p: p}
	r.info("starting extra traffic: %s", p)
	var err error
	if t.base, err = r.o.Load.Start(ctx, plugins.LoadPlan{URL: r.o.LoadURL, Stages: []plugins.LoadStage{
		{Rate: p.Rate, For: r.o.LoadRampUp}, {Rate: p.Rate, For: most},
	}}); err != nil {
		return fail(err)
	}
	r.tr = t
	t.unhook = context.AfterFunc(ctx, func() { t.stop() })
	if stages := t.peakStages(spec.Duration.D(), most); stages != nil {
		r.save(StatusPreCheck) // still alive: each start may take half a minute
		s, err := r.o.Load.Start(ctx, plugins.LoadPlan{URL: r.o.LoadURL, Stages: stages, Paused: true})
		if err != nil {
			return fail(err)
		}
		if !t.addPeak(s) {
			return fail(ctx.Err())
		}
	}
	r.save(StatusPreCheck)
	if err := t.warmUp(ctx); err != nil {
		return fail(err)
	}
	r.info("checking steady state again, now with the extra traffic")
	return r.precheck(ctx, "not healthy with the extra traffic, even without a fault")
}

// addPeak takes the second stream over, unless the run was cancelled meanwhile.
func (t *traffic) addPeak(s plugins.LoadStream) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		t.gone = append(t.gone, s.Stop())
		return false
	}
	t.peak = s
	return true
}

// peakStages is the traffic above the normal rate, from the moment the fault is
// in place. Both end at a steady rate that lasts until the stream is stopped.
func (t *traffic) peakStages(duration, rest time.Duration) []plugins.LoadStage {
	extra := t.p.Peak - t.p.Rate
	switch t.p.Pattern {
	case experiment.PatternRamp:
		return []plugins.LoadStage{{Rate: extra, For: duration}, {Rate: extra, For: rest}}
	case experiment.PatternSpike:
		return []plugins.LoadStage{
			{Rate: 0, For: duration / 3}, {Rate: extra, For: spikeEdge}, {Rate: extra, For: t.p.PeakFor.D() - spikeEdge},
			{Rate: 0, For: spikeEdge}, {Rate: 0, For: rest},
		}
	}
	return nil
}

const spikeEdge = 500 * time.Millisecond

// asked is the rate the traffic should have now.
func (t *traffic) asked(now time.Time) float64 {
	rate := float64(t.p.Rate)
	stages := t.steps
	switch {
	case stages != nil:
		rate = 0 // the steps start from nothing
	case t.resumed.IsZero() || t.peak == nil:
		return rate
	default:
		stages = t.peakStages(t.r.exp.Spec.Duration.D(), 0)
	}
	at, from := now.Sub(t.resumed), 0.0
	for _, s := range stages {
		if at < s.For {
			return rate + from + (float64(s.Rate)-from)*float64(at)/float64(s.For)
		}
		at, from = at-s.For, float64(s.Rate)
	}
	return rate + from
}

// warmUp waits until the asked rate arrives, then as long as the ready-made
// checks look back, so that the next check judges only time with the traffic.
func (t *traffic) warmUp(ctx context.Context) error {
	type point struct {
		at   time.Time
		sent int64
	}
	var seen []point
	begin := time.Now()
	deadline := begin.Add(t.r.o.LoadRampUp + t.r.o.LoadReach)
	window := 5 * t.r.o.LoadPoll
	heartbeat := begin
	var reached time.Time
	for {
		if err := sleep(ctx, t.r.o.LoadPoll); err != nil {
			return err
		}
		now := time.Now()
		if now.Sub(heartbeat) >= 5*time.Second {
			t.r.save(StatusPreCheck) // still alive
			heartbeat = now
		}
		s, err := t.total(ctx)
		if err != nil {
			return err
		}
		if !reached.IsZero() {
			if now.Sub(reached) >= t.r.o.LoadHold {
				t.report(now, s)
				return nil
			}
			continue
		}
		seen = append(seen, point{now, s.Sent})
		for len(seen) > 2 && now.Sub(seen[1].at) >= window {
			seen = seen[1:]
		}
		took := now.Sub(seen[0].at)
		rate := float64(s.Sent-seen[0].sent) / took.Seconds()
		// One request may always fall just outside the window.
		if want := float64(t.p.Rate); took >= window && rate >= 0.9*want-1/took.Seconds() && s.Sent > 0 {
			reached = now
			t.report(now, s)
			t.r.info("extra traffic reached %d requests/s, holding for %s", t.p.Rate, t.r.o.LoadHold)
		} else if now.After(deadline) {
			return fmt.Errorf("only %.0f of %d requests/s could be sent", math.Max(rate, 0), t.p.Rate)
		}
	}
}

// faultInPlace starts the peak, and the part of the traffic that counts.
func (t *traffic) faultInPlace(ctx context.Context) error {
	if t.peak != nil {
		if err := t.peak.Resume(ctx); err != nil {
			return err
		}
		t.resumed = time.Now()
	}
	s, err := t.total(ctx)
	if err != nil {
		return err
	}
	t.atFault = &s
	return nil
}

// observed is called when the fault is about to be rolled back. After an abort
// rule the peak ends too: the service is in trouble already.
func (t *traffic) observed(ctx context.Context, trouble bool) {
	if t.atFault == nil || ctx.Err() != nil {
		return
	}
	s, err := t.total(ctx)
	switch {
	case errors.Is(err, plugins.ErrLoadEnded):
		// observe says so
	case err != nil:
		t.short = "it is unknown how much of the extra traffic was sent: " + err.Error()
	default:
		sent, dropped := s.Sent-t.atFault.Sent, s.Dropped-t.atFault.Dropped
		if all := sent + dropped; all > 0 && float64(dropped)/float64(all) > maxDropped {
			t.short = fmt.Sprintf("the traffic generator could not send %.1f%% of the extra traffic, so the services were tested with less than asked for",
				100*float64(dropped)/float64(all))
			t.r.warn("%s", t.short)
		}
	}
	if trouble && t.peak != nil {
		if s, err := t.peak.Stats(ctx); err == nil {
			t.peakTotal = s
		}
		t.mu.Lock()
		peak := t.peak
		t.peak = nil
		t.gone = append(t.gone, peak.Stop())
		t.mu.Unlock()
		t.r.info("ended the peak of the extra traffic")
	}
}

// sample reports what was sent since the last time. It returns why the traffic
// is gone, or "". A generator that doesn't answer once is not gone.
func (t *traffic) sample(ctx context.Context) string {
	s, err := t.total(ctx)
	switch {
	case ctx.Err() != nil:
		return "" // stopped on purpose
	case errors.Is(err, plugins.ErrLoadEnded):
		return err.Error()
	case err != nil:
		t.r.warn("extra traffic: %v", err)
		return ""
	}
	t.report(time.Now(), s)
	return ""
}

func (t *traffic) report(now time.Time, s plugins.LoadStats) {
	d, took := s, time.Duration(0)
	if !t.lastAt.IsZero() {
		d = plugins.LoadStats{Sent: s.Sent - t.last.Sent, Failed: s.Failed - t.last.Failed, TotalMs: s.TotalMs - t.last.TotalMs}
		if took = now.Sub(t.lastAt); took < t.r.o.LoadPoll/2 {
			return // too short to say anything
		}
	}
	t.last, t.lastAt = s, now
	if took <= 0 {
		return // the first look has nothing to compare with
	}
	e := Traffic{Asked: math.Round(t.asked(now)), Sent: math.Max(float64(d.Sent), 0) / took.Seconds()}
	if d.Sent > 0 {
		// The generator gives shares and averages, so a difference can be a hair off.
		e.Failed = math.Min(math.Max(float64(d.Failed)/float64(d.Sent), 0), 1)
		e.AverageMs = math.Max(d.TotalMs/float64(d.Sent), 0)
	}
	t.r.emit(Event{Type: "traffic", Traffic: &e, Message: fmt.Sprintf("extra traffic: %.0f of %.0f requests/s, %.1f%% failed, %.0f ms on average",
		e.Sent, e.Asked, 100*e.Failed, e.AverageMs)})
}

// total adds both streams up.
func (t *traffic) total(ctx context.Context) (plugins.LoadStats, error) {
	sum := t.peakTotal
	for _, st := range []plugins.LoadStream{t.base, t.peak} {
		if st == nil {
			continue
		}
		s, err := st.Stats(ctx)
		if err != nil {
			return sum, err
		}
		sum.Sent += s.Sent
		sum.Failed += s.Failed
		sum.Dropped += s.Dropped
		sum.TotalMs += s.TotalMs
	}
	return sum, nil
}

// stop returns what to wait for until every generator is gone.
func (t *traffic) stop() []<-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = true
	for _, s := range []plugins.LoadStream{t.base, t.peak} {
		if s != nil {
			t.gone = append(t.gone, s.Stop())
		}
	}
	return slices.Clone(t.gone) // an abort may add to it at this moment
}

// endTraffic stops what is left and puts the totals into the result.
func (r *run) endTraffic() {
	t := r.tr
	if t == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := t.total(ctx)
	if err != nil {
		s = t.last // stopped already: what was known last
	}
	t.unhook()
	for _, g := range t.stop() { // or chaosctl could end first and leave one behind
		<-g
	}
	res := &TrafficResult{LoadParams: t.p, Sent: s.Sent, Failed: s.Failed, Dropped: s.Dropped}
	if s.Sent > 0 {
		res.AverageMs = s.TotalMs / float64(s.Sent)
	}
	r.res.Traffic = res
	r.info("extra traffic ended: %d requests, %d failed", s.Sent, s.Failed)
}
