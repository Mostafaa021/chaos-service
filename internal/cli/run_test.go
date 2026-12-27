package cli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// runAgain starts the experiment on the proxy reviews with the key of an
// earlier run, and returns the exit code and what was printed.
func runAgain(t *testing.T, g *globalFlags) (int, string) {
	t.Helper()
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = out
	err = runExperiment(g, &runFlags{local: true, idempotencyKey: "job:7"}, "../../examples/experiments/mesh-reviews-latency.yaml")
	os.Stdout = old
	out.Close()
	printed, _ := os.ReadFile(out.Name())
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("got %v\n%s", err, printed)
	}
	return ee.Code, string(printed) + ee.Error()
}

// earlier stores a run with the same key whose fault may still be active.
func earlier(t *testing.T, change func(*rollback.Record)) {
	t.Helper()
	r := &rollback.Record{RunID: "r-old", IdempotencyKey: "job:7", Experiment: "x", Environment: "mesh", Status: "Observing", CreatedAt: time.Now(),
		Items: []rollback.Item{{Seq: 1, Plugin: "toxiproxy.latency", State: rollback.ItemApplied, Target: plugins.Target{ID: "reviews", Name: "proxy/reviews"},
			Undo: plugins.Undo{"proxy": "reviews", "toxic": "chaos-r-old-latency"}}}}
	change(r)
	if err := testStore.SaveRun(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func runsInStore(t *testing.T) []*rollback.Record {
	t.Helper()
	rs, err := testStore.ListRuns(context.Background(), storage.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestARetryGetsTheResultOfTheFirstRun(t *testing.T) {
	g := testConfig(t, "test-shared")
	earlier(t, func(r *rollback.Record) {
		r.Final, r.Status, r.ExitCode, r.Reason, r.ReportPath = true, "Failed", 1, "too many errors", "reports/old.json"
	})
	code, out := runAgain(t, g)
	if code != 1 || !strings.Contains(out, "already used by run r-old → Failed (exit 1): too many errors") || !strings.Contains(out, "report: reports/old.json") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if n := len(runsInStore(t)); n != 1 {
		t.Fatalf("%d runs, want only the first", n)
	}
}

func TestARetryDoesNotDisturbARunThatIsStillGoing(t *testing.T) {
	g := testConfig(t, "test-shared")
	earlier(t, func(*rollback.Record) {})
	code, out := runAgain(t, g)
	if code != 2 || !strings.Contains(out, "TARGET_BUSY") || !strings.Contains(out, "r-old") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if rs := runsInStore(t); len(rs) != 1 || rs[0].Final {
		t.Fatalf("the first run was changed: %+v", rs[0])
	}
}

// proxyWithFault answers like Toxiproxy with the fault of r-old, until it is removed.
func proxyWithFault(t *testing.T, g *globalFlags) (removed *atomic.Bool) {
	t.Helper()
	removed = &atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy := `{"name":"reviews","enabled":true,"upstream":"reviews:8080","toxics":[{"name":"chaos-r-old-latency","type":"latency"}]}`
		if removed.Load() {
			proxy = `{"name":"reviews","enabled":true,"upstream":"reviews:8080","toxics":[]}`
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /proxies":
			_, _ = w.Write([]byte(`{"reviews":` + proxy + `}`))
		case "GET /proxies/reviews":
			_, _ = w.Write([]byte(proxy))
		case "DELETE /proxies/reviews/toxics/chaos-r-old-latency":
			removed.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected call: %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	b, err := os.ReadFile(g.config)
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(strings.Replace(string(b), "toxiproxy: { url: http://127.0.0.1:1,", "toxiproxy: { url: "+srv.URL+",", 1))
	if err := os.WriteFile(g.config, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return removed
}

func TestARetryAfterACrashUndoesTheOldFaultAndRunsAgain(t *testing.T) {
	g := testConfig(t, "test-shared")
	removed := proxyWithFault(t, g)
	earlier(t, func(*rollback.Record) {})
	testStore.Advance(rollback.StaleAfter + time.Second) // nobody saved it since: its runner is gone
	code, out := runAgain(t, g)
	if !removed.Load() || !strings.Contains(out, "previous run r-old with this key died mid-run") {
		t.Fatalf("exit %d, old fault removed: %v\n%s", code, removed.Load(), out)
	}
	// The new run began: it ends with an error, as there are no measurements here.
	if rs := runsInStore(t); code != 3 || len(rs) != 2 || !rs[0].Final || !rs[1].Final {
		t.Fatalf("exit %d, %d runs\n%s", code, len(rs), out)
	}
}

func TestNoNewRunWhileTheOldFaultCannotBeUndone(t *testing.T) {
	g := testConfig(t, "test-shared")
	earlier(t, func(r *rollback.Record) { r.Environment = "gone" }) // no longer in the config
	testStore.Advance(rollback.StaleAfter + time.Second)
	code, out := runAgain(t, g)
	if code != 4 || !strings.Contains(out, "chaosctl cleanup --run-id r-old") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if n := len(runsInStore(t)); n != 1 {
		t.Fatalf("%d runs, want only the first", n)
	}
}
