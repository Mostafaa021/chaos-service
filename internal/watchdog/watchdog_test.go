package watchdog

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

type fakeFault struct {
	mu     sync.Mutex
	faults []plugins.Leftover
	err    error
	hang   bool
	looks  int
}

func (f *fakeFault) ExpireAt(time.Time) {}
func (f *fakeFault) SweepExpired(ctx context.Context, now time.Time) (removed, undated []plugins.Leftover, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.looks++
	if f.hang {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	if f.err != nil {
		return nil, nil, f.err
	}
	var kept []plugins.Leftover
	for _, l := range f.faults {
		switch {
		case l.Until.IsZero():
			undated, kept = append(undated, l), append(kept, l)
		case now.After(l.Until):
			removed = append(removed, l)
		default:
			kept = append(kept, l)
		}
	}
	f.faults = kept
	return removed, undated, nil
}

func (f *fakeFault) set(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }
func (f *fakeFault) left() int     { f.mu.Lock(); defer f.mu.Unlock(); return len(f.faults) }

// start runs a watchdog on the test clock. stop ends it and returns its log.
func start(t *testing.T, faults ...*fakeFault) (w *Watchdog, stop func() string) {
	t.Helper()
	var out bytes.Buffer
	w = &Watchdog{Log: slog.New(slog.NewTextHandler(&out, nil))}
	for i, f := range faults {
		w.Watches = append(w.Watches, Watch{Name: string(rune('a' + i)), Fault: f})
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	synctest.Wait()
	return w, func() string { cancel(); <-done; return out.String() }
}

func after(d time.Duration) { time.Sleep(d); synctest.Wait() }

func TestAFaultIsRemovedSoonAfterItsEndTimeAndNotBefore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeFault{faults: []plugins.Leftover{{RunID: "r1", What: "container a", Until: time.Now().Add(40 * time.Second)}}}
		w, stop := start(t, f)
		var told []string
		w.Removed = func(watch string, l plugins.Leftover, late time.Duration) {
			told = append(told, watch+" "+l.RunID+" "+late.String())
		}
		after(39 * time.Second)
		if f.left() != 1 {
			t.Fatal("removed before its end time")
		}
		after(16 * time.Second)
		if f.left() != 0 {
			t.Fatal("still there 15 seconds after its end time")
		}
		if log := stop(); !strings.Contains(log, "run=r1") || !strings.Contains(log, "late=5s") {
			t.Fatal(log)
		}
		if len(told) != 1 || told[0] != "a r1 5s" { // people get a message, once
			t.Fatal(told)
		}
	})
}

func TestAFailedLookIsRepeatedAndMakesItUnhealthy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeFault{}
		w, stop := start(t, f)
		if err := w.Healthy(); err != nil {
			t.Fatal(err)
		}
		f.set(errors.New("docker is down"))
		after(50 * time.Second)
		if err := w.Healthy(); err != nil {
			t.Fatalf("one minute of grace: %v", err)
		}
		after(20 * time.Second)
		rec := httptest.NewRecorder()
		w.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), "a") {
			t.Fatal(rec.Code, rec.Body.String())
		}
		f.set(nil)
		after(15 * time.Second)
		if err := w.Healthy(); err != nil {
			t.Fatalf("it must recover by itself: %v", err)
		}
		if log := stop(); !strings.Contains(log, "docker is down") {
			t.Fatal(log)
		}
	})
}

func TestUnhealthyIfThePlatformWasNeverReached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, stop := start(t, &fakeFault{err: errors.New("no way")})
		if w.Healthy() == nil {
			t.Fatal("healthy without one good look")
		}
		stop()
	})
}

func TestAPlatformThatHangsDoesNotBlockTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		good := &fakeFault{faults: []plugins.Leftover{{RunID: "r1", Until: time.Now().Add(time.Second)}}}
		w, stop := start(t, &fakeFault{hang: true}, good)
		after(16 * time.Second)
		if good.left() != 0 {
			t.Fatal("the fault on the healthy platform stayed")
		}
		if err := w.Healthy(); err == nil || strings.Contains(err.Error(), "b") {
			t.Fatalf("only a is blind: %v", err)
		}
		stop()
	})
}

func TestAFaultWithoutAnEndTimeIsLeftAloneAndLoggedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeFault{faults: []plugins.Leftover{{RunID: "old", What: "toxic x"}}}
		_, stop := start(t, f)
		after(time.Hour)
		if f.left() != 1 {
			t.Fatal("touched")
		}
		if log := stop(); strings.Count(log, "no end time") != 1 {
			t.Fatal(log)
		}
	})
}
