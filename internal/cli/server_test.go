package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
)

// sharedMemory stands in for the database: every open gets the same store.
type sharedMemory struct{ *memory.Store }

func (sharedMemory) Close() error { return nil }

var testStore sharedMemory

func init() {
	storage.Register("test-shared", func(context.Context, storage.OpenParams) (storage.Store, error) { return testStore, nil })
}

func testConfig(t *testing.T, provider string) *globalFlags {
	t.Helper()
	testStore = sharedMemory{memory.New()}
	p := filepath.Join(t.TempDir(), "chaosctl.yaml")
	err := os.WriteFile(p, []byte(`
environments:
  mesh:
    prometheus: { url: http://127.0.0.1:1 }
    toxiproxy: { url: http://127.0.0.1:1, proxies: [reviews] }
    agentTokenEnv: TEST_AGENT_TOKEN
guardrails: { maxDuration: 10m, maxBlastRadiusPercent: 50, maxTargets: 3, allowedFaults: [toxiproxy.latency] }
storage: { provider: `+provider+` }
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	return &globalFlags{config: p, stateDir: t.TempDir()}
}

// stdin feeds one line to a command that reads a password.
func stdin(t *testing.T, line string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in")
	if err := os.WriteFile(p, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

// refusedRun starts an experiment on the proxy reviews and wants it refused
// before anything happens.
func refusedRun(t *testing.T, g *globalFlags, want string) {
	t.Helper()
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = out
	err = runExperiment(g, &runFlags{local: true}, "../../examples/experiments/mesh-reviews-latency.yaml")
	os.Stdout = old
	out.Close()
	printed, _ := os.ReadFile(out.Name())
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 2 || !strings.Contains(string(printed), want) {
		t.Fatalf("got %v\n%s", err, printed)
	}
	if runs, _ := testStore.ListRuns(context.Background(), storage.RunFilter{}); len(runs) != 0 {
		t.Fatalf("a refused run left a record: %+v", runs)
	}
}

func TestKillSwitchStopsTheCLIToo(t *testing.T) {
	g := testConfig(t, "test-shared")
	if _, err := testStore.ActivateKillSwitch(context.Background(), "vera", "site down"); err != nil {
		t.Fatal(err)
	}
	refusedRun(t, g, "KILL_SWITCH_ACTIVE: kill switch pressed by vera: site down")
}

// The CLI doesn't know who runs it, so it can't be the way around an approval.
func TestTheCLILeavesOwnedServicesToTheServer(t *testing.T) {
	g := testConfig(t, "test-shared")
	ctx := context.Background()
	if err := errors.Join(testStore.CreateTeam(ctx, "Shop"),
		testStore.SetOwner(ctx, "", storage.Owner{Environment: "mesh", Service: "reviews", Team: "Shop"})); err != nil {
		t.Fatal(err)
	}
	refusedRun(t, g, "NEEDS_APPROVAL: team Shop must approve this first: start it in the web app")
}

func TestTheCLIKeepsTheTimeWindow(t *testing.T) {
	g := testConfig(t, "test-shared")
	b, err := os.ReadFile(g.config)
	if err != nil {
		t.Fatal(err)
	}
	later := strings.ToLower(time.Now().UTC().AddDate(0, 0, 3).Format("Mon"))
	b = bytes.Replace(b, []byte("    agentTokenEnv:"), []byte("    windows: { timezone: UTC, open: [{ days: ["+later+"], from: \"08:00\", to: \"18:00\" }] }\n    agentTokenEnv:"), 1)
	if err := os.WriteFile(g.config, b, 0o600); err != nil {
		t.Fatal(err)
	}
	refusedRun(t, g, "OUTSIDE_WINDOW: this can take")
}

func TestTheCLIKeepsTheRulesSetInTheApp(t *testing.T) {
	g := testConfig(t, "test-shared")
	for from, tc := range []struct{ rules, want string }{
		{`{"blockedFaults":["toxiproxy.latency"]}`, "FAULT_NOT_ALLOWED"},
		{`{"maxDuration":"1s"}`, "GUARDRAIL_EXCEEDED"},
		{`{"windows":{"timezone":"UTC","open":[{"days":["` + strings.ToLower(time.Now().UTC().AddDate(0, 0, 3).Format("Mon")) + `"],"from":"08:00","to":"18:00"}]}}`, "OUTSIDE_WINDOW"},
	} {
		if _, err := testStore.SetRules(context.Background(), from, storage.EnvironmentRules{Environment: "mesh", Rules: []byte(tc.rules), UpdatedBy: "anna"}); err != nil {
			t.Fatal(err)
		}
		refusedRun(t, g, tc.want)
	}
}

func TestServeAndUserCommands(t *testing.T) {
	g := testConfig(t, "test-shared")
	t.Setenv("TEST_AGENT_TOKEN", strings.Repeat("t", 32))
	stdin(t, "a long password")
	add := newUserCmd(g)
	add.SetArgs([]string{"add", "anna", "--role", "admin"})
	if err := add.Execute(); err != nil {
		t.Fatal(err)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	base := "http://" + l.Addr().String()
	go func() { done <- serve(ctx, g, l, base, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	res, err := http.Post(base+"/api/login", "application/json", strings.NewReader(`{"name":"anna","password":"a long password"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.Cookies()[0].Secure {
		t.Fatalf("%s %+v (a plain http address can't use a Secure cookie)", res.Status, res.Cookies())
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
}

// Its token can only be shown by the app, and an account without one is of no use.
func TestTheAccountOfAPipelineIsAddedInTheApp(t *testing.T) {
	add := newUserCmd(testConfig(t, "test-shared"))
	add.SilenceErrors, add.SilenceUsage = true, true
	add.SetArgs([]string{"add", "jenkins", "--role", "pipeline"})
	if err := add.Execute(); code(err) != 2 || !strings.Contains(err.Error(), "page Users") {
		t.Fatal(err)
	}
}

func TestServeRefusesUnsafeSetups(t *testing.T) {
	try := func(provider, publicURL string) string {
		g := testConfig(t, provider)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := serve(ctx, g, l, publicURL, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
			return err.Error()
		}
		return ""
	}
	t.Setenv("TEST_AGENT_TOKEN", "")
	if e := try("test-shared", "http://localhost"); !strings.Contains(e, "TEST_AGENT_TOKEN is empty") {
		t.Errorf("missing agent token: %q", e)
	}
	t.Setenv("TEST_AGENT_TOKEN", strings.Repeat("t", 32))
	if e := try("file", "http://localhost"); !strings.Contains(e, "no shared queue") {
		t.Errorf("file storage: %q", e)
	}
	if e := try("test-shared", "http://chaos.example.com"); !strings.Contains(e, "https") {
		t.Errorf("plain http for a real host: %q", e)
	}
}
