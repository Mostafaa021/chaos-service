//go:build e2e

package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDeployment installs the whole tool in the local kind cluster with the Helm
// chart (design §23.1): web app, server and agents in pods, the database outside.
// It belongs to the cluster suite:
//
//	E2E_SUITE=cluster go test -tags e2e -timeout 60m -v -run TestDeployment ./test/e2e/
//
// A small proxy ends TLS in front of the web pod, as the Ingress of a real
// cluster does. So the address is https, with a host name.

const (
	deployNS   = "chaos-e2e" // not "chaos", where somebody may have it installed
	deployDB   = "chaos-deploy-e2e-db"
	deployHost = "chaos.example.com" // the test's own HTTP client knows where it is
	deployPort = "8096"
)

func helm(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("helm", append([]string{"--kube-context", kubeContext, "-n", deployNS}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm %v: %v\n%s\n%s", args, err, b, kubectl(t, "-n", deployNS, "get", "pods"))
	}
	return string(b)
}

// install is also how an upgrade works: helm keeps nothing of the values before.
// Call deployReady before the app is used again.
func install(t *testing.T, version string, set ...string) {
	t.Helper()
	args := []string{"upgrade", "--install", "chaos", filepath.Join(root, "deploy", "helm", "chaos"), "--wait", "--timeout", "5m",
		"-f", filepath.Join(root, "examples", "kubernetes", "deploy", "values.yaml"),
		"--set", "publicUrl=,ingress.enabled=true,host=" + deployHost + ",images.tag=" + version}
	for _, s := range set {
		args = append(args, "--set", s)
	}
	helm(t, args...)
}

func kubectlStdin(t *testing.T, stdin string, args ...string) {
	t.Helper()
	c := exec.Command("kubectl", append([]string{"--context", kubeContext, "-n", deployNS}, args...)...)
	c.Stdin = strings.NewReader(stdin)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("kubectl %s: %v\n%s", args[0], err, out)
	}
}

func deployPods(t *testing.T, part string) []string {
	t.Helper()
	return strings.Fields(kubectl(t, "-n", deployNS, "get", "pods", "-l", "app.kubernetes.io/component="+part, "-o", "jsonpath={.items[*].metadata.name}"))
}

func startDeployment(t *testing.T) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	secret := hex.EncodeToString(b)
	password, appPassword := "Aa1"+secret[:20], "Bb2"+secret[20:40]
	cleanup := func() {
		_ = exec.Command("helm", "--kube-context", kubeContext, "-n", deployNS, "uninstall", "chaos", "--ignore-not-found").Run()
		kubectl(t, "delete", "namespace", deployNS, "--ignore-not-found", "--timeout=180s")
		_ = exec.Command("docker", "rm", "-f", deployDB).Run()
	}
	cleanup() // left over from an interrupted run
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(kubectl(t, "-n", deployNS, "get", "pods"))
			for _, part := range []string{"server", "agent", "web"} {
				t.Log(kubectl(t, "-n", deployNS, "logs", "-l", "app.kubernetes.io/component="+part, "--tail", "40", "--prefix"))
			}
		}
		cleanup()
	})

	compose := filepath.Join(root, "examples", "server", "docker-compose.yml")
	must(sh(root, "docker", "compose", "-f", compose, "build", "server", "web"))
	load := []string{"load", "docker-image", "--name", "chaos"}
	for _, version := range []string{"e2e-1", "e2e-2"} { // the same program twice, to upgrade from one to the other
		for _, image := range []string{"chaos-service/chaosctl", "chaos-service/web"} {
			dockerCmd(t, "tag", image+":latest", image+":"+version)
			load = append(load, image+":"+version)
			defer exec.Command("docker", "rmi", image+":"+version).Run() //nolint:errcheck // only a name
		}
	}
	must(sh(root, "kind", load...))

	db := exec.Command("docker", "run", "-d", "--name", deployDB, "--network", "kind", "-e", "ACCEPT_EULA=Y", "-e", "MSSQL_PID=Developer",
		"-e", "MSSQL_MEMORY_LIMIT_MB=1536", "-e", "MSSQL_SA_PASSWORD", "mcr.microsoft.com/mssql/server:2022-latest")
	db.Env = append(db.Environ(), "MSSQL_SA_PASSWORD="+password)
	if out, err := db.CombinedOutput(); err != nil {
		t.Fatalf("database: %v\n%s", err, out)
	}
	databaseReady(t)
	setUpDatabase(t, "chaos-service/chaosctl:e2e-1", appPassword)

	kubectl(t, "create", "namespace", deployNS)
	manifest, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]string{"name": "chaos"},
		"stringData": map[string]string{
			"CHAOSCTL_SQLSERVER_DSN": "sqlserver://chaos_app:" + appPassword + "@" + deployDB + ":1433?database=chaos&encrypt=true&TrustServerCertificate=true",
			"CHAOS_AGENT_TOKEN":      secret}})
	kubectlStdin(t, string(manifest), "apply", "-f", "-")
	install(t, "e2e-1")
	for name, role := range map[string]string{"emil": "engineer", "anna": "admin"} {
		kubectlStdin(t, e2ePassword+"\n", "exec", "-i", "deploy/chaos-server", "--", "chaosctl", "user", "add", name, "--role", role)
	}

	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go func() { // it ends when its pod does, so again and again
		for ctx.Err() == nil {
			_ = exec.CommandContext(ctx, "kubectl", "--context", kubeContext, "-n", deployNS, "port-forward", "service/chaos-web", deployPort+":80").Run()
			time.Sleep(time.Second)
		}
	}()
	web, _ := url.Parse("http://127.0.0.1:" + deployPort)
	ingress := httptest.NewTLSServer(&httputil.ReverseProxy{FlushInterval: -1, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(web)
		r.Out.Host = r.In.Host
		r.SetXForwarded()
	}})
	t.Cleanup(ingress.Close)
	wasURL, wasClient := serverURL, serverClient
	t.Cleanup(func() { serverURL, serverClient = wasURL, wasClient })
	serverURL, serverClient = "https://"+deployHost, ingress.Client()
	deployReady(t)
}

// setUpDatabase does what deploy/README.md tells the database administrator:
// the server's own login may only read and write rows.
func setUpDatabase(t *testing.T, image, appPassword string) {
	t.Helper()
	script, err := exec.Command("docker", "run", "--rm", "--pull", "never", image, "storage", "setup", "--print-sql", "--provider", "sqlserver").Output()
	if err != nil {
		t.Fatalf("print the SQL: %v", err)
	}
	inDatabase(t, string(script)+`
CREATE LOGIN [chaos_app] WITH PASSWORD = '`+appPassword+`', DEFAULT_DATABASE = [chaos];
CREATE USER [chaos_app] FOR LOGIN [chaos_app];
GRANT SELECT, INSERT, UPDATE, DELETE ON SCHEMA::[chaos] TO [chaos_app];
GO
`)
}

// inDatabase runs SQL as the database administrator.
func inDatabase(t *testing.T, sql string) {
	t.Helper()
	c := exec.Command("docker", "exec", "-i", deployDB, "/bin/sh", "-c", `/opt/mssql-tools18/bin/sqlcmd -C -S localhost -U sa -P "$MSSQL_SA_PASSWORD" -d chaos -b`)
	c.Stdin = strings.NewReader(sql)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("in the database: %v\n%s", err, out)
	}
}

func databaseReady(t *testing.T) {
	t.Helper()
	waitUntil(t, 2*time.Minute, "the database is ready", func() bool {
		return exec.Command("docker", "exec", deployDB, "/bin/sh", "-c",
			`/opt/mssql-tools18/bin/sqlcmd -C -S localhost -U sa -P "$MSSQL_SA_PASSWORD" -b -Q "IF DB_ID('chaos') IS NULL CREATE DATABASE chaos"`).Run() == nil
	})
}

// deployReady: people can use it. The way into the cluster belongs to one web
// pod, so an old one must be gone first.
func deployReady(t *testing.T) {
	t.Helper()
	waitUntil(t, 2*time.Minute, "the old web and server pods are gone", func() bool {
		return len(deployPods(t, "web")) == 1 && len(deployPods(t, "server")) == 1
	})
	waitUntil(t, 2*time.Minute, "the app answers through web and server", func() bool {
		res, err := serverClient.Get(serverURL + "/api/me")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusUnauthorized
	})
}

// deployScenario ends the runs of a scenario that failed half-way, like
// serverScenario, and installs the version all scenarios start from.
func deployScenario(t *testing.T, name string, fn func(t *testing.T)) {
	scenario(t, name, func(t *testing.T) {
		t.Cleanup(func() { // runs before the invariant check of scenario
			if !t.Failed() {
				return
			}
			_ = exec.Command("docker", "start", deployDB).Run()
			databaseReady(t)
			install(t, "e2e-1")
			deployReady(t)
			e := signIn(t, "emil")
			var left []run
			e.call("GET", "/api/runs?state=unfinished", "", &left)
			for _, r := range left {
				e.call("POST", "/api/runs/"+r.RunID+"/abort", `{"reason":"the scenario failed"}`, nil)
			}
			waitUntil(t, 3*time.Minute, "no run is left", func() bool {
				e.call("GET", "/api/runs?state=unfinished", "", &left)
				return len(left) == 0
			})
		})
		fn(t)
	})
}

func TestDeployment(t *testing.T) {
	startCluster(t)
	startDeployment(t)
	assertClusterInvariants(t)

	// delayed starts a network delay and waits until it is active.
	delayed := func(t *testing.T, e *person) run {
		t.Helper()
		r := e.until(e.start(e.experiment(clusterExp("network-delay.yaml"), "duration: 40s", "duration: 5m")).RunID, "Observing")
		if o := objects(t); len(o) != 1 {
			t.Fatalf("one fault must be active, got %v", o)
		}
		return r
	}

	deployScenario(t, "D01 installed: https, no foreign site, every part reaches only what it needs", func(t *testing.T) {
		res, err := serverClient.Post(serverURL+"/api/login", "application/json", strings.NewReader(`{"name":"anna","password":"`+e2ePassword+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if c := res.Cookies(); len(c) != 1 || !c[0].Secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode {
			t.Fatalf("%s, cookies %v", res.Status, c)
		}
		e := signIn(t, "emil")
		foreign := e.call("POST", "/api/experiments/dry-run", `{}`, nil, "Origin", "https://evil.example.org")
		own := e.call("POST", "/api/experiments/dry-run", `{}`, nil, "Origin", serverURL)
		if foreign != http.StatusForbidden || own == http.StatusForbidden {
			t.Fatalf("from another site %d, from the app %d", foreign, own)
		}

		reach := func(url string) string {
			return strings.TrimSpace(kubectl(t, "-n", "mesh", "exec", "deploy/reviews", "--", "node", "-e",
				"fetch('"+url+"',{signal:AbortSignal.timeout(4000)}).then(r=>console.log(r.status),()=>console.log('no answer'))"))
		}
		if a, b := reach("http://chaos-server."+deployNS+":8080/readyz"), reach("http://chaos-web."+deployNS+"/healthz"); a != "no answer" || b != "200" {
			t.Fatalf("from a pod of the mesh: server %q, web %q", a, b)
		}
		can := func(want string, args ...string) {
			t.Helper()
			b, _ := exec.Command("kubectl", append([]string{"--context", kubeContext, "auth", "can-i", "--as", "system:serviceaccount:" + deployNS + ":chaos-agent"}, args...)...).Output()
			if got := strings.TrimSpace(string(b)); got != want {
				t.Errorf("may the agent %v? %q, want %q", args, got, want)
			}
		}
		can("yes", "create", "pods", "--subresource=eviction", "-n", "mesh")
		can("no", "delete", "pods", "-n", "mesh") // it would pass over a disruption budget
		can("yes", "create", "networkchaos.chaos-mesh.org", "-n", "payments")
		can("no", "create", "pods", "--subresource=eviction", "-n", "mesh-edge")
		can("no", "create", "pods", "--subresource=eviction", "-n", deployNS)
		can("no", "get", "secrets", "-n", deployNS)
		can("no", "get", "secrets", "-n", "mesh")
		// The command that deploy/README.md gives to administrators.
		if out := kubectl(t, "-n", deployNS, "exec", "deploy/chaos-server", "--", "chaosctl", "prune", "--older-than", "90d", "--dry-run"); !strings.Contains(out, "would remove 0 run(s)") {
			t.Errorf("prune: %s", out)
		}
	})

	deployScenario(t, "D02 pod kill, then a network delay with extra traffic, with the pod's own account → Passed, live view through every proxy", func(t *testing.T) {
		e := signIn(t, "emil")
		before := podsOf(t, "payment-service")
		r := e.until(e.start(e.experiment(clusterExp("payment-pod-kill.yaml"))).RunID, "Observing")
		gone := 0
		after := podsOf(t, "payment-service")
		for _, p := range before {
			if !slices.ContainsFunc(after, func(q kpod) bool { return q.UID == p.UID }) {
				gone++
			}
		}
		if gone != 1 {
			t.Fatalf("%d pods were killed, want 1", gone)
		}
		if ids, ended := e.events(r.RunID, "", 0); !ended || len(ids) < 5 {
			t.Fatalf("live view: %d events, ended %v", len(ids), ended)
		}
		e.end(r.RunID, "Passed", 0, "")
		assertClusterInvariants(t)

		r = e.until(e.start(e.experiment(clusterExp("mesh-payments-delay.yaml"),
			"  duration: ", "  load: { type: k6, params: { target: gateway, pattern: steady, rate: 30 } }\n  duration: ")).RunID, "Observing")
		if o := objects(t); len(o) != 1 {
			t.Fatalf("one fault must be active, got %v", o)
		}
		e.end(r.RunID, "Passed", 0, "")
		if tr := e.traffic(r.RunID); tr.Sent < 30*40*9/10 {
			t.Fatalf("k6 in the agent's pod: %+v", tr)
		}
	})

	deployScenario(t, "D03 opted in, but not in the chart's list → Error, nothing touched", func(t *testing.T) {
		install(t, "e2e-1", "agent.namespaces={payments}")
		defer func() { install(t, "e2e-1"); deployReady(t) }()
		deployReady(t)
		e := signIn(t, "emil")
		e.end(e.start(e.experiment(clusterExp("mesh-payments-delay.yaml"))).RunID, "Error", 3, "forbidden")
		noObjects(t)
	})

	deployScenario(t, "D04 server replaced during a run → nobody notices, the run goes on → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.until(e.start(e.experiment(clusterExp("network-delay.yaml"))).RunID, "Observing")
		old := deployPods(t, "server")[0]
		stop := make(chan struct{})
		bad := make(chan []string)
		go func() { // somebody who uses the app all the time
			var found []string
			n := 0
			for tick := time.NewTicker(100 * time.Millisecond); ; <-tick.C {
				select {
				case <-stop:
					bad <- append(found, fmt.Sprintf("of %d requests", n))
					return
				default:
				}
				req, _ := http.NewRequest("GET", serverURL+"/api/me", nil)
				req.AddCookie(&http.Cookie{Name: "chaos_session", Value: e.cookie})
				res, err := serverClient.Do(req)
				if n++; err != nil {
					found = append(found, err.Error())
					continue
				}
				res.Body.Close()
				if res.StatusCode != 200 {
					found = append(found, time.Now().Format("05.0 ")+res.Status)
				}
			}
		}()
		kubectl(t, "-n", deployNS, "rollout", "restart", "deploy/chaos-server")
		kubectl(t, "-n", deployNS, "rollout", "status", "deploy/chaos-server", "--timeout=120s")
		waitUntil(t, 2*time.Minute, "the old server is gone", func() bool { return !slices.Contains(deployPods(t, "server"), old) })
		close(stop)
		if found := <-bad; len(found) != 1 {
			t.Fatalf("bad answers during the change: %v", found)
		}
		if got := e.end(r.RunID, "Passed", 0, ""); got.Owner != r.Owner {
			t.Fatalf("agent %s, then %s", r.Owner, got.Owner)
		}
	})

	deployScenario(t, "D05 upgrade during a run → the agent undoes its fault first; the new version and setting count", func(t *testing.T) {
		e := signIn(t, "emil")
		r := delayed(t, e)
		install(t, "e2e-2", "config.environments.cluster.allowedFaults={kubernetes.pod-kill}")
		defer func() { install(t, "e2e-1"); deployReady(t) }()
		deployReady(t)
		e.end(r.RunID, "Inconclusive", 2, "the agent was stopped")
		noObjects(t)
		images := strings.Fields(kubectl(t, "-n", deployNS, "get", "deploy", "-o", "jsonpath={.items[*].spec.template.spec.containers[0].image}"))
		if len(images) != 3 || slices.ContainsFunc(images, func(i string) bool { return !strings.HasSuffix(i, ":e2e-2") }) {
			t.Fatalf("images: %v", images)
		}
		b, err := os.ReadFile(clusterExp("network-delay.yaml"))
		must(err)
		var p struct{ Code string }
		if code := e.call("POST", "/api/experiments", string(b), &p, "Content-Type", "application/yaml"); code != 403 || p.Code != "FAULT_NOT_ALLOWED" {
			t.Fatalf("a fault that is no longer allowed: %d %+v", code, p)
		}
	})

	deployScenario(t, "D06 agent killed hard during a run → its fault is undone", func(t *testing.T) {
		e := signIn(t, "emil")
		r := delayed(t, e)
		id := kubectl(t, "-n", deployNS, "get", "pod", r.Owner, "-o", "jsonpath={.status.containerStatuses[0].containerID}")
		if out, err := onNode("crictl", "stop", "--timeout", "0", strings.TrimPrefix(strings.TrimSpace(id), "containerd://")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		noObjects(t)
	})

	deployScenario(t, "D07 database away → no pod restarts, and it goes on by itself", func(t *testing.T) {
		restarts := func() string {
			return kubectl(t, "-n", deployNS, "get", "pods", "-l", "app.kubernetes.io/component=server", "-o", "jsonpath={.items[*].metadata.name} {.items[*].status.containerStatuses[0].restartCount}")
		}
		ready := func() string {
			return strings.TrimSpace(kubectl(t, "-n", deployNS, "get", "deploy", "chaos-server", "-o", "jsonpath={.status.readyReplicas}"))
		}
		before := restarts()
		dockerCmd(t, "stop", deployDB)
		waitUntil(t, time.Minute, "the server says that it is not ready", func() bool { return ready() == "" })
		time.Sleep(40 * time.Second) // longer than a liveness probe would wait
		dockerCmd(t, "start", deployDB)
		databaseReady(t)
		waitUntil(t, time.Minute, "the server is ready again", func() bool { return ready() == "1" })
		if after := restarts(); after != before {
			t.Fatalf("server before %q, after %q", before, after)
		}
		e := signIn(t, "emil")
		e.end(e.start(e.experiment(clusterExp("network-delay.yaml"))).RunID, "Passed", 0, "")
	})

	deployScenario(t, "D08 removed during a run, agents first → fault undone, nothing left; installed again → accounts and results are back", func(t *testing.T) {
		e := signIn(t, "emil")
		r := delayed(t, e)
		kubectl(t, "-n", deployNS, "scale", "deploy/chaos-agent", "--replicas=0")
		waitUntil(t, 2*time.Minute, "the agents are gone", func() bool { return len(deployPods(t, "agent")) == 0 })
		noObjects(t)
		e.end(r.RunID, "Inconclusive", 2, "the agent was stopped")
		helm(t, "uninstall", "chaos", "--wait")
		mine := "app.kubernetes.io/name=chaos,app.kubernetes.io/instance=chaos"
		if left := kubectl(t, "get", "deploy,svc,cm,sa,ingress,netpol,role,rolebinding,clusterrole,clusterrolebinding", "-A", "-l", mine, "-o", "name"); strings.TrimSpace(left) != "" && !strings.Contains(left, "No resources") {
			t.Fatalf("left: %s", left)
		}
		install(t, "e2e-1")
		deployReady(t)
		if got := signIn(t, "emil").get(r.RunID); got.Status != "Inconclusive" {
			t.Fatalf("%+v", got)
		}
	})

	deployScenario(t, "D12 a new version before its tables are set up → it says so, the old one goes on; after the set-up it starts", func(t *testing.T) {
		e := signIn(t, "emil")
		old := deployPods(t, "server")[0]
		// There is no newer version to install. So the tables say that they are
		// behind, by a version that begins with a new table: for an existing
		// column, SQL Server would complain about that before the missing right.
		inDatabase(t, "SELECT * INTO chaos.taken_away FROM chaos.schema_version WHERE version >= 8; DELETE FROM chaos.schema_version WHERE version >= 8;\nGO\n")
		back := sync.OnceFunc(func() {
			inDatabase(t, "INSERT INTO chaos.schema_version SELECT * FROM chaos.taken_away; DROP TABLE chaos.taken_away;\nGO\n")
		})
		defer back()
		kubectl(t, "-n", deployNS, "rollout", "restart", "deploy/chaos-server")
		waitUntil(t, 2*time.Minute, "the new server says what to do", func() bool {
			for _, p := range deployPods(t, "server") {
				if p == old {
					continue
				}
				if out, _ := exec.Command("kubectl", "--context", kubeContext, "-n", deployNS, "logs", p).Output(); strings.Contains(string(out), "An administrator must run `chaosctl storage setup` first") {
					return true
				}
			}
			return false
		})
		if e.call("GET", "/api/me", "", nil) != http.StatusOK || !slices.Contains(deployPods(t, "server"), old) {
			t.Fatal("the old server must go on")
		}
		e.end(e.start(e.experiment(clusterExp("payment-pod-kill.yaml"))).RunID, "Passed", 0, "")
		back()
		kubectl(t, "-n", deployNS, "rollout", "status", "deploy/chaos-server", "--timeout=180s")
		waitUntil(t, 2*time.Minute, "the old server is gone", func() bool { return !slices.Contains(deployPods(t, "server"), old) })
		deployReady(t)
		if code := e.call("GET", "/api/me", "", nil); code != http.StatusOK {
			t.Fatalf("from the new server: %d", code)
		}
	})

	testClusters(t)
}
