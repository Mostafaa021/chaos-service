// Package watchdog removes faults that outlived their run (design §13). Every
// fault that would stay carries its end time, so this package needs neither the
// server nor a record, and never has to guess whether an agent is still alive.
package watchdog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// Watch is all faults of one platform in one place.
type Watch struct {
	Name  string // for the log: "mesh toxiproxy"
	Fault plugins.Expirer
}

type Watchdog struct {
	Watches []Watch
	Log     *slog.Logger
	Every   time.Duration // between two looks (default 15s)
	Timeout time.Duration // of one look (default 30s)
	Stale   time.Duration // healthy means: every watch had a good look within this (default 1m)
	// Removed is told about every fault that was removed. It must not block:
	// cleaning up goes first.
	Removed func(watch string, f plugins.Leftover, late time.Duration)

	mu   sync.Mutex
	good map[string]time.Time // last good look of each watch
}

// Run looks until ctx ends. Each watch has a loop of its own, so a platform
// that hangs doesn't keep the watchdog from cleaning up on the others.
func (w *Watchdog) Run(ctx context.Context) {
	w.defaults()
	var wg sync.WaitGroup
	for _, x := range w.Watches {
		wg.Go(func() {
			told := map[plugins.Leftover]bool{} // undated faults already in the log
			for {
				w.look(ctx, x, told)
				select {
				case <-ctx.Done():
					return
				case <-time.After(w.Every):
				}
			}
		})
	}
	wg.Wait()
}

func (w *Watchdog) defaults() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Every <= 0 {
		w.Every = 15 * time.Second
	}
	if w.Timeout <= 0 {
		w.Timeout = 30 * time.Second
	}
	if w.Stale <= 0 {
		w.Stale = time.Minute
	}
	if w.good == nil {
		w.good = map[string]time.Time{}
	}
}

func (w *Watchdog) look(ctx context.Context, x Watch, told map[plugins.Leftover]bool) {
	callCtx, cancel := context.WithTimeout(ctx, w.Timeout)
	defer cancel()
	now := time.Now()
	removed, undated, err := x.Fault.SweepExpired(callCtx, now)
	for _, f := range removed {
		w.Log.Warn("removed a fault that outlived its run", "watch", x.Name, "run", f.RunID, "what", f.What,
			"until", f.Until.UTC().Format(time.RFC3339), "late", now.Sub(f.Until).Round(time.Second).String())
		if w.Removed != nil {
			w.Removed(x.Name, f, now.Sub(f.Until))
		}
	}
	for _, f := range undated {
		if !told[f] {
			told[f] = true
			w.Log.Warn("left a fault alone: it has no end time", "watch", x.Name, "run", f.RunID, "what", f.What)
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			w.Log.Error("could not clean up, trying again", "watch", x.Name, "err", err)
		}
		return
	}
	w.mu.Lock()
	w.good[x.Name] = time.Now()
	w.mu.Unlock()
}

// Healthy returns nil if every watch had a good look lately.
func (w *Watchdog) Healthy() error {
	w.defaults()
	w.mu.Lock()
	defer w.mu.Unlock()
	var blind []string
	for _, x := range w.Watches {
		if at, ok := w.good[x.Name]; !ok || time.Since(at) > w.Stale {
			blind = append(blind, x.Name)
		}
	}
	if len(w.Watches) == 0 {
		return errors.New("nothing to watch")
	}
	if len(blind) > 0 {
		sort.Strings(blind)
		return fmt.Errorf("no good look lately: %s", strings.Join(blind, ", "))
	}
	return nil
}

// Handler answers GET /healthz.
func (w *Watchdog) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(rw http.ResponseWriter, _ *http.Request) {
		if err := w.Healthy(); err != nil {
			http.Error(rw, err.Error(), http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(rw, "ok")
	})
	return mux
}
