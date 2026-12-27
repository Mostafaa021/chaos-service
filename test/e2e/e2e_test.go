//go:build e2e

// Package e2e runs chaosctl against the 10-service polyglot demo mesh
// (Go, .NET, Java, Node.js — design §32.4).
//
//	go test -tags e2e -timeout 40m -v ./test/e2e/...
//
// Env: E2E_SKIP_UP=1 uses an already running mesh; E2E_KEEP=1 leaves it running.
// E2E_STORAGE=sqlserver runs every scenario with SQL Server storage (needs
// CHAOSCTL_SQLSERVER_DSN, see examples/storage/sqlserver); default is files.
// E2E_SUITE=server runs the chaos server scenarios instead (server_test.go).
// After EVERY scenario the suite checks the safety invariant: no chaos toxic
// left, every mesh container running, error rate back to baseline.
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/docker"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/toxiproxy"
	"github.com/Mostafaa021/chaos-service/internal/plugins/metrics/prometheus"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/wiring"

	// Scenario 14 opens the store in this process.
	_ "github.com/Mostafaa021/chaos-service/internal/storage/file"
	_ "github.com/Mostafaa021/chaos-service/internal/storage/sqlserver"
)

const (
	project = "chaos-mesh"
	promURL = "http://localhost:9090"
	toxiURL = "http://localhost:8474"
	// 14 service containers (catalog, pricing, inventory, orders run 2 replicas)
	// + loadgen + toxiproxy + prometheus.
	meshContainers = 17
	gatewayError   = `(sum(rate(demo_http_requests_total{service="gateway",code=~"5.."}[30s])) or vector(0)) / sum(rate(demo_http_requests_total{service="gateway"}[30s]))`
)

var (
	root        string // repo root
	fileCfgPath string // the mesh config as committed (file storage)
	storageKind string // "file" or "sqlserver"
	suiteID     string // makes idempotency keys unique per suite run (the DB outlives it)
	bin         string // built chaosctl
	cfgPath     string
	compose     string
	prom        = prometheus.New(promURL)
	engine      *docker.Engine
)

func TestMain(m *testing.M) {
	_, file, _, _ := runtime.Caller(0)
	root = filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	fileCfgPath = filepath.Join(root, "examples", "mesh", "chaosctl.yaml")
	cfgPath = fileCfgPath
	compose = filepath.Join(root, "examples", "mesh", "docker-compose.yml")
	suiteID = time.Now().Format("150405")

	tmp, err := os.MkdirTemp("", "chaosctl-e2e")
	must(err)
	storageKind = envOr("E2E_STORAGE", "file")
	switch os.Getenv("E2E_SUITE") {
	case "server": // TestServer: always SQL Server, in its own containers
		storageKind = "server"
	case "jenkins": // TestJenkins: the same server, used by a real Jenkins
		storageKind = "jenkins"
	case "cluster": // TestCluster: the same, against kind instead of the mesh
		storageKind = "cluster"
	case "nodes": // TestNodes: chaosctl against a cluster of its own
		storageKind = "nodes"
	case "pods": // TestPods: chaosctl against a cluster that is there already
		storageKind = "pods"
	}
	switch storageKind {
	case "file", "server", "jenkins", "cluster", "nodes", "pods":
	case "sqlserver":
		if os.Getenv("CHAOSCTL_SQLSERVER_DSN") == "" {
			logf("E2E_STORAGE=sqlserver needs CHAOSCTL_SQLSERVER_DSN")
			os.Exit(1)
		}
		base, err := os.ReadFile(fileCfgPath)
		must(err)
		cfgPath = filepath.Join(tmp, "chaosctl-sqlserver.yaml")
		must(os.WriteFile(cfgPath, append(base, []byte(`
storage:
  provider: sqlserver
  dsnEnv: CHAOSCTL_SQLSERVER_DSN
  options: { schema: chaos_e2e }
`)...), 0o600))
	default:
		logf("unknown E2E_STORAGE %q", storageKind)
		os.Exit(1)
	}
	logf("storage: %s", storageKind)
	bin = filepath.Join(tmp, "chaosctl")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	logf("building chaosctl → %s", bin)
	must(sh(root, "go", "build", "-o", bin, "./cmd/chaosctl"))

	engine, err = docker.NewEngine("")
	must(err)

	if storageKind == "cluster" || storageKind == "nodes" || storageKind == "pods" {
		suiteFrom = time.Now()
		code := m.Run()
		writeReport(code)
		os.Exit(code)
	}

	up := os.Getenv("E2E_SKIP_UP") == ""
	if up {
		logf("starting mesh (docker compose up --build --wait)")
		must(sh(root, "docker", "compose", "-f", compose, "up", "-d", "--build", "--wait"))
	}
	logf("waiting for baseline traffic and error rate < 1%%")
	if err := waitBaseline(3 * time.Minute); err != nil {
		logf("mesh never reached baseline: %v", err)
		os.Exit(1)
	}
	suiteFrom = time.Now()
	code := m.Run()
	writeReport(code)
	if up && os.Getenv("E2E_KEEP") == "" {
		logf("stopping mesh")
		_ = sh(root, "docker", "compose", "-f", compose, "down", "-v")
	}
	os.Exit(code)
}

// TestMesh runs the scenarios of design §32.4 in order.
func TestMesh(t *testing.T) {
	if storageKind != "file" && storageKind != "sqlserver" {
		t.Skip("this suite has a test of its own: TestServer, TestCluster, TestNodes or TestPods")
	}
	scenario(t, "00 every stack speaks the contract and calls every other stack", func(t *testing.T) {
		assertPolyglotMesh(t, promVector)
	})

	scenario(t, "01 dry run injects nothing", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-payments-latency.yaml"), "--dry-run")
		expect(t, out, code, 0, "DryRun")
		if tx := chaosToxics(t); len(tx) != 0 {
			t.Fatalf("dry run created toxics: %v", tx)
		}
	})

	scenario(t, "02 optional dependency slow → Passed", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
		expect(t, out, code, 0, "Passed")
	})

	scenario(t, "03 critical dependency slow → Failed by abort rule", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-payments-latency.yaml"))
		expect(t, out, code, 1, "abort rule")
	})

	// Stack matrix: one container fault per stack, each on a 2-replica service.
	scenario(t, "04 stop 1 of 2 inventory (Java) → Passed, container restarted", func(t *testing.T) {
		replicaFault(t, "mesh-inventory-stop.yaml", "inventory", 0, "Passed")
	})
	scenario(t, "05 stop 1 of 2 orders (.NET) → Passed, container restarted", func(t *testing.T) {
		replicaFault(t, "mesh-orders-stop.yaml", "orders", 0, "Passed")
	})
	scenario(t, "06 stop 1 of 2 catalog (Node.js) → Passed, container restarted", func(t *testing.T) {
		replicaFault(t, "mesh-catalog-stop.yaml", "catalog", 0, "Passed")
	})
	scenario(t, "07 pause 1 of 2 pricing (Go) → Failed, container unpaused", func(t *testing.T) {
		replicaFault(t, "mesh-pricing-pause.yaml", "pricing", 1, "Failed")
	})

	scenario(t, "08 single replica, safe blast radius → Skipped", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-payments-stop.yaml"))
		expect(t, out, code, 2, "Skipped")
	})

	scenario(t, "09 already unhealthy → Skipped by pre-check", func(t *testing.T) {
		// Make the system unhealthy ourselves (a toxic NOT named chaos-*).
		addToxic(t, "pricing", "e2e-pricing-slow", 2000)
		defer removeToxic(t, "pricing", "e2e-pricing-slow")
		waitUntil(t, 90*time.Second, "gateway error rate > 1%", func() bool {
			v, err := prom.Query(context.Background(), gatewayError)
			return err == nil && v > 0.01
		})
		out, code := chaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
		expect(t, out, code, 2, "already unhealthy")
	})

	scenario(t, "10 query returns no data → Error, nothing injected", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-no-data.yaml"))
		expect(t, out, code, 3, "no data")
	})

	scenario(t, "11 not opted in → Rejected", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-gateway-stop.yaml"))
		expect(t, out, code, 2, "TARGET_NOT_OPTED_IN")
	})

	scenario(t, "12 exceeds guardrail → Rejected", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-too-long.yaml"))
		expect(t, out, code, 2, "GUARDRAIL_EXCEEDED")
	})

	scenario(t, "13 metrics lost mid-run → Inconclusive, rolled back", func(t *testing.T) {
		p := startChaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		ctx := context.Background()
		must(engine.Stop(ctx, project+"-prometheus-1", 5))
		restarted := false
		defer func() {
			if !restarted {
				_ = engine.Start(ctx, project+"-prometheus-1")
			}
		}()
		p.waitFor(t, "▶ RollingBack", 2*time.Minute)
		// The RollingBack event is printed before the rollback runs (and saves
		// to the store), so give it a moment rather than checking at once.
		waitUntil(t, 30*time.Second, "toxic removed by the rollback", func() bool { return len(chaosToxics(t)) == 0 })
		must(engine.Start(ctx, project+"-prometheus-1"))
		restarted = true
		out, code := p.wait(t, 5*time.Minute)
		expect(t, out, code, 2, "Inconclusive")
		if !strings.Contains(out, "blind") {
			t.Fatalf("expected a 'blind' abort reason:\n%s", out)
		}
		// Until then, a check still sees the time before the stop, which ends in the
		// middle of the next scenario: longer ago than 12s, as the stop lasted 15s.
		waitUntil(t, time.Minute, "fresh measurements", func() bool {
			return len(promVector(t, `sum(rate(demo_http_requests_total{service="gateway"}[12s]))`)) > 0
		})
	})

	scenario(t, "14 user abort mid-run → Inconclusive, rolled back", func(t *testing.T) {
		// In-process, so the test can deliver the abort (Ctrl+C / Jenkins SIGTERM path).
		cfg, err := safety.LoadConfig(cfgPath)
		must(err)
		e, err := experiment.LoadFile(exp("mesh-reviews-latency.yaml"))
		must(err)
		env, _ := cfg.Env(e.Spec.Environment)
		reg := wiring.Registry(env, "", cfg.Guardrails.MaxDuration.D())
		inj, err := safety.Admit(cfg, e, reg)
		must(err)
		store, err := storage.Open(context.Background(), cfg.Storage, t.TempDir(), os.Getenv)
		must(err)
		defer store.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		res := runner.Run(ctx, runner.Options{
			RunID: "e2e-abort", Experiment: e, Injector: inj, Registry: reg, Metrics: wiring.Metrics(env), Store: store, Seed: 1,
			OnEvent: func(ev runner.Event) {
				if ev.Type == "state" && ev.Status == runner.StatusObserving {
					time.AfterFunc(8*time.Second, cancel)
				}
			},
		})
		if res.Status != runner.StatusInconclusive || !strings.Contains(res.Reason, "aborted by user") {
			t.Fatalf("status %s (%s), want Inconclusive: aborted by user", res.Status, res.Reason)
		}
		if res.FinishedAt.Sub(res.StartedAt) > 40*time.Second {
			t.Fatal("abort did not stop the 45s observation early")
		}
	})

	scenario(t, "15 crashed CLI → fault leaks, cleanup removes it", func(t *testing.T) {
		key := "e2e-crash-" + suiteID
		p := startChaosctl(t, "run", exp("mesh-payments-latency.yaml"), "--idempotency-key", key)
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		p.kill(t) // hard kill: no rollback can run
		if len(chaosToxics(t)) == 0 {
			t.Fatal("expected the killed run to leave its toxic behind")
		}
		out, code := chaosctl(t, "cleanup", "--idempotency-key", key, "--force")
		expect(t, out, code, 0, "clean")
		if tx := chaosToxics(t); len(tx) != 0 {
			t.Fatalf("cleanup left toxics: %v", tx)
		}
		out, _ = chaosctl(t, "runs")
		if !strings.Contains(out, "Inconclusive") {
			t.Fatalf("crashed run should be closed as Inconclusive:\n%s", out)
		}
	})

	scenario(t, "16 same idempotency key twice → one run", func(t *testing.T) {
		key := "e2e-idem-" + suiteID
		out1, code1 := chaosctl(t, "run", exp("mesh-payments-stop.yaml"), "--idempotency-key", key)
		expect(t, out1, code1, 2, "Skipped")
		out2, code2 := chaosctl(t, "run", exp("mesh-payments-stop.yaml"), "--idempotency-key", key)
		expect(t, out2, code2, 2, "already used by run")
		id1 := regexp.MustCompile(`run (r[0-9-]+[0-9a-f]+)`).FindStringSubmatch(out1)
		if id1 == nil || !strings.Contains(out2, id1[1]) {
			t.Fatalf("second call should return the first run's id\nfirst:\n%s\nsecond:\n%s", out1, out2)
		}
	})

	scenario(t, "17 same target twice at once → second Rejected TARGET_BUSY", func(t *testing.T) {
		first := startChaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
		first.waitFor(t, "▶ Observing", 2*time.Minute)
		// With shared (SQL Server) storage the second run is another "agent":
		// its own state dir, same database. With files it must share the dir.
		if storageKind == "sqlserver" {
			stateDir = t.TempDir()
		}
		out, code := chaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
		expect(t, out, code, 2, "TARGET_BUSY")
		if strings.Contains(out, "▶ Injecting") {
			t.Fatalf("rejected run must not inject:\n%s", out)
		}
		out, code = first.wait(t, 5*time.Minute)
		expect(t, out, code, 0, "Passed")
	})

	scenario(t, "18 killed run AND lost record → cleanup sweeps by run ID alone", func(t *testing.T) {
		// Files only: the point is a record that no longer exists (an
		// ephemeral Jenkins workspace). The run's container fault is found
		// from the Docker marker volume.
		cfgPath = fileCfgPath
		defer func() { cfgPath = cfgOf(storageKind) }()
		p := startChaosctl(t, "run", exp("mesh-inventory-stop.yaml"))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		m := regexp.MustCompile(`run (r[0-9-]+[0-9a-f]+) `).FindStringSubmatch(p.text())
		if m == nil {
			t.Fatalf("no run id in output:\n%s", p.text())
		}
		p.kill(t)
		if n := running(t, "inventory"); n != 1 {
			t.Fatalf("expected the killed run to leave 1 inventory replica stopped, %d running", n)
		}
		stateDir = t.TempDir() // the record is gone
		out, code := chaosctl(t, "cleanup", "--run-id", m[1])
		expect(t, out, code, 3, "--fault")
		// The mesh config has two environments, so the sweep must be told which.
		out, code = chaosctl(t, "cleanup", "--run-id", m[1], "--fault", docker.FaultContainerStop)
		expect(t, out, code, 3, "give --env")
		// A typo in --fault is refused, not swept as "clean" (and nothing is
		// saved that would hide the right --fault from the next attempt).
		out, code = chaosctl(t, "cleanup", "--run-id", m[1], "--fault", "docker.container_stop", "--env", "mesh")
		expect(t, out, code, 3, "unknown fault type")
		if n := running(t, "inventory"); n != 1 {
			t.Fatalf("a refused cleanup must not touch the mesh, %d inventory replicas running", n)
		}
		out, code = chaosctl(t, "cleanup", "--run-id", m[1], "--fault", docker.FaultContainerStop, "--env", "mesh")
		expect(t, out, code, 0, "sweeping")
		if !strings.Contains(out, "container ") || !strings.Contains(out, "✓ clean") {
			t.Fatalf("sweep should report the restored container:\n%s", out)
		}
		waitUntil(t, 90*time.Second, "both inventory replicas running", func() bool { return running(t, "inventory") == 2 })
		out, code = chaosctl(t, "cleanup", "--run-id", m[1], "--fault", docker.FaultContainerStop, "--env", "mesh")
		expect(t, out, code, 0, "✓ clean (0 rolled back, 0 swept)")
	})

	scenario(t, "19 fault undone by someone else mid-run → Inconclusive", func(t *testing.T) {
		// Someone runs `docker start` on the stopped replica during the run:
		// what is observed after that is not evidence, so it must not pass.
		p := startChaosctl(t, "run", exp("mesh-inventory-stop.yaml"))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		cs, err := engine.List(context.Background(), map[string]string{"com.docker.compose.project": project, "com.docker.compose.service": "inventory"})
		if err != nil {
			t.Fatal(err)
		}
		started := false
		for _, c := range cs {
			if c.State == "exited" {
				if err := engine.Start(context.Background(), c.ID); err != nil {
					t.Fatal(err)
				}
				t.Logf("started %s behind chaosctl's back", c.Name)
				started = true
			}
		}
		if !started {
			t.Fatalf("no stopped inventory replica to start: %+v", cs)
		}
		out, code := p.wait(t, 5*time.Minute)
		expect(t, out, code, 2, "Inconclusive")
		if !strings.Contains(out, "disappeared during observation") {
			t.Fatalf("reason should say the fault disappeared:\n%s", out)
		}
	})

	scenario(t, "20 extra traffic: not allowed here → Rejected; k6 missing → Error, nothing injected", func(t *testing.T) {
		out, code := chaosctl(t, "run", exp("mesh-traffic-steady.yaml"))
		expect(t, out, code, 2, "extra traffic is not allowed")

		b, err := os.ReadFile(cfgPath)
		must(err)
		allowed := strings.Replace(string(b), "      url: http://localhost:9090\n", "      url: http://localhost:9090\n    load: { startLimit: 60, hardLimit: 100, targets: [{ name: gateway, url: \"http://localhost:8080/work\" }] }\n", 1)
		if allowed == string(b) { // the file may have Windows line ends
			allowed = strings.Replace(string(b), "      url: http://localhost:9090\r\n", "      url: http://localhost:9090\r\n    load: { startLimit: 60, hardLimit: 100, targets: [{ name: gateway, url: \"http://localhost:8080/work\" }] }\r\n", 1)
		}
		cfgPath = filepath.Join(t.TempDir(), "chaosctl.yaml")
		defer func() { cfgPath = cfgOf(storageKind) }()
		must(os.WriteFile(cfgPath, []byte(allowed), 0o600))
		t.Setenv("PATH", t.TempDir())
		out, code = chaosctl(t, "run", exp("mesh-traffic-steady.yaml"))
		expect(t, out, code, 3, "k6")
		if !strings.Contains(out, "nothing injected") || strings.Contains(out, "▶ Injecting") {
			t.Fatalf("nothing may be injected without its traffic:\n%s", out)
		}
		tooMuch := filepath.Join(t.TempDir(), "x.yaml")
		b, err = os.ReadFile(exp("mesh-traffic-steady.yaml"))
		must(err)
		must(os.WriteFile(tooMuch, []byte(strings.Replace(string(b), "rate: 60", "rate: 61", 1)), 0o600))
		out, code = chaosctl(t, "run", tooMuch)
		expect(t, out, code, 2, "exceed the limit of 60")
	})

	scenario(t, "21 how much traffic, without a server: dry run; k6 missing → Error; breaks at a known step → Measured", func(t *testing.T) {
		if _, err := exec.LookPath("k6"); err != nil {
			t.Fatal("this scenario sends traffic from this computer: install k6 first")
		}
		b, err := os.ReadFile(cfgPath)
		must(err)
		allowed := strings.Replace(strings.ReplaceAll(string(b), "\r\n", "\n"), "      url: http://localhost:9090\n", "      url: http://localhost:9090\n    load: { startLimit: 80, hardLimit: 100, targets: [{ name: gateway, url: \"http://localhost:8080/work\" }] }\n", 1)
		cfgPath = filepath.Join(t.TempDir(), "chaosctl.yaml")
		defer func() { cfgPath = cfgOf(storageKind) }()
		must(os.WriteFile(cfgPath, []byte(allowed), 0o600))
		file := searchFile(t, "mesh", 40, 40, 80, 0)
		// Right after a start of the mesh the measured window is not full yet.
		waitUntil(t, time.Minute, "the usual traffic is measured", func() bool {
			v, err := prom.Query(context.Background(), `sum(rate(demo_http_requests_total{service="gateway"}[30s]))`)
			return err == nil && v > 25 && v < 40
		})

		out, code := chaosctl(t, "run", file, "--dry-run")
		expect(t, out, code, 0, "no traffic sent")
		path := os.Getenv("PATH")
		must(os.Setenv("PATH", t.TempDir()))
		out, code = chaosctl(t, "run", file)
		must(os.Setenv("PATH", path))
		expect(t, out, code, 3, "no traffic sent")

		out, code = chaosctl(t, "run", file)
		expect(t, out, code, 0, "holds 40 extra requests/s, breaks at 80")
		if !strings.Contains(out, "Measured") || strings.Contains(out, "Injecting") {
			t.Fatalf("nothing may be injected:\n%s", out)
		}
	})

	scenario(t, "22 crashed CLIs, nobody cleans up → the watchdog does, after the end time and not before", func(t *testing.T) {
		onlyOurWatchdog(t)
		const health = "127.0.0.1:18091"
		dog := startChaosctl(t, "watchdog", "--env", "mesh", "--listen", health)
		defer dog.kill(t)
		waitUntil(t, 30*time.Second, "the watchdog is healthy", func() bool {
			res, err := http.Get("http://" + health + "/healthz")
			if err != nil {
				return false
			}
			res.Body.Close()
			return res.StatusCode == 200
		})
		// One fault per platform: a cut connection and a stopped container.
		keys := []string{}
		for _, name := range []string{"mesh-reviews-cut.yaml", "mesh-inventory-stop.yaml"} { // a stopped container slows the others down for a moment
			b, err := os.ReadFile(exp(name))
			must(err)
			file := filepath.Join(t.TempDir(), name)
			must(os.WriteFile(file, []byte(strings.Replace(string(b), "duration: 45s", "duration: 20s", 1)), 0o600))
			key := "e2e-watchdog-" + name + "-" + suiteID
			keys = append(keys, key)
			p := startChaosctl(t, "run", file, "--idempotency-key", key)
			p.waitFor(t, "▶ Observing", 2*time.Minute)
			p.kill(t)
		}
		time.Sleep(35 * time.Second) // two looks, all before the end time
		if n, toxics := running(t, "inventory"), chaosToxics(t); n != 1 || len(toxics) != 1 {
			t.Fatalf("%d inventory replicas running, toxics %v: the watchdog must wait for the end time", n, toxics)
		}
		waitUntil(t, 2*time.Minute, "both inventory replicas run again", func() bool { return running(t, "inventory") == 2 })
		waitUntil(t, 2*time.Minute, "the connection works again", func() bool { return len(chaosToxics(t)) == 0 })
		waitUntil(t, 10*time.Second, "the watchdog says so", func() bool { return strings.Count(dog.text(), "outlived its run") == 2 })
		// The records of the runs are still open: cleanup closes them, nothing is left to undo.
		for _, key := range keys {
			out, code := chaosctl(t, "cleanup", "--idempotency-key", key, "--force")
			expect(t, out, code, 0, "clean")
		}
	})

	scenario(t, "23 outside the time window → Rejected, nothing touched; a dry run is allowed", func(t *testing.T) {
		b, err := os.ReadFile(cfgPath)
		must(err)
		in3days := time.Now().UTC().AddDate(0, 0, 3)
		windows := `    windows: { timezone: UTC, open: [{ days: [` + strings.ToLower(in3days.Format("Mon")) + `], from: "08:00", to: "18:00" }] }`
		text := strings.Replace(strings.ReplaceAll(string(b), "\r\n", "\n"), "      url: http://localhost:9090\n", "      url: http://localhost:9090\n"+windows+"\n", 1)
		cfgPath = filepath.Join(t.TempDir(), "chaosctl.yaml")
		defer func() { cfgPath = cfgOf(storageKind) }()
		must(os.WriteFile(cfgPath, []byte(text), 0o600))
		out, code := chaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
		expect(t, out, code, 2, "It can start from "+in3days.Format("Mon 2 Jan")+", 08:00 (UTC)")
		if strings.Contains(out, "▶") {
			t.Fatalf("a refused run must not begin:\n%s", out)
		}
		out, code = chaosctl(t, "run", exp("mesh-reviews-latency.yaml"), "--dry-run")
		expect(t, out, code, 0, "nothing injected")
	})

	// What the callers of a dependency notice, while the fault is active.
	const calls = `sum(rate(demo_downstream_calls_total{downstream=%q,outcome=%q}[20s])) or vector(0)`
	const slow = `histogram_quantile(0.99, sum by (le) (rate(demo_http_request_duration_seconds_bucket{service="orders"}[20s])))`
	timeouts, fallbacks := fmt.Sprintf(calls, "payments", "timeout"), fmt.Sprintf(calls, "reviews", "fallback")
	scenario(t, "24 critical dependency never answers → callers wait until their limit, Failed by abort rule", func(t *testing.T) {
		connectionFault(t, "mesh-payments-no-answer.yaml", timeouts, 3, 1, "abort rule")
	})
	scenario(t, "25 connections to an optional dependency cut → callers fall back at once, Passed", func(t *testing.T) {
		connectionFault(t, "mesh-reviews-cut.yaml", fallbacks, 10, 0, "Passed")
	})
	scenario(t, "26 critical dependency behind a narrow line → a little slower, Passed", func(t *testing.T) {
		connectionFault(t, "mesh-payments-narrow-line.yaml", slow, 0.3, 0, "Passed")
	})
	scenario(t, "27 answers in small pieces → too slow without one error, Failed", func(t *testing.T) {
		out := connectionFault(t, "mesh-payments-small-pieces.yaml", slow, 0.5, 1, "hypothesis broken: orders-p99-seconds")
		if strings.Contains(out, "gateway-error-rate = 0.") {
			t.Fatalf("there must be no errors:\n%s", out)
		}
	})

	scenario(t, "28 old runs are listed page by page and removed; one that left a fault behind stays", oldRuns)
	scenario(t, "29 an administrator sets up the tables; chaosctl's own login only reads and writes rows", limitedLogin)
}

func cfgOf(kind string) string {
	if kind == "sqlserver" {
		return filepath.Join(filepath.Dir(bin), "chaosctl-sqlserver.yaml")
	}
	return fileCfgPath
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// ---------------------------------------------------------------- helpers

var stateDir string

// scenario runs one case, then asserts the global safety invariant.
func scenario(t *testing.T, name string, fn func(t *testing.T)) {
	t.Run(name, func(t *testing.T) {
		stateDir = t.TempDir()
		start := time.Now()
		beginScenario(name)
		// Cleanup, not a plain call: the invariant must be checked even when the
		// scenario itself failed (t.Fatalf would otherwise skip it).
		t.Cleanup(func() {
			// Deferred: assertInvariants may stop this goroutine with t.Fatalf.
			defer func() { endScenario(!t.Failed(), time.Since(start)) }()
			switch storageKind {
			case "cluster":
				assertClusterInvariants(t)
			case "nodes":
				assertNodesHealthy(t)
			case "pods":
				assertPodsHealthy(t)
			default:
				assertInvariants(t)
			}
			t.Logf("scenario took %s", time.Since(start).Round(time.Second))
		})
		fn(t)
	})
}

func assertInvariants(t *testing.T) {
	t.Helper()
	if tx := chaosToxics(t); len(tx) != 0 {
		t.Fatalf("INVARIANT BROKEN: chaos toxics left active: %v", tx)
	}
	waitUntil(t, 90*time.Second, "every mesh container running and healthy", func() bool {
		cs, err := engine.List(context.Background(), map[string]string{"com.docker.compose.project": project})
		if err != nil {
			return false
		}
		for _, c := range cs {
			if c.State != "running" || (c.Health != "" && c.Health != "healthy") {
				return false
			}
		}
		return len(cs) == meshContainers
	})
	ms, err := engine.ListMarkers(context.Background(), map[string]string{docker.MarkerLabel: docker.FaultContainerStop})
	if err != nil {
		t.Fatalf("list docker run markers: %v", err)
	}
	if len(ms) != 0 {
		t.Fatalf("INVARIANT BROKEN: docker run markers left (a container fault not cleaned up): %v", ms)
	}
	if err := waitBaseline(2 * time.Minute); err != nil {
		t.Fatalf("INVARIANT BROKEN: mesh did not return to baseline: %v", err)
	}
}

// stacks is which stack implements each service (must match docker-compose.yml).
var stacks = map[string]string{
	"gateway": "go", "pricing": "go", "notifications": "go",
	"users": "dotnet", "orders": "dotnet", "shipping": "dotnet",
	"inventory": "java", "payments": "java",
	"catalog": "node", "reviews": "node",
}

// assertPolyglotMesh waits until Prometheus shows that every service runs on
// its expected stack, exposes the contract's metrics, and that every stack has
// successful calls to every other stack. It polls because a freshly started
// mesh needs a few scrapes (JVM and CLR warm-up) before every rate exists.
func assertPolyglotMesh(t *testing.T, query func(*testing.T, string) []sample) {
	t.Helper()
	var problems []string
	deadline := time.Now().Add(2 * time.Minute)
	for {
		var pairs []string
		problems, pairs = polyglotProblems(t, query)
		if len(problems) == 0 {
			t.Logf("stack pairs with successful calls: %s", strings.Join(pairs, ", "))
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("polyglot contract not met after 2m:\n  %s", strings.Join(problems, "\n  "))
		}
		time.Sleep(5 * time.Second)
	}
}

func polyglotProblems(t *testing.T, query func(*testing.T, string) []sample) (problems, pairs []string) {
	t.Helper()
	got := map[string]string{}
	for _, r := range query(t, `max by (service, stack) (demo_service_info)`) {
		got[r.Metric["service"]] = r.Metric["stack"]
	}
	for svc, want := range stacks {
		if got[svc] != want {
			problems = append(problems, fmt.Sprintf("service %s: stack %q, want %q", svc, got[svc], want))
		}
	}
	// Every service: request counter and a histogram with the contract's 14 buckets.
	reqs := map[string]bool{}
	for _, r := range query(t, `sum by (service) (rate(demo_http_requests_total[1m])) > 0`) {
		reqs[r.Metric["service"]] = true
	}
	buckets := map[string]float64{}
	for _, r := range query(t, `count by (service) (max by (service, le) (demo_http_request_duration_seconds_bucket))`) {
		buckets[r.Metric["service"]] = r.Value
	}
	for svc := range stacks {
		if !reqs[svc] {
			problems = append(problems, "service "+svc+" serves no traffic")
		}
		if buckets[svc] != 14 {
			problems = append(problems, fmt.Sprintf("service %s exposes %v histogram buckets, want 14", svc, buckets[svc]))
		}
	}
	// Cross-stack call matrix: successful calls for every ordered pair of different stacks.
	seen := map[string]bool{}
	for _, r := range query(t, `sum by (service, downstream) (rate(demo_downstream_calls_total{outcome="ok"}[1m])) > 0`) {
		seen[stacks[r.Metric["service"]]+"→"+stacks[r.Metric["downstream"]]] = true
	}
	all := []string{"go", "dotnet", "java", "node"}
	for _, a := range all {
		for _, b := range all {
			if a != b && !seen[a+"→"+b] {
				problems = append(problems, fmt.Sprintf("no successful %s → %s calls", a, b))
			}
		}
	}
	for p := range seen {
		pairs = append(pairs, p)
	}
	sort.Strings(pairs)
	sort.Strings(problems)
	return problems, pairs
}

// replicaFault runs a container experiment against a 2-replica service and
// checks that exactly one replica is out during the run and both are back after.
func replicaFault(t *testing.T, file, service string, wantCode int, wantText string) {
	t.Helper()
	p := startChaosctl(t, "run", exp(file))
	p.waitFor(t, "▶ Observing", 2*time.Minute)
	if n := running(t, service); n != 1 {
		t.Fatalf("during the run %d %s replicas are running, want exactly 1 (blast radius 50%%, minHealthy 1)", n, service)
	}
	out, code := p.wait(t, 5*time.Minute)
	expect(t, out, code, wantCode, wantText)
	if n := running(t, service); n != 2 {
		t.Fatalf("after rollback %d %s replicas running, want 2", n, service)
	}
}

type sample struct {
	Metric map[string]string
	Value  float64
}

// promVector runs an instant query that may return many series.
func promVector(t *testing.T, q string) []sample {
	t.Helper()
	resp, err := http.Get(promURL + "/api/v1/query?" + url.Values{"query": {q}}.Encode())
	if err != nil {
		t.Fatalf("prometheus: %v", err)
	}
	defer resp.Body.Close()
	return vector(t, resp.Body)
}

// vector reads the answer of a Prometheus query.
func vector(t *testing.T, r io.Reader) []sample {
	t.Helper()
	var body struct {
		Data struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		t.Fatalf("prometheus: %v", err)
	}
	out := make([]sample, 0, len(body.Data.Result))
	for _, r := range body.Data.Result {
		var v float64
		if s, ok := r.Value[1].(string); ok {
			fmt.Sscan(s, &v)
		}
		out = append(out, sample{Metric: r.Metric, Value: v})
	}
	return out
}

func waitBaseline(d time.Duration) error {
	deadline := time.Now().Add(d)
	var last error
	for time.Now().Before(deadline) {
		v, err := prom.Query(context.Background(), gatewayError)
		if err == nil && v < 0.01 {
			return nil
		}
		last = fmt.Errorf("error rate %v, err %v", v, err)
		time.Sleep(3 * time.Second)
	}
	return last
}

func waitUntil(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("timed out after %s waiting for: %s", d, what)
}

func exp(name string) string { return filepath.Join(root, "examples", "experiments", name) }

func chaosctl(t *testing.T, args ...string) (string, int) {
	t.Helper()
	p := startChaosctl(t, args...)
	return p.wait(t, 6*time.Minute)
}

func expect(t *testing.T, out string, code, wantCode int, wantText string) {
	t.Helper()
	if code != wantCode || !strings.Contains(out, wantText) {
		t.Fatalf("exit %d (want %d), output should contain %q:\n%s", code, wantCode, wantText, out)
	}
}

type proc struct {
	args []string
	cmd  *exec.Cmd
	mu   sync.Mutex
	out  strings.Builder
	done chan struct{}
}

func startChaosctl(t *testing.T, args ...string) *proc {
	t.Helper()
	full := append(args, "--config", cfgPath, "--state-dir", stateDir)
	cmd := exec.Command(bin, full...)
	cmd.Dir = root
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	p := &proc{args: args, cmd: cmd, done: make(chan struct{})}
	must(cmd.Start())
	go func() {
		s := bufio.NewScanner(pr)
		for s.Scan() {
			p.mu.Lock()
			p.out.WriteString(s.Text() + "\n")
			p.mu.Unlock()
		}
	}()
	go func() { cmd.Wait(); pw.Close(); close(p.done) }()
	t.Logf("$ chaosctl %s", strings.Join(args, " "))
	return p
}

// kill hard-kills chaosctl (like a lost Jenkins pod) and records it in the report.
func (p *proc) kill(t *testing.T) {
	t.Helper()
	must(p.cmd.Process.Kill())
	<-p.done
	recordCommand(p.args, -1, p.text()+"\n(killed by the test)")
}

func (p *proc) text() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.out.String()
}

func (p *proc) waitFor(t *testing.T, s string, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if strings.Contains(p.text(), s) {
			return
		}
		select {
		case <-p.done:
			t.Fatalf("chaosctl exited before %q:\n%s", s, p.text())
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for %q:\n%s", s, p.text())
}

func (p *proc) wait(t *testing.T, d time.Duration) (string, int) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(d):
		p.cmd.Process.Kill()
		t.Fatalf("chaosctl did not finish in %s:\n%s", d, p.text())
	}
	time.Sleep(100 * time.Millisecond) // let the scanner drain
	out := p.text()
	recordCommand(p.args, p.cmd.ProcessState.ExitCode(), out)
	t.Logf("exit %d\n%s", p.cmd.ProcessState.ExitCode(), out)
	return out, p.cmd.ProcessState.ExitCode()
}

func chaosToxics(t *testing.T) []string {
	t.Helper()
	tx, err := toxiproxy.ListChaosToxics(context.Background(), toxiURL)
	if err != nil {
		t.Fatalf("toxiproxy: %v", err)
	}
	return tx
}

func running(t *testing.T, service string) int {
	t.Helper()
	cs, err := engine.List(context.Background(), map[string]string{
		"com.docker.compose.project": project, "com.docker.compose.service": service,
	})
	must(err)
	n := 0
	for _, c := range cs {
		if c.State == "running" {
			n++
		}
	}
	return n
}

// connectionFault runs an experiment and checks that its fault does what it says:
// the query stays under the limit before, and gets above it during the fault.
func connectionFault(t *testing.T, file, effect string, above float64, wantCode int, wantText string) string {
	t.Helper()
	query := func() float64 {
		v, err := prom.Query(context.Background(), effect)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := query(); v > above {
		t.Fatalf("%s: %g before the fault already", effect, v)
	}
	p := startChaosctl(t, "run", exp(file))
	p.waitFor(t, "▶ Observing", 2*time.Minute)
	waitUntil(t, 40*time.Second, "the callers notice the fault", func() bool { return query() > above })
	t.Logf("%s = %g during the fault", effect, query())
	out, code := p.wait(t, 4*time.Minute)
	expect(t, out, code, wantCode, wantText)
	return out
}

func addToxic(t *testing.T, proxy, name string, latencyMs int) {
	t.Helper()
	body := fmt.Sprintf(`{"name":%q,"type":"latency","stream":"downstream","toxicity":1,"attributes":{"latency":%d}}`, name, latencyMs)
	resp, err := http.Post(toxiURL+"/proxies/"+proxy+"/toxics", "application/json", strings.NewReader(body))
	must(err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add toxic: HTTP %d", resp.StatusCode)
	}
}

func removeToxic(t *testing.T, proxy, name string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodDelete, toxiURL+"/proxies/"+proxy+"/toxics/"+name, nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
	}
}

func sh(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return nil
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func logf(f string, a ...any) { fmt.Printf("[e2e] "+f+"\n", a...) }
