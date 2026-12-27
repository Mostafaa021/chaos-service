package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// fakeLoad sends exactly what a plan asks for, unless told otherwise.
type fakeLoad struct {
	mu       sync.Mutex
	log      []string // what happened, in order; shared with the injector
	streams  []*fakeStream
	startErr error
	share    float64 // of the requests that are really sent (0 = all)
	dropping bool    // the rest is reported as dropped
	dropped  float64 // share of everything due that is reported as dropped on top
}

type fakeStream struct {
	l       *fakeLoad
	plan    plugins.LoadPlan
	began   time.Time // zero while paused
	stopped bool
	died    bool
}

func (l *fakeLoad) note(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.log = append(l.log, fmt.Sprintf(f, a...))
}

func (l *fakeLoad) Start(ctx context.Context, p plugins.LoadPlan) (plugins.LoadStream, error) {
	if l.startErr != nil {
		return nil, l.startErr
	}
	s := &fakeStream{l: l, plan: p}
	if !p.Paused {
		s.began = time.Now()
	}
	l.note("start paused=%v", p.Paused)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.streams = append(l.streams, s)
	return s, nil
}

func (s *fakeStream) Resume(context.Context) error {
	s.l.note("resume")
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	s.began = time.Now()
	return nil
}

func (s *fakeStream) Stats(ctx context.Context) (plugins.LoadStats, error) {
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	if ctx.Err() != nil {
		return plugins.LoadStats{}, ctx.Err()
	}
	if s.died || s.stopped {
		return plugins.LoadStats{}, plugins.ErrLoadEnded
	}
	due := 0.0
	if !s.began.IsZero() {
		at, from := time.Since(s.began), 0.0
		for _, st := range s.plan.Stages {
			d := min(at, st.For)
			to := from + (float64(st.Rate)-from)*float64(d)/float64(st.For)
			due += (from + to) / 2 * d.Seconds()
			at, from = at-d, float64(st.Rate)
		}
	}
	sent := due
	if s.l.share > 0 {
		sent = due * s.l.share
	}
	out := plugins.LoadStats{Sent: int64(sent), TotalMs: sent * 20}
	if s.l.dropping {
		out.Dropped = int64(due - sent)
	}
	out.Dropped += int64(due * s.l.dropped)
	return out, nil
}

func (s *fakeStream) Stop() <-chan struct{} {
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	if !s.stopped {
		s.stopped = true
		s.l.log = append(s.l.log, "stop")
	}
	gone := make(chan struct{})
	close(gone)
	return gone
}

func (l *fakeLoad) kill() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.streams {
		s.died = true
	}
}

func (l *fakeLoad) set(share float64, dropping bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.share, l.dropping = share, dropping
}

func (l *fakeLoad) assertStopped(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, s := range l.streams {
		if !s.stopped {
			t.Fatalf("traffic stream %d was left running", i)
		}
	}
}

func withTraffic(t *testing.T, p experiment.LoadParams, m plugins.MetricSource, dur time.Duration) (Options, *fakeLoad, *fakeInjector) {
	t.Helper()
	exp := newExp(dur)
	p.Target = "gateway"
	exp.Spec.Load = &experiment.Load{Type: experiment.LoadTypeK6, Params: p}
	l := &fakeLoad{}
	inj := &fakeInjector{targets: targets(2)}
	inj.onInject = func() { l.note("inject") }
	o := setup(t, inj, m, exp)
	o.Load, o.LoadURL = l, "http://gateway/work"
	o.LoadRampUp, o.LoadReach, o.LoadHold, o.LoadPoll = 5*time.Millisecond, 100*time.Millisecond, 20*time.Millisecond, 4*time.Millisecond
	return o, l, inj
}

var steady = experiment.LoadParams{Pattern: experiment.PatternSteady, Rate: 2000}

func TestTrafficSurroundsTheFault(t *testing.T) {
	m := healthy()
	o, l, inj := withTraffic(t, steady, m, 60*time.Millisecond)
	stoppedAt := ""
	o.OnEvent = func(e Event) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if stoppedAt == "" && slices.Contains(l.log, "stop") {
			stoppedAt = e.Message
		}
	}
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusPassed)
	assertNothingActive(t, inj)
	l.assertStopped(t)
	if got := strings.Join(l.log, ","); got != "start paused=false,inject,stop" {
		t.Fatal(got)
	}
	if !strings.Contains(stoppedAt, "extra traffic ended") {
		t.Fatalf("the traffic must last until the recovery was measured, it stopped before %q", stoppedAt)
	}
	if n := res.Checks["precheck"]["errors"].Samples; n != 2 {
		t.Fatalf("health must be checked before and with the traffic, got %d checks", n)
	}
	tr := res.Traffic
	if tr == nil || tr.Sent < 100 || tr.Rate != 2000 || tr.Target != "gateway" || tr.AverageMs < 19 || tr.AverageMs > 21 {
		t.Fatalf("%+v", tr)
	}
	if u := l.streams[0].plan; u.URL != "http://gateway/work" || u.Highest() != 2000 {
		t.Fatalf("%+v", u)
	}
	seen := false
	for _, e := range res.Events {
		seen = seen || e.Type == "traffic" && e.Traffic.Asked == 2000 && e.Traffic.Sent > 1000
	}
	if !seen {
		t.Fatal("no live numbers of the traffic")
	}
}

func TestPeakStartsOnlyWhenTheFaultIsInPlace(t *testing.T) {
	for _, p := range []experiment.LoadParams{
		{Pattern: experiment.PatternRamp, Rate: 1000, Peak: 4000},
		{Pattern: experiment.PatternSpike, Rate: 1000, Peak: 4000, PeakFor: experiment.Duration(time.Second)},
	} {
		t.Run(p.Pattern, func(t *testing.T) {
			o, l, _ := withTraffic(t, p, healthy(), 60*time.Millisecond)
			res := Run(context.Background(), o)
			assertStatus(t, res, StatusPassed)
			l.assertStopped(t)
			if got := strings.Join(l.log, ","); got != "start paused=false,start paused=true,inject,resume,stop,stop" {
				t.Fatal(got)
			}
			if peak := l.streams[1].plan.Highest(); peak != 3000 {
				t.Fatalf("the second stream is what comes on top: %d, want 3000", peak)
			}
		})
	}
}

func TestAskedRateFollowsThePattern(t *testing.T) {
	exp := newExp(60 * time.Second)
	began := time.Now()
	at := func(p experiment.LoadParams, s float64) int {
		tr := &traffic{r: &run{exp: exp}, p: p, peak: &fakeStream{}, resumed: began}
		return int(tr.asked(began.Add(time.Duration(s*float64(time.Second)))) + 0.5)
	}
	ramp := experiment.LoadParams{Pattern: experiment.PatternRamp, Rate: 40, Peak: 100}
	spike := experiment.LoadParams{Pattern: experiment.PatternSpike, Rate: 40, Peak: 100, PeakFor: experiment.Duration(10 * time.Second)}
	for _, tc := range []struct {
		p    experiment.LoadParams
		s    float64
		want int
	}{{ramp, 0, 40}, {ramp, 30, 70}, {ramp, 60, 100}, {ramp, 90, 100}, {spike, 10, 40}, {spike, 25, 100}, {spike, 29.9, 100}, {spike, 31, 40}, {spike, 90, 40}} {
		if got := at(tc.p, tc.s); got != tc.want {
			t.Errorf("%s after %gs = %d, want %d", tc.p.Pattern, tc.s, got, tc.want)
		}
	}
}

func TestTrafficThatCannotStartInjectsNothing(t *testing.T) {
	for name, prepare := range map[string]func(*Options, *fakeLoad){
		"k6 missing":       func(_ *Options, l *fakeLoad) { l.startErr = errors.New("k6 was not found") },
		"no generator":     func(o *Options, _ *fakeLoad) { o.Load = nil },
		"rate not reached": func(_ *Options, l *fakeLoad) { l.set(0.5, true) },
	} {
		t.Run(name, func(t *testing.T) {
			o, l, inj := withTraffic(t, steady, healthy(), 50*time.Millisecond)
			prepare(&o, l)
			res := Run(context.Background(), o)
			assertStatus(t, res, StatusError)
			l.assertStopped(t)
			if len(inj.injected) != 0 || !strings.Contains(res.Reason, "nothing injected") {
				t.Fatalf("%v: %s", inj.injected, res.Reason)
			}
		})
	}
}

func TestUnhealthyUnderTrafficIsSkippedBeforeTheFault(t *testing.T) {
	m := &fakeMetrics{fn: func(_ string, n int) (float64, error) {
		if n == 1 {
			return 0.001, nil
		}
		return 0.5, nil
	}}
	o, l, inj := withTraffic(t, steady, m, 50*time.Millisecond)
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusSkipped)
	l.assertStopped(t)
	if len(inj.injected) != 0 || !strings.Contains(res.Reason, "even without a fault") {
		t.Fatalf("%v: %s", inj.injected, res.Reason)
	}
}

// during calls fn once, at the first sample taken in a phase.
func during(status Status, fn func()) func(Event) {
	var now Status
	var once sync.Once
	return func(e Event) {
		if e.Type == "state" {
			now = e.Status
		}
		if e.Type == "sample" && now == status {
			once.Do(fn)
		}
	}
}

func TestTrafficLostDuringTheFaultIsInconclusive(t *testing.T) {
	o, l, inj := withTraffic(t, steady, healthy(), 10*time.Second)
	o.OnEvent = during(StatusObserving, l.kill)
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusInconclusive)
	assertNothingActive(t, inj)
	if !strings.Contains(res.Reason, "extra traffic ended during observation") {
		t.Fatal(res.Reason)
	}
	if res.FinishedAt.Sub(res.StartedAt) > 5*time.Second {
		t.Fatal("the fault must be rolled back at once")
	}
}

func TestTrafficLostDuringRecoveryIsInconclusive(t *testing.T) {
	o, l, inj := withTraffic(t, steady, healthy(), 40*time.Millisecond)
	o.OnEvent = func(e Event) {
		if e.Status == StatusVerifying {
			l.kill()
		}
	}
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusInconclusive)
	assertNothingActive(t, inj)
	if !strings.Contains(res.Reason, "recovery was not measured under the extra traffic") {
		t.Fatal(res.Reason)
	}
}

func TestFailureBeforeTheTrafficWasLostStillCounts(t *testing.T) {
	var l *fakeLoad
	bad := false
	m := &fakeMetrics{}
	m.fn = func(string, int) (float64, error) {
		if bad {
			bad = false
			return 0.05, nil // breaks the hypothesis, not the abort rule
		}
		return 0.001, nil
	}
	o, l, _ := withTraffic(t, steady, m, 10*time.Second)
	first := true
	o.OnEvent = func(e Event) {
		if e.Status == StatusObserving && first {
			first, bad = false, true
		}
		if e.Type == "sample" && strings.Contains(e.Message, "VIOLATION") {
			l.kill()
		}
	}
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusFailed)
}

func TestTooLittleTrafficTurnsPassedIntoInconclusive(t *testing.T) {
	o, l, _ := withTraffic(t, steady, healthy(), 100*time.Millisecond)
	o.OnEvent = func(e Event) {
		if e.Status == StatusInjecting {
			l.set(0.93, true)
		}
	}
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusInconclusive)
	if !strings.Contains(res.Reason, "less than asked for") {
		t.Fatal(res.Reason)
	}
}

func TestAbortRuleEndsThePeakButKeepsTheNormalRate(t *testing.T) {
	bad := false
	m := &fakeMetrics{}
	m.fn = func(string, int) (float64, error) {
		if bad {
			return 0.5, nil
		}
		return 0.001, nil
	}
	o, l, inj := withTraffic(t, experiment.LoadParams{Pattern: experiment.PatternRamp, Rate: 1000, Peak: 4000}, m, 10*time.Second)
	inRecovery := []bool{}
	o.OnEvent = func(e Event) {
		switch e.Status {
		case StatusObserving:
			bad = true
		case StatusRollingBack:
			bad = false
		case StatusVerifying:
			l.mu.Lock()
			for _, s := range l.streams {
				inRecovery = append(inRecovery, !s.stopped)
			}
			l.mu.Unlock()
		}
	}
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusFailed)
	assertNothingActive(t, inj)
	l.assertStopped(t)
	if !slices.Equal(inRecovery, []bool{true, false}) {
		t.Fatalf("running during recovery: %v, want the normal rate only", inRecovery)
	}
	if res.Traffic.Sent == 0 {
		t.Fatal("no totals")
	}
}

func TestAbortStopsTheTrafficBeforeTheRollback(t *testing.T) {
	for _, when := range []Status{StatusPreCheck, StatusObserving} {
		t.Run(string(when), func(t *testing.T) {
			o, l, inj := withTraffic(t, steady, healthy(), 10*time.Second)
			o.LoadHold = 50 * time.Millisecond
			ctx, cancel := context.WithCancelCause(context.Background())
			running := false
			o.OnEvent = func(e Event) {
				if e.Type == "traffic" && !running && (when == StatusPreCheck || len(inj.injected) > 0) {
					running = true
					cancel(errors.New("kill switch pressed by sara"))
				}
				if e.Status == StatusRollingBack {
					// The hook runs on its own goroutine: give it a moment, as Ctrl+C would.
					for range 200 {
						l.mu.Lock()
						done := l.streams[0].stopped
						l.mu.Unlock()
						if done {
							return
						}
						time.Sleep(time.Millisecond)
					}
					t.Error("the traffic was still on during the rollback")
				}
			}
			res := Run(ctx, o)
			want := StatusInconclusive
			if when == StatusPreCheck {
				want = StatusCancelled
			}
			assertStatus(t, res, want)
			assertNothingActive(t, inj)
			l.assertStopped(t)
			if !strings.Contains(res.Reason, "kill switch pressed by sara") {
				t.Fatal(res.Reason)
			}
		})
	}
}

func TestDryRunSendsNoTraffic(t *testing.T) {
	o, l, _ := withTraffic(t, steady, healthy(), time.Second)
	o.DryRun = true
	res := Run(context.Background(), o)
	assertStatus(t, res, StatusDryRun)
	if len(l.log) != 0 || res.Traffic != nil {
		t.Fatalf("%v", l.log)
	}
	if !slices.ContainsFunc(res.Events, func(e Event) bool { return strings.Contains(e.Message, "would send 2000 requests/s to gateway") }) {
		t.Fatal("a dry run must say what would be sent")
	}
}
