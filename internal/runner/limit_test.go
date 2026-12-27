package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

const (
	testStep   = 240 * time.Millisecond
	testSettle = 120 * time.Millisecond
)

// onTestClock runs a test on a clock that only moves when everything waits, so
// a slow computer can't make it miss a moment.
func onTestClock(test func(*testing.T)) func(*testing.T) {
	return func(t *testing.T) { synctest.Test(t, test) }
}

// search is a climb of 1000, 2000 … 4000 requests/s. value says what the check
// shows, given how long ago the first step began (negative: not yet).
func search(t *testing.T, goal int, value func(at time.Duration) (float64, error)) (Options, *fakeLoad) {
	t.Helper()
	exp := newExp(4 * testStep)
	exp.Spec.Fault, exp.Spec.BlastRadius, exp.Spec.Target = nil, nil, experiment.Target{}
	exp.Spec.AbortWhen = nil
	exp.Spec.Observation.Interval = experiment.Duration(20 * time.Millisecond)
	exp.Spec.Load = &experiment.Load{Type: experiment.LoadTypeK6, Params: experiment.LoadParams{
		Target: "gateway", Pattern: experiment.PatternSteps, Rate: 1000, Step: 1000, Peak: 4000, StepFor: experiment.Duration(testStep), Goal: goal}}
	l := &fakeLoad{}
	o := setup(t, &fakeInjector{}, &fakeMetrics{fn: func(string, int) (float64, error) {
		l.mu.Lock()
		at := time.Duration(-1)
		if len(l.streams) > 0 && !l.streams[0].stopped && !l.streams[0].began.IsZero() {
			at = time.Since(l.streams[0].began)
		}
		l.mu.Unlock()
		return value(at)
	}}, exp)
	o.Injector = nil // there is none without a fault
	o.Load, o.LoadURL = l, "http://gateway/work"
	o.LoadHold, o.LoadPoll = testSettle, 4*time.Millisecond
	return o, l
}

// goesBad is a check that leaves its limits this long after the first step
// began, for good as long as there is traffic.
func goesBad(after time.Duration) func(time.Duration) (float64, error) {
	return func(at time.Duration) (float64, error) {
		if at >= after {
			return 0.5, nil
		}
		return 0.001, nil
	}
}

const never = time.Hour

func results(r *Result) string {
	var out []string
	for _, s := range r.Limit.Steps {
		out = append(out, fmt.Sprintf("%d %s", s.Rate, s.Result))
	}
	return strings.Join(out, ", ")
}

func TestTheClimbStopsAtTheStepThatBreaks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o, l := search(t, 0, goesBad(2*testStep+30*time.Millisecond))
		res := Run(context.Background(), o)
		assertStatus(t, res, StatusMeasured)
		l.assertStopped(t)
		if got := results(res); got != "1000 held, 2000 held, 3000 broke" || res.Limit.Held != 2000 || res.Limit.BrokeAt != 3000 {
			t.Fatalf("%s: %+v", got, res.Limit)
		}
		if res.ExitCode != 0 || !strings.Contains(res.Reason, "holds 2000 extra requests/s, breaks at 3000: errors = 0.5") {
			t.Fatalf("exit %d: %s", res.ExitCode, res.Reason)
		}
		if s := res.Limit.Steps[1]; s.Sent < 1700 || s.Sent > 2300 || s.AverageMs < 19 || s.AverageMs > 21 {
			t.Fatalf("the numbers must be those of the step: %+v", s)
		}
		if res.Traffic == nil || res.Traffic.Sent == 0 || res.RecoveredIn == nil {
			t.Fatalf("totals and recovery are missing: %+v", res)
		}
		if got := strings.Join(l.log, ","); got != "start paused=true,resume,stop" {
			t.Fatal(got)
		}
		if p := l.streams[0].plan; p.Highest() != 4000 {
			t.Fatalf("%+v", p)
		}
	})
}

func TestResultOfASearch(t *testing.T) {
	for name, tc := range map[string]struct {
		goal   int
		after  time.Duration
		status Status
		reason string
	}{
		"nothing breaks":            {0, never, StatusMeasured, "holds at least 4000 extra requests/s, limit not reached"},
		"nothing breaks, goal":      {3000, never, StatusPassed, "limit not reached (goal: 3000)"},
		"the first step breaks":     {0, 0, StatusMeasured, "holds less than 1000 extra requests/s"},
		"goal below the break":      {1000, testStep + 10*time.Millisecond, StatusPassed, "holds 1000 extra requests/s, breaks at 2000"},
		"the goal's step breaks":    {2000, testStep + 10*time.Millisecond, StatusFailed, "(goal: 2000)"},
		"breaks far below the goal": {4000, 10 * time.Millisecond, StatusFailed, "(goal: 4000)"},
	} {
		t.Run(name, onTestClock(func(t *testing.T) {
			o, l := search(t, tc.goal, goesBad(tc.after))
			res := Run(context.Background(), o)
			assertStatus(t, res, tc.status)
			l.assertStopped(t)
			if !strings.Contains(res.Reason, tc.reason) {
				t.Fatal(res.Reason)
			}
		}))
	}
}

func TestTheStartOfAStepDoesNotCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Bad only while the third step settles: the checks still see the change.
		o, _ := search(t, 0, func(at time.Duration) (float64, error) {
			if at > 2*testStep+30*time.Millisecond && at < 2*testStep+testSettle*3/4 {
				return 0.5, nil
			}
			return 0.001, nil
		})
		res := Run(context.Background(), o)
		assertStatus(t, res, StatusMeasured)
		if res.Limit.Held != 4000 {
			t.Fatalf("%s: %s", results(res), res.Reason)
		}
	})
}

func TestACheckThatGoesBadAtTheEndOfAStepBelongsToIt(t *testing.T) {
	for name, step := range map[string]int{"between two steps": 2, "in the last step": 4} {
		t.Run(name, onTestClock(func(t *testing.T) {
			o, l := search(t, 0, goesBad(time.Duration(step)*testStep-50*time.Millisecond))
			o.Experiment.Spec.SteadyState[0].For = experiment.Duration(90 * time.Millisecond)
			res := Run(context.Background(), o)
			assertStatus(t, res, StatusMeasured)
			l.assertStopped(t)
			if res.Limit.BrokeAt != step*1000 || res.Limit.Held != (step-1)*1000 {
				t.Fatalf("%s: %s", results(res), res.Reason)
			}
		}))
	}
}

func TestAnAbortRuleStopsTheClimbEvenWhileAStepSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o, l := search(t, 0, goesBad(testStep+30*time.Millisecond))
		o.Experiment.Spec.AbortWhen = []experiment.AbortRule{{Ref: "errors", Max: pf(0.1), For: experiment.Duration(20 * time.Millisecond)}}
		var stopped time.Duration
		o.OnEvent = func(e Event) {
			if e.Step != nil && e.Step.Result == StepBroke {
				stopped = time.Since(l.streams[0].began)
			}
		}
		res := Run(context.Background(), o)
		assertStatus(t, res, StatusMeasured)
		if res.Limit.BrokeAt != 2000 || !strings.Contains(res.Reason, "abort rule") || stopped > testStep+testSettle {
			t.Fatalf("after %s, %s: %s", stopped, results(res), res.Reason)
		}
	})
}

func TestAMissingMeasurementIsNeverCountedAsHeld(t *testing.T) {
	gapIn := func(step int) func(time.Duration) (float64, error) {
		until := time.Duration(step) * testStep
		return func(at time.Duration) (float64, error) {
			if at > until-60*time.Millisecond && at < until-30*time.Millisecond {
				return 0, plugins.ErrMetricsUnavailable
			}
			return 0.001, nil
		}
	}
	for name, tc := range map[string]struct {
		step, goal, held int
		status           Status
		reason           string
	}{
		"a higher step held":  {2, 0, 4000, StatusMeasured, "at least 4000"},
		"in the last step":    {4, 0, 3000, StatusMeasured, "4000 was not fully measured"},
		"in the goal's step":  {4, 4000, 3000, StatusInconclusive, "goal of 4000 was not fully measured"},
		"goal in a held step": {4, 3000, 3000, StatusPassed, "(goal: 3000)"},
	} {
		t.Run(name, onTestClock(func(t *testing.T) {
			o, _ := search(t, tc.goal, gapIn(tc.step))
			o.Experiment.Spec.Observation.MaxGaps = 100
			res := Run(context.Background(), o)
			assertStatus(t, res, tc.status)
			if res.Limit.Held != tc.held || !strings.Contains(res.Reason, tc.reason) {
				t.Fatalf("%s: %s", results(res), res.Reason)
			}
		}))
	}
}

func TestAWeakGeneratorIsNotTheLimitOfTheService(t *testing.T) {
	for goal, want := range map[int]Status{0: StatusInconclusive, 1000: StatusPassed, 3000: StatusInconclusive} {
		t.Run(fmt.Sprint(goal), onTestClock(func(t *testing.T) {
			var l *fakeLoad
			o, l := search(t, goal, func(at time.Duration) (float64, error) { return 0.001, nil })
			o.OnEvent = func(e Event) {
				if e.Step != nil && e.Step.Rate == 2000 && e.Step.Result == StepRunning {
					l.mu.Lock()
					l.dropped = 0.3
					l.mu.Unlock()
				}
			}
			res := Run(context.Background(), o)
			assertStatus(t, res, want)
			l.assertStopped(t)
			if got := results(res); got != "1000 held, 2000 tooLittle" || !strings.Contains(res.Reason, "could not send") {
				t.Fatalf("%s: %s", got, res.Reason)
			}
		}))
	}
}

func TestASearchThatEndsEarlyHasNoVerdictButTellsWhatHeld(t *testing.T) {
	for name, tc := range map[string]struct {
		do     func(l *fakeLoad, abort context.CancelFunc, blind *bool)
		reason string
	}{
		"aborted":      {func(_ *fakeLoad, abort context.CancelFunc, _ *bool) { abort() }, "aborted by user"},
		"k6 killed":    {func(l *fakeLoad, _ context.CancelFunc, _ *bool) { l.kill() }, "the extra traffic ended"},
		"metrics lost": {func(_ *fakeLoad, _ context.CancelFunc, blind *bool) { *blind = true }, "metrics lost for 3 consecutive samples"},
	} {
		t.Run(name, onTestClock(func(t *testing.T) {
			blind := false
			ctx, abort := context.WithCancel(context.Background())
			defer abort()
			o, l := search(t, 0, func(at time.Duration) (float64, error) {
				if blind && at >= 0 {
					return 0, plugins.ErrMetricsUnavailable
				}
				return 0.001, nil
			})
			o.OnEvent = func(e Event) {
				if e.Step != nil && e.Step.Rate == 2000 && e.Step.Result == StepRunning {
					tc.do(l, abort, &blind)
				}
			}
			res := Run(ctx, o)
			assertStatus(t, res, StatusInconclusive)
			l.assertStopped(t)
			if got := results(res); got != "1000 held, 2000 unfinished" || !strings.Contains(res.Reason, tc.reason) || !strings.Contains(res.Reason, "holds at least 1000") {
				t.Fatalf("%s: %s", got, res.Reason)
			}
		}))
	}
}

func TestAStepIsNotHeldIfItsCheckWasStillBadWhenTheRunEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, abort := context.WithCancel(context.Background())
		defer abort()
		o, l := search(t, 0, goesBad(2*testStep-50*time.Millisecond))
		o.Experiment.Spec.SteadyState[0].For = experiment.Duration(110 * time.Millisecond)
		o.OnEvent = func(e Event) {
			if e.Step != nil && e.Step.Rate == 3000 && e.Step.Result == StepRunning {
				abort()
			}
		}
		res := Run(ctx, o)
		assertStatus(t, res, StatusInconclusive)
		l.assertStopped(t)
		if got := results(res); got != "1000 held, 2000 unmeasured, 3000 unfinished" || !strings.Contains(res.Reason, "holds at least 1000") {
			t.Fatalf("%s: %s", got, res.Reason)
		}
	})
}

func TestAStepIsNotHeldIfItsCheckWasStillBadWhenSomethingElseEndedTheSearch(t *testing.T) {
	t.Run("an abort rule fires in the next step", onTestClock(func(t *testing.T) {
		o, _ := search(t, 2000, func(at time.Duration) (float64, error) {
			switch {
			case at < 2*testStep-50*time.Millisecond:
				return 0.001, nil
			case at < 2*testStep+30*time.Millisecond:
				return 0.05, nil
			}
			return 0.5, nil
		})
		o.Experiment.Spec.SteadyState[0].For = experiment.Duration(200 * time.Millisecond)
		o.Experiment.Spec.AbortWhen = []experiment.AbortRule{{Ref: "errors", Max: pf(0.1)}}
		res := Run(context.Background(), o)
		assertStatus(t, res, StatusInconclusive) // the goal is not proven
		if got := results(res); got != "1000 held, 2000 unmeasured, 3000 broke" {
			t.Fatalf("%s: %s", got, res.Reason)
		}
	}))
	t.Run("aborted while the last step waits for its check", onTestClock(func(t *testing.T) {
		ctx, abort := context.WithCancel(context.Background())
		defer abort()
		o, _ := search(t, 0, goesBad(4*testStep-50*time.Millisecond))
		o.Experiment.Spec.SteadyState[0].For = experiment.Duration(200 * time.Millisecond)
		o.OnEvent = func(e Event) {
			if e.Step != nil && e.Step.Rate == 4000 && e.Step.Result == StepHeld {
				abort()
			}
		}
		res := Run(ctx, o)
		assertStatus(t, res, StatusInconclusive)
		if got := results(res); !strings.HasSuffix(got, "3000 held, 4000 unmeasured") || !strings.Contains(res.Reason, "holds at least 3000") {
			t.Fatalf("%s: %s", got, res.Reason)
		}
	}))
}

func TestTheValueAtTheVeryEndOfTheLastStepCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o, _ := search(t, 4000, goesBad(4*testStep-2*time.Millisecond))
		res := Run(context.Background(), o)
		assertStatus(t, res, StatusFailed)
		if res.Limit.BrokeAt != 4000 {
			t.Fatalf("%s: %s", results(res), res.Reason)
		}
	})
}

func TestServicesThatStayBrokenAfterTheSearchFail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := false
		o, l := search(t, 1000, func(at time.Duration) (float64, error) {
			broken = broken || at > testStep+30*time.Millisecond
			if broken {
				return 0.5, nil
			}
			return 0.001, nil
		})
		res := Run(context.Background(), o)
		assertStatus(t, res, StatusFailed)
		l.assertStopped(t)
		if !strings.Contains(res.Reason, "holds 1000") || !strings.Contains(res.Reason, "did not recover") {
			t.Fatal(res.Reason)
		}
	})
}

func TestASearchThatCannotStartSendsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*Options, *fakeLoad)
		value   func(time.Duration) (float64, error)
		want    Status
	}{
		"k6 missing":        {func(_ *Options, l *fakeLoad) { l.startErr = errors.New("k6 was not found") }, goesBad(never), StatusError},
		"no generator":      {func(o *Options, _ *fakeLoad) { o.Load = nil }, goesBad(never), StatusError},
		"unhealthy already": {func(*Options, *fakeLoad) {}, func(time.Duration) (float64, error) { return 0.5, nil }, StatusSkipped},
		"dry run":           {func(o *Options, _ *fakeLoad) { o.DryRun = true }, goesBad(never), StatusDryRun},
	} {
		t.Run(name, onTestClock(func(t *testing.T) {
			o, l := search(t, 0, tc.value)
			tc.prepare(&o, l)
			res := Run(context.Background(), o)
			assertStatus(t, res, tc.want)
			if len(l.streams) != 0 || !strings.Contains(res.Reason, "no traffic sent") || strings.Contains(res.Reason, "injected") {
				t.Fatal(res.Reason)
			}
		}))
	}
}

func TestASearchLeavesARecordWithoutAFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o, _ := search(t, 0, goesBad(10*time.Millisecond))
		res := Run(context.Background(), o)
		assertStatus(t, res, StatusMeasured)
		rec, err := loadRec(o)
		if err != nil {
			t.Fatal(err)
		}
		if !rec.Final || rec.Status != "Measured" || rec.Fault != "" || len(rec.Items) != 0 || rec.MayHaveActiveFault() {
			t.Fatalf("%+v", rec)
		}
	})
}
