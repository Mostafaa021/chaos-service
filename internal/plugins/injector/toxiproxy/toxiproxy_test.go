package toxiproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// fakeToxiproxy implements the parts of the Toxiproxy API the plugin uses.
type fakeToxiproxy struct {
	mu      sync.Mutex
	proxies map[string]*proxy
}

func newFake(names ...string) (*fakeToxiproxy, *httptest.Server) {
	f := &fakeToxiproxy{proxies: map[string]*proxy{}}
	for _, n := range names {
		f.proxies[n] = &proxy{Name: n, Enabled: true, Upstream: n + ":8080", Toxics: []toxic{}}
	}
	return f, httptest.NewServer(f)
}

func (f *fakeToxiproxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && len(parts) == 1:
		json.NewEncoder(w).Encode(f.proxies)
	case r.Method == http.MethodGet && len(parts) == 2:
		p, ok := f.proxies[parts[1]]
		if !ok {
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(p)
	case r.Method == http.MethodPost && len(parts) == 3:
		p := f.proxies[parts[1]]
		var tx toxic
		json.NewDecoder(r.Body).Decode(&tx)
		for _, e := range p.Toxics {
			if e.Name == tx.Name {
				w.WriteHeader(409)
				return
			}
		}
		p.Toxics = append(p.Toxics, tx)
		json.NewEncoder(w).Encode(tx)
	case r.Method == http.MethodDelete && len(parts) == 4:
		p := f.proxies[parts[1]]
		for i, e := range p.Toxics {
			if e.Name == parts[3] {
				p.Toxics = append(p.Toxics[:i], p.Toxics[i+1:]...)
				w.WriteHeader(204)
				return
			}
		}
		w.WriteHeader(404)
	default:
		w.WriteHeader(400)
	}
}

func (f *fakeToxiproxy) toxics(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.proxies[name].Toxics)
}

func latency(apiURL string, optedIn []string) *Fault { return newFault(kinds[0], apiURL, optedIn) }

var latencyParams = map[string]any{"proxy": "payments", "latencyMs": 500}

func TestLatencyLifecycle(t *testing.T) {
	fake, srv := newFake("payments", "users")
	defer srv.Close()
	l := latency(srv.URL, []string{"payments"})
	ctx := context.Background()

	ts, err := l.Resolve(ctx, experiment.Target{Kind: "toxiproxy"}, latencyParams)
	if err != nil || len(ts) != 1 || !ts[0].Eligible() {
		t.Fatalf("resolve: %v %+v", err, ts)
	}
	undo, err := l.Inject(ctx, "r1", ts[0], latencyParams)
	if err != nil {
		t.Fatal(err)
	}
	if fake.toxics("payments") != 1 {
		t.Fatal("toxic not created")
	}
	if _, err := l.Inject(ctx, "r1", ts[0], latencyParams); err != nil {
		t.Fatalf("re-inject after timeout must be idempotent: %v", err)
	}
	if err := l.Verify(ctx, "r1", ts[0], undo); !errors.Is(err, plugins.ErrStillFaulty) {
		t.Fatalf("verify before rollback = %v, want ErrStillFaulty", err)
	}
	for i := 0; i < 2; i++ { // rollback twice: idempotent
		if err := l.Rollback(ctx, "r1", ts[0], undo); err != nil {
			t.Fatalf("rollback %d: %v", i, err)
		}
	}
	if err := l.Verify(ctx, "r1", ts[0], undo); err != nil {
		t.Fatalf("verify after rollback: %v", err)
	}
}

func TestRollbackWithoutUndo(t *testing.T) {
	// Crash between "intent" and "applied": rollback must work from target + run ID.
	fake, srv := newFake("payments")
	defer srv.Close()
	l := latency(srv.URL, []string{"payments"})
	ts, _ := l.Resolve(context.Background(), experiment.Target{}, latencyParams)
	l.Inject(context.Background(), "r9", ts[0], latencyParams)
	if err := l.Rollback(context.Background(), "r9", ts[0], nil); err != nil {
		t.Fatal(err)
	}
	if fake.toxics("payments") != 0 {
		t.Fatal("toxic still present")
	}
}

func TestSweepRemovesOnlyThisRun(t *testing.T) {
	fake, srv := newFake("payments", "users")
	defer srv.Close()
	l := latency(srv.URL, []string{"payments", "users"})
	ctx := context.Background()
	for _, run := range []string{"r1", "r2"} {
		for _, p := range []string{"payments", "users"} {
			pp := map[string]any{"proxy": p, "latencyMs": 10}
			ts, _ := l.Resolve(ctx, experiment.Target{}, pp)
			l.Inject(ctx, run, ts[0], pp)
		}
	}
	removed, err := l.Sweep(ctx, "r1")
	if err != nil || len(removed) != 2 {
		t.Fatalf("sweep: %v %v", removed, err)
	}
	if fake.toxics("payments") != 1 || fake.toxics("users") != 1 {
		t.Fatal("sweep touched another run's toxics")
	}
}

func TestNotOptedInAndMissing(t *testing.T) {
	_, srv := newFake("payments")
	defer srv.Close()
	l := latency(srv.URL, nil)
	ts, _ := l.Resolve(context.Background(), experiment.Target{}, latencyParams)
	if len(ts) != 1 || ts[0].OptedIn {
		t.Fatalf("proxy not in allow-list must not be opted in: %+v", ts)
	}
	ts, err := l.Resolve(context.Background(), experiment.Target{}, map[string]any{"proxy": "nope", "latencyMs": 1})
	if err != nil || len(ts) != 0 {
		t.Fatalf("missing proxy → no targets, got %v %v", ts, err)
	}
}

func TestValidateParams(t *testing.T) {
	l := latency("http://x", nil)
	bad := []map[string]any{
		{},
		{"proxy": "p", "latencyMs": 0},
		{"proxy": "p", "latencyMs": 10, "jitterMs": 20},
		{"proxy": "p", "latencyMs": 10, "toxicity": 1.5},
		{"proxy": "p", "latencyMs": 10, "toxicity": 0}, // explicit 0 must not become the default 100%
		{"proxy": "p", "latencyMs": 10, "typo": 1},
	}
	for _, p := range bad {
		if err := l.ValidateParams(p); err == nil {
			t.Errorf("expected error for %v", p)
		}
	}
	if err := l.ValidateParams(latencyParams); err != nil {
		t.Fatal(err)
	}
}

// Gap G4: a Toxiproxy restart drops toxics; CheckActive notices.
func TestCheckActiveNoticesLostToxic(t *testing.T) {
	fake, srv := newFake("payments")
	l := latency(srv.URL, []string{"payments"})
	ctx := context.Background()
	ts, _ := l.Resolve(ctx, experiment.Target{Kind: "toxiproxy"}, latencyParams)
	undo, err := l.Inject(ctx, "r1", ts[0], latencyParams)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.CheckActive(ctx, "r1", ts[0], undo); err != nil {
		t.Fatalf("toxic in place: %v", err)
	}
	fake.mu.Lock()
	fake.proxies["payments"].Toxics = []toxic{} // what a restart does
	fake.mu.Unlock()
	if err := l.CheckActive(ctx, "r1", ts[0], undo); !errors.Is(err, plugins.ErrFaultLost) {
		t.Fatalf("after restart: got %v, want ErrFaultLost", err)
	}
	srv.Close()
	if err := l.CheckActive(ctx, "r1", ts[0], undo); !errors.Is(err, plugins.ErrPlatformUnavailable) {
		t.Fatalf("Toxiproxy down: got %v, want ErrPlatformUnavailable", err)
	}
	if err := l.Verify(ctx, "r1", ts[0], undo); !errors.Is(err, plugins.ErrPlatformUnavailable) {
		t.Fatalf("verify with Toxiproxy down: got %v, want ErrPlatformUnavailable (G3)", err)
	}
}

// A run ID that is a prefix of another must not sweep the other run's toxic.
func TestSweepDoesNotMatchByRunIDPrefix(t *testing.T) {
	f, srv := newFake("payments")
	defer srv.Close()
	l := latency(srv.URL, []string{"payments"})
	tg := plugins.Target{ID: "payments", Name: "payments"}
	if _, err := l.Inject(context.Background(), "r10", tg, map[string]any{"proxy": "payments", "latencyMs": 100}); err != nil {
		t.Fatal(err)
	}
	if swept, err := l.Sweep(context.Background(), "r1"); err != nil || len(swept) != 0 || f.toxics("payments") != 1 {
		t.Fatalf("sweep of r1 removed %v (%v)", swept, err)
	}
}

func TestSweepExpiredRemovesOnlyWhatIsPastItsEndTime(t *testing.T) {
	fake, srv := newFake("payments", "users", "orders", "reviews")
	defer srv.Close()
	ctx, now := context.Background(), time.Unix(1_800_000_000, 0)
	put := func(proxy, runID string, until time.Time) {
		l := latency(srv.URL, nil)
		if !until.IsZero() {
			l.ExpireAt(until)
		}
		if _, err := l.Inject(ctx, runID, plugins.Target{ID: proxy}, map[string]any{"proxy": proxy, "latencyMs": 5}); err != nil {
			t.Fatal(err)
		}
	}
	put("payments", "r20261223-ab-latency-1", now.Add(-time.Second)) // a run ID may have dashes, and even this word
	put("users", "r2", now.Add(time.Second))
	put("orders", "r3", time.Time{}) // made by an older version
	fake.proxies["reviews"].Toxics = append(fake.proxies["reviews"].Toxics, toxic{Name: "somebody-else"})

	// A fresh plugin: the watchdog knows nothing of these runs.
	removed, undated, err := latency(srv.URL, nil).SweepExpired(ctx, now)
	if err != nil || len(removed) != 1 || removed[0].RunID != "r20261223-ab-latency-1" || !removed[0].Until.Equal(now.Add(-time.Second)) {
		t.Fatalf("%+v %v", removed, err)
	}
	if len(undated) != 1 || undated[0].RunID != "r3" {
		t.Fatalf("%+v", undated)
	}
	for proxy, want := range map[string]int{"payments": 0, "users": 1, "orders": 1, "reviews": 1} {
		if got := fake.toxics(proxy); got != want {
			t.Errorf("%s has %d toxics, want %d", proxy, got, want)
		}
	}
}

func TestRollbackFindsADatedToxicWithoutUndo(t *testing.T) {
	fake, srv := newFake("payments")
	defer srv.Close()
	ctx, tg := context.Background(), plugins.Target{ID: "payments"}
	l := latency(srv.URL, nil)
	l.ExpireAt(time.Now())
	undo, err := l.Inject(ctx, "r1", tg, latencyParams)
	if err != nil {
		t.Fatal(err)
	}
	// Another process, which doesn't know the end time.
	other := latency(srv.URL, nil)
	if err := other.CheckActive(ctx, "r1", tg, undo); err != nil {
		t.Fatal(err)
	}
	if s := other.ManualSteps("r1", tg, nil); !strings.Contains(s, "chaos-r1-") {
		t.Fatal(s)
	}
	if err := other.Rollback(ctx, "r1", tg, nil); err != nil || fake.toxics("payments") != 0 {
		t.Fatalf("%v, %d left", err, fake.toxics("payments"))
	}
	if err := other.Rollback(ctx, "r1", plugins.Target{ID: "gone"}, nil); err != nil {
		t.Fatalf("a proxy that is gone has no toxic: %v", err)
	}
}

// What each fault sends to Toxiproxy, with its defaults and in Toxiproxy's units.
func TestEveryKindMakesItsToxic(t *testing.T) {
	want := map[string]struct {
		params     map[string]any
		toxic      string
		stream     string
		attributes map[string]any
	}{
		"toxiproxy.latency":    {map[string]any{"latencyMs": 500}, "latency", "downstream", map[string]any{"latency": 500.0, "jitter": 0.0}},
		"toxiproxy.timeout":    {map[string]any{}, "timeout", "upstream", map[string]any{"timeout": 0.0}},
		"toxiproxy.reset-peer": {map[string]any{"afterMs": 20}, "reset_peer", "downstream", map[string]any{"timeout": 20.0}},
		"toxiproxy.bandwidth":  {map[string]any{"rateKBps": 3}, "bandwidth", "downstream", map[string]any{"rate": 3.0}},
		"toxiproxy.slicer": {map[string]any{"pieceBytes": 10, "pauseMs": 40}, "slicer", "downstream",
			map[string]any{"average_size": 10.0, "size_variation": 0.0, "delay": 40000.0}}, // in microseconds
	}
	fake, srv := newFake("payments")
	defer srv.Close()
	ctx, tg := context.Background(), plugins.Target{ID: "payments"}
	all := New(srv.URL, nil)
	if len(all) != len(want) {
		t.Errorf("%d faults, %d are tested", len(all), len(want))
	}
	for _, inj := range all {
		name := inj.Info().Name
		w := want[name]
		w.params["proxy"] = "payments"
		if err := inj.ValidateParams(w.params); err != nil {
			t.Fatal(err)
		}
		undo, err := inj.Inject(ctx, "r1", tg, w.params)
		if err != nil {
			t.Fatal(err)
		}
		if err := inj.(plugins.ActiveChecker).CheckActive(ctx, "r1", tg, undo); err != nil {
			t.Error(err)
		}
		got := fake.proxies["payments"].Toxics[0]
		if got.Type != w.toxic || !reflect.DeepEqual(got.Attributes, w.attributes) || got.Stream != w.stream || got.Toxicity != 1 {
			t.Errorf("%s: %+v", name, got)
		}
		if err := inj.Rollback(ctx, "r1", tg, undo); err != nil || fake.toxics("payments") != 0 {
			t.Errorf("%s: rollback: %v", name, err)
		}
	}
}

func TestWrongParamsOfTheOtherKinds(t *testing.T) {
	bad := map[string][]map[string]any{
		"toxiproxy.timeout":    {{"closeAfterMs": -1}, {"closeAfterMs": 60001}, {"latencyMs": 5}, {"closeAfterMs": 1.5}},
		"toxiproxy.reset-peer": {{"afterMs": 60001}, {"stream": "sideways"}},
		"toxiproxy.bandwidth":  {{}, {"rateKBps": 0}}, // 0 would let nothing through: that is another fault
		"toxiproxy.slicer":     {{}, {"pieceBytes": 10, "variationBytes": 10}, {"pieceBytes": 10, "pauseMs": 1001}},
	}
	for _, inj := range New("http://x", nil) {
		for _, p := range bad[inj.Info().Name] {
			p["proxy"] = "p"
			if err := inj.ValidateParams(p); err == nil {
				t.Errorf("%s accepts %v", inj.Info().Name, p)
			}
		}
	}
}

// The watchdog asks only one of the faults.
func TestAnyFaultFindsWhatTheOthersLeft(t *testing.T) {
	fake, srv := newFake("payments")
	defer srv.Close()
	ctx, now := context.Background(), time.Unix(1_800_000_000, 0)
	for i, k := range kinds {
		f := newFault(k, srv.URL, nil)
		f.ExpireAt(now.Add(-time.Minute))
		if _, err := f.Inject(ctx, fmt.Sprintf("r%d-timeout-x", i), plugins.Target{ID: "payments"}, map[string]any{"proxy": "payments", kinds[i].numbers[0].param: 5}); err != nil {
			t.Fatal(err)
		}
	}
	removed, undated, err := latency(srv.URL, nil).SweepExpired(ctx, now)
	if err != nil || len(removed) != len(kinds) || len(undated) != 0 || fake.toxics("payments") != 0 {
		t.Fatalf("%+v %+v %v", removed, undated, err)
	}
	for i, l := range removed {
		if l.RunID != fmt.Sprintf("r%d-timeout-x", i) {
			t.Errorf("run ID %q", l.RunID)
		}
	}
}
