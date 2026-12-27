//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/toxiproxy"
)

// TestServer runs the chaos server scenarios (design §12) over HTTP against the
// packaged containers: web app, server, two agents and SQL Server, exactly as in
// examples/server, but as a project of their own with a throwaway database.
//
//	E2E_SUITE=server go test -tags e2e -timeout 40m -v ./test/e2e/
//
// SQL Server only: the server needs a shared queue, which file storage can't give.

const (
	serverProject = "chaos-server-e2e"
	serverPort    = "8098"
	webURL        = "http://localhost:" + webPort
	webPort       = "8097"
	e2ePassword   = "e2e only password"
)

var (
	serverURL    = "http://localhost:" + serverPort // TestDeployment has an address of its own
	serverClient = http.DefaultClient

	serverEnv   []string
	serverFiles = []string{"docker-compose.yml"} // of examples/server
	agentNames  = []string{"agent"}              // the services that run agents
)

func composeServer(stdin string, args ...string) (string, error) {
	all := []string{"compose", "-p", serverProject}
	for _, f := range serverFiles {
		if !filepath.IsAbs(f) {
			f = filepath.Join(root, "examples", "server", f)
		}
		all = append(all, "-f", f)
	}
	c := exec.Command("docker", append(all, args...)...)
	c.Env, c.Stdin = append(os.Environ(), serverEnv...), strings.NewReader(stdin)
	b, err := c.CombinedOutput()
	return string(b), err
}

func compose1(t *testing.T, args ...string) {
	t.Helper()
	if out, err := composeServer("", args...); err != nil {
		t.Fatalf("docker compose %v: %v\n%s", args, err, out)
	}
}

// startServer starts the stack; args say which services and how many agents.
func startServer(t *testing.T, args ...string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	secret := hex.EncodeToString(b)
	serverEnv = []string{"MSSQL_SA_PASSWORD=Aa1" + secret[:20], "CHAOS_AGENT_TOKEN=" + secret, "CHAOS_CLUSTER_AGENT_TOKEN=cluster-" + secret, "CHAOS_PORT=" + webPort, "CHAOS_API_PORT=" + serverPort,
		"CHAOS_MSTEAMS_WEBHOOK=" + teams.start(t)}
	_, _ = composeServer("", "down", "-v") // left over from an interrupted run
	compose1(t, append([]string{"up", "-d", "--build", "--wait"}, args...)...)
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := composeServer("", append([]string{"logs", "--no-color", "--tail", "60", "server", "web", "watchdog"}, agentNames...)...)
			t.Log(out)
		}
		if os.Getenv("E2E_KEEP") == "" {
			_, _ = composeServer("", "down", "-v")
		}
	})
	for name, role := range map[string]string{"vera": "viewer", "emil": "engineer", "anna": "admin"} {
		if out, err := composeServer(e2ePassword+"\n", "exec", "-T", "server", "chaosctl", "user", "add", name, "--role", role); err != nil {
			t.Fatalf("user add: %v\n%s", err, out)
		}
	}
}

func serverReady(t *testing.T) {
	t.Helper()
	waitUntil(t, time.Minute, "the server is ready", func() bool {
		res, err := http.Get(serverURL + "/readyz")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == 200
	})
}

// serverScenario also ends the runs of a scenario that failed half-way: they
// would keep their target locked and fail every scenario after it.
func serverScenario(t *testing.T, name string, fn func(t *testing.T)) {
	scenario(t, name, func(t *testing.T) {
		t.Cleanup(func() { // runs before the invariant check of scenario
			if !t.Failed() {
				return
			}
			_, _ = composeServer("", append([]string{"start", "server"}, agentNames...)...)
			serverReady(t)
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

type person struct {
	t      *testing.T
	cookie string
}

func signIn(t *testing.T, name string) *person {
	t.Helper()
	res, err := serverClient.Post(serverURL+"/api/login", "application/json", strings.NewReader(`{"name":"`+name+`","password":"`+e2ePassword+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("sign in as %s: %s", name, res.Status)
	}
	return &person{t: t, cookie: res.Cookies()[0].Value}
}

type run struct {
	RunID, Status, State, Reason, Owner string
	Schedule, RequestedBy, BuildURL     string
	ExitCode, QueuePosition             int
	StartedAt, FinishedAt               *time.Time
	ManualSteps                         []string
	Code, Detail                        string // of a problem
}

func (p *person) call(method, path, body string, out any, headers ...string) int {
	p.t.Helper()
	req, _ := http.NewRequest(method, serverURL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	req.AddCookie(&http.Cookie{Name: "chaos_session", Value: p.cookie})
	res, err := serverClient.Do(req)
	if err != nil {
		p.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if r, ok := out.(*run); ok && res.StatusCode >= 400 { // in an error, "status" is the HTTP number
		var problem struct{ Code, Detail string }
		if err := json.Unmarshal(b, &problem); err != nil {
			p.t.Fatalf("%s %s: %s %s", method, path, res.Status, b)
		}
		r.Code, r.Detail = problem.Code, problem.Detail
	} else if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			p.t.Fatalf("%s %s: %s %s", method, path, res.Status, b)
		}
	}
	return res.StatusCode
}

// experiment uploads one of examples/experiments, as a tester would with Import.
func (p *person) experiment(file string, change ...string) string {
	p.t.Helper()
	if !filepath.IsAbs(file) {
		file = exp(file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		p.t.Fatal(err)
	}
	var e struct{ ID, Detail string }
	if code := p.call("POST", "/api/experiments", strings.NewReplacer(change...).Replace(string(b)), &e, "Content-Type", "application/yaml"); code != 201 {
		p.t.Fatalf("import %s: %d %s", file, code, e.Detail)
	}
	return e.ID
}

func (p *person) tryStart(experiment, key string) (run, int) {
	p.t.Helper()
	var r run
	code := p.call("POST", "/api/runs", `{"experimentId":"`+experiment+`"}`, &r, "Idempotency-Key", key)
	return r, code
}

func (p *person) start(experiment string) run {
	p.t.Helper()
	r, code := p.tryStart(experiment, "")
	if code != 201 {
		p.t.Fatalf("start: %d %s %s", code, r.Code, r.Detail)
	}
	return r
}

func (p *person) get(id string) (r run) {
	p.t.Helper()
	if code := p.call("GET", "/api/runs/"+id, "", &r); code != 200 {
		p.t.Fatalf("get run %s: %d %s", id, code, r.Detail)
	}
	return r
}

func (p *person) until(id, status string) run {
	p.t.Helper()
	var r run
	waitUntil(p.t, 2*time.Minute, "run "+id+" is "+status, func() bool {
		if r = p.get(id); r.State == "Done" && r.Status != status {
			p.t.Fatalf("run ended %s instead of reaching %s: %s", r.Status, status, r.Reason)
		}
		return r.Status == status
	})
	return r
}

// end waits for the run and checks how it ended.
func (p *person) end(id, status string, exit int, reason string) run {
	p.t.Helper()
	var r run
	waitUntil(p.t, 4*time.Minute, "run "+id+" is done", func() bool { r = p.get(id); return r.State == "Done" })
	recordCommand([]string{"(server) run", id}, r.ExitCode, fmt.Sprintf("Run %s — %s (exit %d)\n  reason     : %s\n", id, r.Status, r.ExitCode, r.Reason))
	if r.Status != status || r.ExitCode != exit || !strings.Contains(r.Reason, reason) {
		p.t.Fatalf("run %s: %s (exit %d): %s\nwant %s (exit %d) with %q", id, r.Status, r.ExitCode, r.Reason, status, exit, reason)
	}
	return r
}

func dockerCmd(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v\n%s", args, err, b)
	}
	return string(b)
}

// events reads the live stream from after last; max > 0 cuts the connection early.
func (p *person) events(id, last string, max int) (ids []string, ended bool) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", serverURL+"/api/runs/"+id+"/events", nil)
	req.AddCookie(&http.Cookie{Name: "chaos_session", Value: p.cookie})
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	res, err := serverClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
			if ids = append(ids, v); len(ids) == max {
				return ids, false
			}
		}
		ended = ended || sc.Text() == "event: end"
	}
	return ids, ended
}

func TestServer(t *testing.T) {
	if os.Getenv("E2E_SUITE") != "server" {
		t.Skip("E2E_SUITE=server runs this")
	}
	startServer(t, "--scale", "agent=2")
	noToxics := func(t *testing.T) {
		t.Helper()
		if tx := chaosToxics(t); len(tx) != 0 {
			t.Fatalf("toxics left: %v", tx)
		}
	}
	faultOn := func(t *testing.T) {
		t.Helper()
		if len(chaosToxics(t)) != 1 {
			t.Fatalf("expected exactly this run's toxic, got %v", chaosToxics(t))
		}
	}

	serverScenario(t, "S01 container fault through an agent → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-inventory-stop.yaml"))
		e.until(r.RunID, "Observing")
		if n := running(t, "inventory"); n != 1 {
			t.Fatalf("%d inventory replicas running, want 1 stopped", n)
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "S02 critical dependency slow → Failed by abort rule", func(t *testing.T) {
		e := signIn(t, "emil")
		e.end(e.start(e.experiment("mesh-payments-latency.yaml")).RunID, "Failed", 1, "abort rule")
		noToxics(t)
	})

	serverScenario(t, "S03 dry run shows targets and values, injects nothing", func(t *testing.T) {
		e := signIn(t, "emil")
		var x struct{ Document json.RawMessage }
		e.call("GET", "/api/experiments/"+e.experiment("mesh-inventory-stop.yaml"), "", &x)
		var r run
		if code := e.call("POST", "/api/experiments/dry-run", `{"document":`+string(x.Document)+`}`, &r); code != 202 {
			t.Fatalf("%d %s", code, r.Detail)
		}
		e.end(r.RunID, "DryRun", 0, "nothing injected")
		var rep struct {
			Selection struct{ Selected []struct{ Name string } }
			Checks    map[string]map[string]struct{ Samples int }
		}
		e.call("GET", "/api/runs/"+r.RunID+"/report", "", &rep)
		if len(rep.Selection.Selected) != 1 || !strings.Contains(rep.Selection.Selected[0].Name, "inventory") || rep.Checks["precheck"]["gateway-error-rate"].Samples != 1 {
			t.Fatalf("%+v", rep)
		}
		if n := running(t, "inventory"); n != 2 {
			t.Fatalf("a dry run stopped a container: %d running", n)
		}
	})

	serverScenario(t, "S04 abort: waiting → Cancelled, observing → rolled back", func(t *testing.T) {
		e := signIn(t, "emil")
		first := e.start(e.experiment("mesh-reviews-latency.yaml"))
		e.until(first.RunID, "Observing")
		second := e.start(e.experiment("mesh-reviews-latency.yaml", "proxy: reviews", "proxy: notifications"))
		if s := e.get(second.RunID); s.Status != "Pending" || s.QueuePosition != 1 {
			t.Fatalf("the second run must wait for the first: %+v", s)
		}
		e.call("POST", "/api/runs/"+second.RunID+"/abort", `{"reason":"not needed"}`, nil)
		e.end(second.RunID, "Cancelled", 2, "aborted by emil: not needed")
		faultOn(t)
		e.call("POST", "/api/runs/"+first.RunID+"/abort", `{"reason":"wrong target"}`, nil)
		e.end(first.RunID, "Inconclusive", 2, "aborted by emil: wrong target")
		noToxics(t)
	})

	serverScenario(t, "S05 kill switch: rolls back, refuses new runs (also from the CLI), only an admin resets it", func(t *testing.T) {
		e, v, a := signIn(t, "emil"), signIn(t, "vera"), signIn(t, "anna")
		id := e.experiment("mesh-reviews-latency.yaml")
		r := e.start(id)
		e.until(r.RunID, "Observing")
		defer a.call("DELETE", "/api/killswitch", "", nil) // never carried over to the next scenario
		if code := v.call("POST", "/api/killswitch", `{"reason":"site is down"}`, nil); code != 202 {
			t.Fatalf("a viewer must be able to stop everything: %d", code)
		}
		if code := a.call("DELETE", "/api/killswitch", "", nil); code != 409 {
			t.Fatalf("reset during the rollback = %d, want 409", code)
		}
		e.end(r.RunID, "Inconclusive", 2, "kill switch pressed by vera: site is down")
		noToxics(t)
		if p, code := e.tryStart(id, ""); code != 423 || p.Code != "KILL_SWITCH_ACTIVE" {
			t.Fatalf("start = %d %+v", code, p)
		}
		b, _ := os.ReadFile(exp("mesh-reviews-latency.yaml"))
		out, err := composeServer(string(b), "exec", "-T", "server", "chaosctl", "--state-dir", "/tmp/x", "run", "/dev/stdin")
		if err == nil || !strings.Contains(out, "KILL_SWITCH_ACTIVE") {
			t.Fatalf("the CLI on the same storage must refuse too: %v\n%s", err, out)
		}
		if code := e.call("DELETE", "/api/killswitch", "", nil); code != 403 {
			t.Fatalf("reset by an engineer = %d", code)
		}
		if code := a.call("DELETE", "/api/killswitch", "", nil); code != 200 {
			t.Fatalf("reset by an admin = %d", code)
		}
	})

	serverScenario(t, "S06 agent killed mid-fault → the other agent rolls back", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 5m"))
		dead := e.until(r.RunID, "Observing").Owner
		dockerCmd(t, "kill", dead)
		defer dockerCmd(t, "start", dead)
		faultOn(t) // nobody undid it yet
		got := e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		if got.Owner == dead {
			t.Fatal("the dead agent can't have recovered its own run")
		}
		noToxics(t)
	})

	serverScenario(t, "S07 agent frozen, run taken over → it wakes up and changes nothing", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 5m"))
		frozen := e.until(r.RunID, "Observing").Owner
		dockerCmd(t, "pause", frozen)
		thawed := false
		defer func() {
			if !thawed {
				dockerCmd(t, "unpause", frozen)
			}
		}()
		before := e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		// The target is free again: a newer run now has its own fault there.
		next := e.start(e.experiment("mesh-reviews-latency.yaml"))
		e.until(next.RunID, "Observing")
		dockerCmd(t, "unpause", frozen)
		thawed = true
		waitUntil(t, 30*time.Second, "the old agent was told its lease is gone", func() bool {
			return strings.Contains(dockerCmd(t, "logs", "--since", "2m", frozen), "another agent took over this run")
		})
		time.Sleep(3 * time.Second)
		if after := e.get(r.RunID); after.Reason != before.Reason || after.Owner != before.Owner || !after.FinishedAt.Equal(*before.FinishedAt) {
			t.Fatalf("the old agent changed the result: %+v → %+v", before, after)
		}
		faultOn(t)
		e.end(next.RunID, "Passed", 0, "")
	})

	serverScenario(t, "S08 server restarted mid-run → the run is not affected", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-reviews-latency.yaml"))
		e.until(r.RunID, "Observing")
		compose1(t, "restart", "server")
		serverReady(t)
		e.end(r.RunID, "Passed", 0, "") // also: the session survived
	})

	serverScenario(t, "S09 server gone mid-run → the agent rolls back alone, the run is closed later", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 5m"))
		e.until(r.RunID, "Observing")
		compose1(t, "stop", "server")
		waitUntil(t, 90*time.Second, "the agent removed its toxic by itself", func() bool { return len(chaosToxics(t)) == 0 })
		compose1(t, "start", "server")
		serverReady(t)
		e.end(r.RunID, "Inconclusive", 2, "")
	})

	serverScenario(t, "S10 agent stopped politely → rolls back and reports before it exits", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-reviews-latency.yaml"))
		owner := e.until(r.RunID, "Observing").Owner
		dockerCmd(t, "stop", "-t", "120", owner)
		defer dockerCmd(t, "start", owner)
		if got := e.get(r.RunID); got.State != "Done" || got.ExitCode != 2 {
			t.Fatalf("the run must be closed when the agent is gone: %+v", got)
		}
		noToxics(t)
		e.end(r.RunID, "Inconclusive", 2, "the agent was stopped")
	})

	serverScenario(t, "S11 same key → one run; same target → 409; other target → waits its turn", func(t *testing.T) {
		e := signIn(t, "emil")
		reviews := e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s")
		r1, code := e.tryStart(reviews, "key-1")
		if code != 201 {
			t.Fatal(code, r1.Detail)
		}
		if again, code := e.tryStart(reviews, "key-1"); code != 200 || again.RunID != r1.RunID {
			t.Fatalf("%d %+v", code, again)
		}
		if busy, code := e.tryStart(reviews, "key-2"); code != 409 || busy.Code != "TARGET_BUSY" {
			t.Fatalf("%d %+v", code, busy)
		}
		// A mild delay: a second on notifications exceeds the timeouts of its callers, and
		// the errors reach the gateway. This run only has to wait its turn and pass.
		r2 := e.start(e.experiment("mesh-reviews-latency.yaml", "proxy: reviews", "proxy: notifications",
			"latencyMs: 1000, jitterMs: 100", "latencyMs: 50, jitterMs: 10", "duration: 45s", "duration: 20s"))
		a, b := e.end(r1.RunID, "Passed", 0, ""), e.end(r2.RunID, "Passed", 0, "")
		if b.StartedAt.Before(*a.FinishedAt) {
			t.Fatalf("the runs overlapped: %s, %s", a.FinishedAt, b.StartedAt)
		}
	})

	serverScenario(t, "S12 no session 401, viewer 403, wrong agent token 401, other site 403", func(t *testing.T) {
		v, e := signIn(t, "vera"), signIn(t, "emil")
		if _, code := (&person{t: t}).tryStart("x", ""); code != 401 {
			t.Fatalf("no session = %d", code)
		}
		if _, code := v.tryStart(e.experiment("mesh-reviews-latency.yaml"), ""); code != 403 {
			t.Fatalf("viewer = %d", code)
		}
		if code := e.call("POST", "/api/killswitch", `{"reason":"x"}`, nil, "Origin", "http://evil.example.com"); code != 403 {
			t.Fatalf("other site = %d", code)
		}
		req, _ := http.NewRequest("POST", serverURL+"/agent/claim", bytes.NewReader([]byte(`{"name":"x","kind":"run"}`)))
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("0", 64))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("wrong agent token = %d", res.StatusCode)
		}
	})

	serverScenario(t, "S13 live events: cut and resumed without a gap or a duplicate", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s"))
		a, _ := e.events(r.RunID, "", 6)
		time.Sleep(5 * time.Second) // events go on while nobody watches
		b, ended := e.events(r.RunID, a[len(a)-1], 0)
		if !ended {
			t.Fatal("the stream did not announce the end")
		}
		for i, id := range append(a, b...) {
			if id != fmt.Sprint(i+1) {
				t.Fatalf("event %d has number %s: %v | %v", i+1, id, a, b)
			}
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "S14 rollback impossible → needs attention, target stays locked, retry cleans up", func(t *testing.T) {
		e := signIn(t, "emil")
		id := e.experiment("mesh-reviews-latency.yaml")
		r := e.start(id)
		e.until(r.RunID, "Observing")
		ctx := context.Background()
		must(engine.Stop(ctx, project+"-toxiproxy-1", 5))
		up := false
		defer func() {
			if !up {
				_ = engine.Start(ctx, project+"-toxiproxy-1")
			}
		}()
		e.end(r.RunID, "NeedsManualIntervention", 4, "")
		if got := e.get(r.RunID); len(got.ManualSteps) == 0 {
			t.Fatal("a person must be told how to undo the fault by hand")
		}
		var list []run
		if e.call("GET", "/api/runs?state=attention", "", &list); len(list) != 1 || list[0].RunID != r.RunID {
			t.Fatalf("%+v", list)
		}
		if p, code := e.tryStart(id, ""); code != 409 {
			t.Fatalf("the target must stay locked: %d %+v", code, p)
		}
		must(engine.Start(ctx, project+"-toxiproxy-1"))
		up = true
		waitUntil(t, time.Minute, "toxiproxy answers", func() bool { _, err := toxiproxy.ListChaosToxics(ctx, toxiURL); return err == nil })
		if code := e.call("POST", "/api/runs/"+r.RunID+"/retry-rollback", "", nil); code != 202 {
			t.Fatalf("retry = %d", code)
		}
		e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		noToxics(t)
		if e.call("GET", "/api/runs?state=attention", "", &list); len(list) != 0 {
			t.Fatalf("%+v", list)
		}
	})

	// The mesh has 30 requests per second of its own. Everything above that is ours,
	// counted by the gateway and not by k6.
	const usual = 30.0
	arrives := func(t *testing.T, d time.Duration) float64 {
		t.Helper()
		from, start := gatewayRequests(t), time.Now()
		time.Sleep(d)
		return (gatewayRequests(t)-from)/time.Since(start).Seconds() - usual
	}
	near := func(t *testing.T, what string, got, want, off float64) {
		t.Helper()
		t.Logf("%s: %.0f extra requests per second", what, got)
		if got < want-off || got > want+off {
			t.Fatalf("%s: %.0f extra requests per second arrive, want %.0f", what, got, want)
		}
	}
	trafficGone := func(t *testing.T) {
		t.Helper()
		near(t, "afterwards", arrives(t, 4*time.Second), 0, 12)
	}

	serverScenario(t, "S16 steady traffic from before the fault until recovery, measured at the gateway → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-traffic-steady.yaml"))
		e.until(r.RunID, "Observing")
		faultOn(t)
		near(t, "during the fault", arrives(t, 10*time.Second), 60, 10)
		e.end(r.RunID, "Passed", 0, "")
		trafficGone(t)
		if tr := e.traffic(r.RunID); tr.Sent < 60*40 || tr.Failed > tr.Sent/50 || tr.Dropped > tr.Sent/100 || tr.AverageMs <= 0 {
			t.Fatalf("report: %+v", tr)
		}
	})

	serverScenario(t, "S17 traffic that grows only while the fault is active → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-traffic-ramp.yaml"))
		e.until(r.RunID, "Observing")
		early := arrives(t, 6*time.Second) // 20 → about 30
		time.Sleep(24 * time.Second)
		late := arrives(t, 6*time.Second) // about 75 → 90
		near(t, "at the start of the fault", early, 27, 13)
		near(t, "near its end", late, 82, 15)
		e.end(r.RunID, "Passed", 0, "")
		trafficGone(t)
	})

	serverScenario(t, "S18 critical dependency slow just when a rush arrives → Failed, the rush ends with the fault", func(t *testing.T) {
		e := signIn(t, "emil")
		// The abort rule would end it before the rush: here the limits only judge.
		r := e.start(e.experiment("mesh-traffic-spike.yaml", "duration: 90s", "duration: 60s", "peakFor: 60s", "peakFor: 40s", "max: 0.05, for: 10s", "max: 0.99, for: 10s"))
		e.until(r.RunID, "Observing")
		near(t, "before the rush", arrives(t, 8*time.Second), 20, 12)
		time.Sleep(17 * time.Second)
		if v := arrives(t, 8*time.Second); v < 50 {
			t.Fatalf("only %.0f extra requests per second in the rush", v)
		}
		waitUntil(t, 90*time.Second, "recovery is being checked", func() bool { s := e.get(r.RunID).Status; return s == "Verifying" || s == "Failed" })
		noToxics(t)
		near(t, "during recovery", arrives(t, 6*time.Second), 20, 15)
		e.end(r.RunID, "Failed", 1, "")
		trafficGone(t)
	})

	serverScenario(t, "S19 the limit is set in the app: refused above it, counts at once, only for admins", func(t *testing.T) {
		e, a := signIn(t, "emil"), signIn(t, "anna")
		type limit struct {
			Limit, HardLimit, Version, Previous int
			UpdatedBy                           string
			Targets                             []string
		}
		now := func() limit {
			var x struct {
				Environments []struct {
					Name    string
					Traffic *limit
				}
			}
			e.call("GET", "/api/environments", "", &x)
			for _, env := range x.Environments {
				if env.Name == "mesh" {
					return *env.Traffic
				}
			}
			t.Fatal("no environment mesh")
			return limit{}
		}
		first := now()
		set := func(p *person, limit, version int) int {
			return p.call("PUT", "/api/environments/mesh/traffic-limit", fmt.Sprintf(`{"limit":%d,"version":%d}`, limit, version), nil)
		}
		defer func() { set(a, first.Limit, now().Version) }()
		file, err := os.ReadFile(exp("mesh-traffic-steady.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		try := func(change ...string) (int, string) {
			var p struct{ Code, Detail string }
			code := e.call("POST", "/api/experiments", strings.NewReplacer(change...).Replace(string(file)), &p, "Content-Type", "application/yaml")
			return code, p.Code + " " + p.Detail
		}
		if first.Limit != 125 || first.HardLimit != 1000 || strings.Join(first.Targets, ",") != "gateway" {
			t.Fatalf("%+v", first)
		}
		if code, p := try("rate: 60", "rate: 150"); code != 422 || !strings.Contains(p, "exceed the limit of 125") {
			t.Fatalf("%d %s", code, p)
		}
		if code, p := try("target: gateway", "target: orders"); code != 422 || !strings.Contains(p, "INVALID_PARAMS") || strings.Contains(p, "http") {
			t.Fatalf("%d %s", code, p)
		}
		if code := set(e, 150, first.Version); code != 403 {
			t.Fatalf("an engineer changed the limit: %d", code)
		}
		if code := set(a, 1001, first.Version); code != 422 {
			t.Fatalf("above the hard limit: %d", code)
		}
		if code := set(a, 150, first.Version); code != 200 {
			t.Fatalf("an admin can't change it: %d", code)
		}
		if code := set(a, 90, first.Version); code != 409 {
			t.Fatalf("a change nobody saw was overwritten: %d", code)
		}
		if l := now(); l.Limit != 150 || l.Previous != first.Limit || l.UpdatedBy != "anna" {
			t.Fatalf("%+v", l)
		}
		// Allowed now. Lowered while it waits for its turn, it is refused by the agent's claim.
		busy := e.start(e.experiment("mesh-reviews-latency.yaml", "proxy: reviews", "proxy: notifications",
			"latencyMs: 1000, jitterMs: 100", "latencyMs: 50, jitterMs: 10", "duration: 45s", "duration: 20s"))
		e.until(busy.RunID, "Observing")
		waiting := e.start(e.experiment("mesh-traffic-steady.yaml", "rate: 60", "rate: 150"))
		if code := set(a, 0, now().Version); code != 200 {
			t.Fatal(code)
		}
		e.end(busy.RunID, "Passed", 0, "")
		e.end(waiting.RunID, "Rejected", 2, "switched off")
		trafficGone(t)
	})

	serverScenario(t, "S20 k6 killed mid-run → rolled back, Inconclusive and not Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-traffic-steady.yaml", "duration: 40s", "duration: 5m"))
		owner := e.until(r.RunID, "Observing").Owner
		if env := dockerCmd(t, "exec", owner, "sh", "-c", "tr '\\0' '\\n' < /proc/$(pidof k6)/environ"); strings.Contains(env, "TOKEN") {
			t.Fatal("k6 got the agent's token")
		}
		dockerCmd(t, "exec", owner, "pkill", "-9", "k6")
		e.end(r.RunID, "Inconclusive", 2, "extra traffic ended")
		noToxics(t)
		trafficGone(t)
	})

	serverScenario(t, "S21 abort, or the agent killed → the traffic stops within seconds", func(t *testing.T) {
		e := signIn(t, "emil")
		id := e.experiment("mesh-traffic-steady.yaml", "duration: 40s", "duration: 5m")
		r := e.start(id)
		e.until(r.RunID, "Observing")
		near(t, "before the abort", arrives(t, 5*time.Second), 60, 15)
		e.call("POST", "/api/runs/"+r.RunID+"/abort", `{"reason":"enough"}`, nil)
		time.Sleep(5 * time.Second)
		trafficGone(t)
		e.end(r.RunID, "Inconclusive", 2, "aborted by emil: enough")

		r = e.start(id)
		dead := e.until(r.RunID, "Observing").Owner
		near(t, "before the kill", arrives(t, 5*time.Second), 60, 15)
		dockerCmd(t, "kill", dead)
		defer dockerCmd(t, "start", dead)
		time.Sleep(time.Second)
		trafficGone(t) // long before the other agent takes over
		faultOn(t)
		e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		noToxics(t)
	})

	serverScenario(t, "S22 how much traffic: grows step by step, stops at the step that breaks → Measured", func(t *testing.T) {
		e := signIn(t, "emil")
		if r := e.dryRun(searchDoc("mesh", 25, 25, 100, 0)); r.Status != "DryRun" || !strings.Contains(r.Reason, "no traffic sent") {
			t.Fatalf("%+v", r)
		}
		r := e.start(e.experiment(searchFile(t, "mesh", 25, 25, 100, 0)))
		e.until(r.RunID, "Observing")
		time.Sleep(10 * time.Second)
		near(t, "in the first step", arrives(t, 8*time.Second), 25, 8)
		time.Sleep(32 * time.Second)
		near(t, "in the second step", arrives(t, 8*time.Second), 50, 10)
		e.end(r.RunID, "Measured", 0, "holds 50 extra requests/s, breaks at 75")
		trafficGone(t)
		l := e.limit(r.RunID)
		if l.Held != 50 || l.BrokeAt != 75 || len(l.Steps) != 3 {
			t.Fatalf("%+v", l)
		}
		near(t, "the first step in the report", l.Steps[0].Sent, 25, 2)
		near(t, "the second step in the report", l.Steps[1].Sent, 50, 3)
	})

	serverScenario(t, "S23 how much traffic with a goal: held → Passed, broken → Failed; above the limit → refused", func(t *testing.T) {
		e := signIn(t, "emil")
		r := e.start(e.experiment(searchFile(t, "mesh", 25, 25, 50, 50)))
		e.end(r.RunID, "Passed", 0, "limit not reached (goal: 50)")
		trafficGone(t)
		r = e.start(e.experiment(searchFile(t, "mesh", 75, 25, 100, 100)))
		e.end(r.RunID, "Failed", 1, "holds less than 75 extra requests/s")
		trafficGone(t)
		var p struct{ Code, Detail string }
		if code := e.call("POST", "/api/experiments", searchDoc("mesh", 25, 25, 150, 0), &p, "Content-Type", "application/yaml"); code != 422 || !strings.Contains(p.Detail, "exceed the limit of 125") {
			t.Fatalf("%d %+v", code, p)
		}
	})

	serverScenario(t, "S24 how much traffic: abort, k6 killed or the agent killed → traffic gone within seconds, no verdict", func(t *testing.T) {
		e := signIn(t, "emil")
		id := e.experiment(searchFile(t, "mesh", 30, 20, 50, 0))
		r := e.start(id)
		e.until(r.RunID, "Observing")
		time.Sleep(45 * time.Second) // in the second step
		e.call("POST", "/api/runs/"+r.RunID+"/abort", `{"reason":"enough"}`, nil)
		time.Sleep(5 * time.Second)
		trafficGone(t)
		if r := e.end(r.RunID, "Inconclusive", 2, "aborted by emil: enough"); !strings.Contains(r.Reason, "holds at least 30") {
			t.Fatal(r.Reason)
		}

		r = e.start(id)
		dockerCmd(t, "exec", e.until(r.RunID, "Observing").Owner, "pkill", "-9", "k6")
		e.end(r.RunID, "Inconclusive", 2, "extra traffic ended")
		trafficGone(t)

		r = e.start(id)
		dead := e.until(r.RunID, "Observing").Owner
		near(t, "before the kill", func() float64 { time.Sleep(5 * time.Second); return arrives(t, 5*time.Second) }(), 30, 10)
		dockerCmd(t, "kill", dead)
		defer dockerCmd(t, "start", dead)
		time.Sleep(time.Second)
		trafficGone(t)
		e.end(r.RunID, "Inconclusive", 2, "by agent")
	})

	// The browser tests in web/e2e, through the web container like a tester.
	serverScenario(t, "S15 the web app in a real browser", func(t *testing.T) {
		browserTests(t, "app.spec.ts")
		noToxics(t)
	})

	serverScenario(t, "S25 the only agents killed during a slow connection → the watchdog removes it, the agent back closes the run", func(t *testing.T) {
		onlyOurWatchdog(t)
		e := signIn(t, "emil")
		id := e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s")
		r := e.start(id)
		e.until(r.RunID, "Observing")
		began := time.Now()
		compose1(t, "kill", "agent")
		time.Sleep(40 * time.Second) // well after the planned end, before the end time
		faultOn(t)
		waitUntil(t, 2*time.Minute, "the watchdog removed the toxic", func() bool { return len(chaosToxics(t)) == 0 })
		t.Logf("removed %s after the fault was seen", time.Since(began).Round(time.Second))
		if ids := removedRuns(watchdogLog(t)); !slices.Contains(ids, r.RunID) {
			t.Fatalf("the watchdog's log must name run %s, it has %v", r.RunID, ids)
		}
		compose1(t, "start", "agent")
		e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		e.end(e.start(id).RunID, "Passed", 0, "") // the target is free again
	})

	serverScenario(t, "S26 server, database and agents gone during a paused container → the watchdog wakes it up", func(t *testing.T) {
		onlyOurWatchdog(t)
		e := signIn(t, "emil")
		r := e.start(e.experiment("mesh-inventory-stop.yaml", "duration: 45s", "duration: 20s", "mode: stop", "mode: pause"))
		e.until(r.RunID, "Observing")
		compose1(t, "kill", "agent", "server", "sqlserver")
		if n := running(t, "inventory"); n != 1 {
			t.Fatalf("%d inventory replicas running, want 1 paused", n)
		}
		waitUntil(t, 3*time.Minute, "both inventory replicas run again", func() bool { return running(t, "inventory") == 2 })
		log := watchdogLog(t)
		if ids := removedRuns(log); !slices.Contains(ids, r.RunID) {
			t.Fatalf("the watchdog's log must name run %s, it has %v", r.RunID, ids)
		}
		teams.wait(t, "Forgotten fault removed", r.RunID) // although nobody else is left to tell
		compose1(t, "up", "-d", "--wait", "--no-recreate", "--scale", "agent=2")
		serverReady(t)
		e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")

		// Whoever could undo its own fault did so before the watchdog.
		for _, id := range removedRuns(log) {
			if got := e.get(id); got.Status != "Inconclusive" {
				t.Errorf("the watchdog touched run %s, which ended %s", id, got.Status)
			}
		}
	})

	serverScenario(t, "S27 another team's service: nothing happens until that team approves → Passed", func(t *testing.T) {
		e, n, a := teamed(t, "reviews")
		id := e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s")
		r := e.waiting(id)
		// Others go first, although they started later.
		e.end(e.start(e.experiment("mesh-inventory-stop.yaml", "duration: 45s", "duration: 20s")).RunID, "Passed", 0, "")
		noToxics(t)
		if got := e.get(r.RunID); got.Status != "WaitingApproval" || got.StartedAt != nil {
			t.Fatalf("%+v", got)
		}
		if p, code := e.answer(r.RunID, true, ""); code != 403 {
			t.Fatalf("the requester answered: %d %+v", code, p)
		}
		b, _ := os.ReadFile(exp("mesh-reviews-latency.yaml"))
		out, err := composeServer(string(b), "exec", "-T", "server", "chaosctl", "--state-dir", "/tmp/x", "run", "/dev/stdin")
		if err == nil || !strings.Contains(out, "NEEDS_APPROVAL: team Money must approve this first") {
			t.Fatalf("the CLI must not be the way around: %v\n%s", err, out)
		}
		if got, code := n.answer(r.RunID, true, "go"); code != 200 {
			t.Fatalf("approve: %d %+v", code, got)
		}
		e.until(r.RunID, "Observing")
		faultOn(t)
		e.end(r.RunID, "Passed", 0, "")
		noToxics(t)

		own := n.start(n.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s"))
		if own.Status != "Pending" {
			t.Fatalf("the own service needs no approval: %+v", own)
		}
		n.end(own.RunID, "Passed", 0, "")
		// Nobody is left out: a target that belongs to nobody known goes to an administrator.
		r = e.waiting(e.experiment("mesh-inventory-stop.yaml", ", com.docker.compose.service: inventory", ""))
		var p struct{ Code string }
		if code := n.call("POST", "/api/runs/"+r.RunID+"/approval", `{"team":"","approved":true}`, &p); code != 403 {
			t.Fatalf("an engineer answered for the administrators: %d", code)
		}
		if code := a.call("POST", "/api/runs/"+r.RunID+"/approval", `{"team":"","approved":false,"reason":"too wide"}`, nil); code != 200 {
			t.Fatalf("decline: %d", code)
		}
		e.end(r.RunID, "Cancelled", 2, "declined by anna for the administrators: too wide")
	})

	serverScenario(t, "S28 no approval, no fault: declined, cancelled, stopped, owner changed; a restart forgets nothing", func(t *testing.T) {
		e, n, a := teamed(t, "reviews", "inventory")
		stop, slow := e.experiment("mesh-inventory-stop.yaml"), e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s")

		r := e.waiting(stop)
		if p, code := n.answer(r.RunID, false, " "); code != 422 || p.Code != "REASON_REQUIRED" {
			t.Fatalf("%d %+v", code, p)
		}
		n.answer(r.RunID, false, "release today")
		e.end(r.RunID, "Cancelled", 2, "declined by nora for team Money: release today")

		r = e.waiting(stop)
		e.call("POST", "/api/runs/"+r.RunID+"/abort", `{"reason":"not needed"}`, nil)
		e.end(r.RunID, "Cancelled", 2, "aborted by emil: not needed")
		if _, code := n.answer(r.RunID, true, ""); code != 409 {
			t.Fatalf("approved a cancelled run: %d", code)
		}

		r = e.waiting(stop)
		defer a.call("DELETE", "/api/killswitch", "", nil)
		a.call("POST", "/api/killswitch", `{"reason":"site is down"}`, nil)
		e.end(r.RunID, "Cancelled", 2, "kill switch pressed by anna: site is down")
		if code := a.call("DELETE", "/api/killswitch", "", nil); code != 200 {
			t.Fatalf("reset = %d", code)
		}

		// Approved while another run is busy, and the service changes hands before its turn.
		busy := n.start(n.experiment("mesh-inventory-stop.yaml", "duration: 45s", "duration: 20s"))
		r = e.waiting(slow)
		if got, code := n.answer(r.RunID, true, ""); code != 200 || got.Status != "Pending" {
			t.Fatalf("%d %+v", code, got)
		}
		a.call("POST", "/api/teams", `{"name":"Shop"}`, nil)
		a.owner("reviews", "Money", "Shop")
		e.end(busy.RunID, "Passed", 0, "")
		e.end(r.RunID, "Rejected", 2, "NEEDS_APPROVAL: team Shop must approve this now")
		a.owner("reviews", "Shop", "Money")

		r = e.waiting(slow)
		compose1(t, "restart", "server")
		serverReady(t)
		if got, code := n.answer(r.RunID, true, ""); code != 200 {
			t.Fatalf("approve after a restart: %d %+v", code, got)
		}
		e.end(r.RunID, "Passed", 0, "")
		noToxics(t)
		if n := running(t, "inventory"); n != 2 {
			t.Fatalf("%d inventory replicas running", n)
		}
	})

	serverScenario(t, "S29 time window: closed → refused, with the next opening; a run that waited until it closed → Rejected; open → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		id := e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s")
		compose1(t, append([]string{"stop"}, agentNames...)...)
		waited := e.start(id) // nobody takes it while the server has no windows yet

		in3days := time.Now().UTC().AddDate(0, 0, 3)
		serverWindow(t, strings.ToLower(in3days.Format("Mon")), "08:00", "18:00")
		compose1(t, append([]string{"start"}, agentNames...)...)
		opens := "It can start from " + in3days.Format("Mon 2 Jan") + ", 08:00 (UTC)"
		e.end(waited.RunID, "Rejected", 2, opens)

		if r, code := e.tryStart(id, ""); code != 409 || r.Code != "OUTSIDE_WINDOW" || !strings.Contains(r.Detail, opens) {
			t.Fatalf("%d %+v", code, r)
		}
		var x struct{ Document json.RawMessage }
		e.call("GET", "/api/experiments/"+id, "", &x)
		if r := e.dryRun(string(x.Document)); r.Status != "DryRun" {
			t.Fatalf("a dry run breaks nothing, so it is always allowed: %+v", r)
		}
		noToxics(t)

		serverWindow(t, "mon, tue, wed, thu, fri, sat, sun", "00:00", "24:00")
		e.end(e.start(id).RunID, "Passed", 0, "")
	})

	serverScenario(t, "S30 messages: approval, weakness and stop everything arrive once; Teams down → they come later; a good run → silence", func(t *testing.T) {
		e, n, a := teamed(t, "reviews")
		asked := e.waiting(e.experiment("mesh-reviews-latency.yaml"))
		if m := teams.wait(t, asked.RunID); !strings.Contains(m, "Approval needed") || !strings.Contains(m, "team Money has approved it") || !strings.Contains(m, webURL+"/runs/"+asked.RunID) {
			t.Fatal(m)
		}
		n.answer(asked.RunID, false, "not today")
		good := n.start(n.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 20s"))
		n.end(good.RunID, "Passed", 0, "")

		teams.setDown(true)
		t.Cleanup(func() { teams.setDown(false) })
		weak := e.start(e.experiment("mesh-payments-latency.yaml"))
		e.end(weak.RunID, "Failed", 1, "abort rule") // Teams holds nothing back
		waitUntil(t, 30*time.Second, "a try while Teams is down", teams.refusedSome)
		compose1(t, "restart", "server")
		serverReady(t)
		teams.setDown(false)
		if m := teams.wait(t, weak.RunID); !strings.Contains(m, "Weakness found") || !strings.Contains(m, "abort rule") {
			t.Fatal(m)
		}

		defer a.call("DELETE", "/api/killswitch", "", nil)
		a.call("POST", "/api/killswitch", `{"reason":"wrong database"}`, nil)
		if m := teams.wait(t, "wrong database"); !strings.Contains(m, "Everything was stopped") || !strings.Contains(m, "anna pressed") {
			t.Fatal(m)
		}
		if code := a.call("DELETE", "/api/killswitch", "", nil); code != 200 {
			t.Fatalf("reset = %d", code)
		}

		if out, err := composeServer("", "exec", "-T", "server", "chaosctl", "notify", "test"); err != nil || !strings.Contains(out, "sent") {
			t.Fatalf("%v %s", err, out)
		}
		teams.wait(t, "Test message from Chaos")
		time.Sleep(12 * time.Second) // two more looks
		for id, want := range map[string]int{asked.RunID: 1, weak.RunID: 1, good.RunID: 0} {
			if got := teams.with(id); len(got) != want {
				t.Errorf("run %s: %d messages, want %d: %q", id, len(got), want, got)
			}
		}
		if out, _ := composeServer("", "logs", "--no-color", "server", "watchdog"); strings.Contains(out, "/workflows/e2e") {
			t.Error("the address of the channel is in a log")
		}
	})

	serverScenario(t, "S31 an old run is found by what people remember, and a viewer sees who did what", func(t *testing.T) {
		e, v := signIn(t, "emil"), signIn(t, "vera")
		id := e.experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: find-me-again")
		first := e.start(id)
		e.until(first.RunID, "Observing")
		second := e.start(e.experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: find-me-again", "proxy: reviews", "proxy: notifications"))
		found := func(filter string) (ids string) {
			var out []run
			if code := v.call("GET", "/api/runs?"+filter, "", &out); code != 200 {
				t.Fatalf("%s = %d", filter, code)
			}
			for _, r := range out {
				ids += r.RunID + " "
			}
			return ids
		}
		if got := found("state=finished&name=FIND-me"); got != "" {
			t.Fatalf("neither has ended, found %s", got)
		}
		e.call("POST", "/api/runs/"+second.RunID+"/abort", `{"reason":"not needed"}`, nil)
		e.end(second.RunID, "Cancelled", 2, "aborted by emil")
		e.call("POST", "/api/runs/"+first.RunID+"/abort", `{"reason":"seen enough"}`, nil)
		e.end(first.RunID, "Inconclusive", 2, "aborted by emil: seen enough")
		soon, past := time.Now().Add(time.Hour).UTC().Format(time.RFC3339), time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		both := "state=finished&environment=mesh&by=emil&name=FIND-me"
		for filter, want := range map[string]string{
			both:                                   second.RunID + " " + first.RunID + " ", // newest first
			both + "&status=Inconclusive":          first.RunID + " ",
			both + "&limit=1":                      second.RunID + " ",
			both + "&before=" + second.RunID:       first.RunID + " ",
			both + "&from=" + past + "&to=" + soon: second.RunID + " " + first.RunID + " ",
			both + "&from=" + soon:                 "",
			"state=finished&by=anna&name=FIND-me":  "",
		} {
			if got := found(filter); got != want {
				t.Errorf("%s\n found %s\n want  %s", filter, got, want)
			}
		}

		type entry struct {
			Seq                          int64
			User, Action, Object, Detail string
		}
		log := func(filter string) (out []entry) {
			if code := v.call("GET", "/api/audit?"+filter, "", &out); code != 200 {
				t.Fatalf("%s = %d", filter, code)
			}
			return out
		}
		if named := log("action=run.abort&about=FIND-me"); len(named) != 2 || named[0].Detail != "find-me-again: seen enough" {
			t.Fatalf("%+v", named)
		}
		story := log("about=" + first.RunID)
		if len(story) != 2 || story[0].Action != "run.abort" || story[1].Action != "run.start" || story[0].User != "emil" || !strings.Contains(story[1].Detail, "find-me-again version 1 on mesh") {
			t.Fatalf("%+v", story)
		}
		if older := log(fmt.Sprintf("about=%s&before=%d", first.RunID, story[0].Seq)); len(older) != 1 || older[0] != story[1] {
			t.Fatalf("%+v", older)
		}
		if in := log("action=login&user=vera&limit=1"); len(in) != 1 || in[0].User != "vera" {
			t.Fatalf("%+v", in)
		}
		for _, a := range log("limit=500") {
			if strings.Contains(a.Detail, e2ePassword) || strings.Contains(a.Detail, v.cookie) {
				t.Fatalf("a secret is in the audit log: %s", a.Action)
			}
		}
		if code := (&person{t: t}).call("GET", "/api/audit", "", nil); code != 401 {
			t.Fatalf("no session = %d", code)
		}
	})

	serverScenario(t, "S32 an admin makes the safety rules stricter: what waits is refused, what runs goes on, chaosctl obeys", func(t *testing.T) {
		e, a := signIn(t, "emil"), signIn(t, "anna")
		first := a.rulesVersion()
		t.Cleanup(func() { // the file's rules again, also after a scenario that stopped half-way
			a := signIn(t, "anna")
			if code, d := a.rules(a.rulesVersion(), `{}`); code != 200 {
				t.Errorf("reset the rules: %d %s", code, d)
			}
		})
		set := func(rules string) {
			t.Helper()
			if code, d := a.rules(a.rulesVersion(), rules); code != 200 {
				t.Fatalf("%s = %d %s", rules, code, d)
			}
		}
		refused := func(id, code string) {
			t.Helper()
			if r, _ := e.tryStart(id, ""); r.Code != code {
				t.Fatalf("got %+v, want %s", r, code)
			}
		}
		id := e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 30s")
		if code, _ := e.rules(first, `{"maxTargets":1}`); code != 403 {
			t.Fatalf("an engineer changed the rules: %d", code)
		}
		if code, d := a.rules(first, `{"maxDuration":"11m","maxTargets":4}`); code != 422 || !strings.Contains(d, "at most 10m0s") || !strings.Contains(d, "at most 3") {
			t.Fatalf("looser than the file: %d %s", code, d)
		}

		// One run is active and one waits when the rules get stricter.
		active := e.start(id)
		e.until(active.RunID, "Observing")
		waits := e.start(e.experiment("mesh-reviews-latency.yaml", "proxy: reviews", "proxy: notifications", "duration: 45s", "duration: 30s"))
		if code, d := a.rules(first, `{"maxDuration":"20s","maxTargets":1}`); code != 200 {
			t.Fatalf("%d %s", code, d)
		}
		if code, d := a.rules(first, `{}`); code != 409 {
			t.Fatalf("a change nobody saw was overwritten: %d %s", code, d)
		}
		e.end(active.RunID, "Passed", 0, "")
		e.end(waits.RunID, "Rejected", 2, "duration 30s exceeds guardrail maxDuration 20s")
		noToxics(t)
		refused(id, "GUARDRAIL_EXCEEDED")
		b, _ := os.ReadFile(exp("mesh-reviews-latency.yaml"))
		cli := func(want string) {
			t.Helper()
			out, err := composeServer(string(b), "exec", "-T", "server", "chaosctl", "--state-dir", "/tmp/x", "run", "/dev/stdin")
			if err == nil || !strings.Contains(out, want) {
				t.Fatalf("the CLI on the same storage must obey too: %v\n%s", err, out)
			}
		}
		cli("GUARDRAIL_EXCEEDED")

		// Half of all containers that may be hit is six; the file allows 3, the app 1.
		stop, err := os.ReadFile(exp("mesh-payments-stop.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		half := strings.NewReplacer(", com.docker.compose.service: payments", "", "duration: 30s", "duration: 10s").Replace(string(stop))
		if r := e.dryRun(half); r.Status != "DryRun" || strings.Count(r.Reason, "chaos-mesh-") != 1 {
			t.Fatalf("%+v", r)
		}
		set(`{}`)
		if r := e.dryRun(half); r.Status != "DryRun" || strings.Count(r.Reason, "chaos-mesh-") != 3 {
			t.Fatalf("%+v", r)
		}

		set(`{"blockedFaults":["toxiproxy.latency"]}`)
		refused(id, "FAULT_NOT_ALLOWED")
		cli("FAULT_NOT_ALLOWED")

		in3days := time.Now().UTC().AddDate(0, 0, 3)
		set(fmt.Sprintf(`{"windows":{"timezone":"UTC","open":[{"days":[%q],"from":"08:00","to":"18:00"}]}}`, strings.ToLower(in3days.Format("Mon"))))
		refused(id, "OUTSIDE_WINDOW")
		cli("OUTSIDE_WINDOW")
		noToxics(t)

		var log []struct{ User, Object, Detail string }
		if code := e.call("GET", "/api/audit?action=rules.change&limit=1", "", &log); code != 200 || len(log) != 1 || log[0].User != "anna" || log[0].Object != "mesh" ||
			!strings.HasPrefix(log[0].Detail, "faults switched off: toxiproxy.latency -> none; opening hours: settings file -> ") {
			t.Fatalf("%d %+v", code, log)
		}
	})

	serverScenario(t, "S33 a schedule starts an experiment once, by itself; not on a busy target; late after a short break of the server; never while it is off", func(t *testing.T) {
		e, v := signIn(t, "emil"), signIn(t, "vera")
		short := []string{"name: mesh-reviews-latency", "name: nightly", "duration: 45s", "duration: 20s"}
		one, two := e.experiment("mesh-reviews-latency.yaml", short...), e.experiment("mesh-reviews-latency.yaml", short...)
		started := func() (out []run) {
			if code := v.call("GET", "/api/runs?name=nightly", "", &out); code != 200 {
				t.Fatalf("runs = %d", code)
			}
			return slices.DeleteFunc(out, func(r run) bool { return r.Schedule == "" })
		}
		if _, code, _ := v.plan("", 0, true, false, one); code != 403 {
			t.Fatalf("a viewer planned a run: %d", code)
		}
		s, code, due := e.plan("", 0, true, false, one, two)
		if code != 201 || s.SavedBy != "emil" || !s.On || !s.NextFrom.Equal(due) || !s.NextTo.Equal(due) {
			t.Fatalf("%d %+v, due %s", code, s, due)
		}
		t.Cleanup(func() { signIn(t, "emil").call("DELETE", "/api/schedules/"+s.ID, "", nil) })
		if m := teams.wait(t, "Starts soon: Nightly reviews"); !strings.Contains(m, due.Format("15:04")) && !strings.Contains(m, due.Add(2*time.Hour).Format("15:04")) || !strings.Contains(m, webURL+"/schedules") {
			t.Fatal(m)
		}
		var refused struct{ Code string }
		if code := e.call("POST", "/api/experiments/"+one+"/archive", "", &refused); code != 409 || refused.Code != "IN_USE" {
			t.Fatalf("archived under a schedule: %d %+v", code, refused)
		}

		// Nobody is signed in any more when it starts: only the clock does it.
		s = v.planned(s.ID, due)
		if s.Last.RunID == "" || !s.Last.At.Equal(due) || !s.NextFrom.Equal(due.AddDate(0, 0, 7)) {
			t.Fatalf("%+v %+v", s, s.Last)
		}
		first := e.end(s.Last.RunID, "Passed", 0, "")
		if first.Schedule != "Nightly reviews" || first.RequestedBy != "emil" || first.StartedAt.Before(due) || first.StartedAt.After(due.Add(40*time.Second)) {
			t.Fatalf("%+v, due %s", first, due)
		}
		noToxics(t)
		if n := len(started()); n != 1 {
			t.Fatalf("%d runs, want 1", n)
		}

		// Someone uses the proxy at that moment. The time is a surprise now.
		busy := e.start(e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 9m"))
		s, code, due = e.plan(s.ID, s.Version, true, true, one)
		if code != 200 || !s.NextFrom.Equal(due) || !s.NextTo.Equal(due.Add(time.Minute)) {
			t.Fatalf("%d %+v", code, s)
		}
		s = v.planned(s.ID, due)
		if s.Last.RunID != "" || !strings.Contains(s.Last.Note, busy.RunID) || s.Last.At.After(due.Add(time.Minute)) || len(started()) != 1 {
			t.Fatalf("%+v", s.Last)
		}
		if m := teams.wait(t, "Did not start: Nightly reviews"); !strings.Contains(m, busy.RunID) {
			t.Fatal(m)
		}
		var log []struct{ User, Object, Detail string }
		if code := v.call("GET", "/api/audit?action=schedule.skip&limit=1", "", &log); code != 200 || len(log) != 1 || log[0].User != "system:scheduler" ||
			log[0].Object != s.ID || !strings.Contains(log[0].Detail, busy.RunID) {
			t.Fatalf("%d %+v", code, log)
		}
		if code := e.call("POST", "/api/runs/"+busy.RunID+"/abort", `{"reason":"seen enough"}`, nil); code != 202 {
			t.Fatalf("abort = %d", code)
		}
		e.end(busy.RunID, "Inconclusive", 2, "aborted by emil: seen enough")

		// The server is off at the planned time and comes back within ten minutes.
		s, code, due = e.plan(s.ID, s.Version, true, false, two)
		if code != 200 {
			t.Fatalf("%d %+v", code, s)
		}
		compose1(t, "stop", "server")
		time.Sleep(time.Until(due.Add(15 * time.Second)))
		compose1(t, "start", "server")
		serverReady(t)
		s = v.planned(s.ID, due)
		late := e.end(s.Last.RunID, "Passed", 0, "")
		if late.StartedAt.Before(due.Add(15*time.Second)) || len(started()) != 2 {
			t.Fatalf("%+v, due %s, %d runs", late, due, len(started()))
		}
		noToxics(t)

		// Off means off, and nobody is told anything.
		s, code, due = e.plan(s.ID, s.Version, false, false, one)
		if code != 200 || s.On {
			t.Fatalf("%d %+v", code, s)
		}
		time.Sleep(time.Until(due.Add(25 * time.Second)))
		if n := len(started()); n != 2 {
			t.Fatalf("%d runs, want 2", n)
		}
		if code := e.call("DELETE", "/api/schedules/"+s.ID, "", nil); code != 204 {
			t.Fatalf("delete = %d", code)
		}
		if code := e.call("POST", "/api/experiments/"+one+"/archive", "", nil); code != 204 {
			t.Fatalf("archive = %d", code)
		}
	})

	pipelineScenarios(t, faultOn, noToxics)

	serverScenario(t, "S37 an administrator removes old runs while the server works; the audit log keeps who started them", oldRunsOfTheServer)
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// schedule is one as the app shows it.
type schedule struct {
	ID, SavedBy      string
	Version          int
	On               bool
	NextFrom, NextTo time.Time
	Last             *struct {
		At          time.Time
		RunID, Note string
	}
	Code, Detail string // of a problem
}

// plan saves a schedule that is due in the next minute or the one after it (from),
// or at a random moment of the minute that begins then. id "" creates one.
func (p *person) plan(id string, version int, on, surprise bool, experiments ...string) (s schedule, code int, from time.Time) {
	p.t.Helper()
	zone := "UTC"
	from = time.Now().UTC().Add(20 * time.Second).Truncate(time.Minute).Add(time.Minute)
	local := from
	if from.Hour() == 23 { // a time span must not cross midnight
		zone, local = "Etc/GMT-2", from.Add(2*time.Hour)
	}
	to := ""
	if surprise {
		to = local.Add(time.Minute).Format("15:04")
	}
	ids, _ := json.Marshal(experiments)
	body := fmt.Sprintf(`{"name":"Nightly reviews","on":%v,"version":%d,"plan":{"experiments":%s,"days":[%q],"from":%q,"to":%q,"timezone":%q}}`,
		on, version, ids, strings.ToLower(local.Format("Mon")), local.Format("15:04"), to, zone)
	method, path := "POST", "/api/schedules"
	if id != "" {
		method, path = "PUT", path+"/"+id
	}
	code = p.call(method, path, body, &s)
	return s, code, from
}

// planned waits until the start that was due at or after from was handled.
func (p *person) planned(id string, from time.Time) schedule {
	p.t.Helper()
	var s schedule
	waitUntil(p.t, 4*time.Minute, "the planned start", func() bool {
		var all []schedule
		if code := p.call("GET", "/api/schedules", "", &all); code != 200 {
			p.t.Fatalf("schedules = %d", code)
		}
		i := slices.IndexFunc(all, func(x schedule) bool { return x.ID == id })
		if i < 0 {
			p.t.Fatal("the schedule is gone")
		}
		s = all[i]
		return s.Last != nil && !s.Last.At.Before(from)
	})
	return s
}

// rules changes the safety rules of the mesh and returns the answer.
func (p *person) rules(version int, rules string) (code int, detail string) {
	p.t.Helper()
	var r struct{ Code, Detail string }
	code = p.call("PUT", "/api/environments/mesh/rules", fmt.Sprintf(`{"version":%d,"rules":%s}`, version, rules), &r)
	return code, r.Code + " " + r.Detail
}

// rulesVersion is how often the safety rules of the mesh were changed.
func (p *person) rulesVersion() int {
	p.t.Helper()
	var all []struct {
		Environment string
		Version     int
	}
	if code := p.call("GET", "/api/rules", "", &all); code != 200 {
		p.t.Fatalf("rules = %d", code)
	}
	for _, e := range all {
		if e.Environment == "mesh" {
			return e.Version
		}
	}
	p.t.Fatal("no environment mesh")
	return 0
}

// serverWindow gives only the server a time window (UTC) until the scenario ends.
func serverWindow(t *testing.T, days, from, to string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "examples", "server", "chaosctl.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(b), "    agentTokenEnv:", fmt.Sprintf("    windows: { timezone: UTC, open: [{ days: [%s], from: %q, to: %q }] }\n    agentTokenEnv:", days, from, to), 1)
	dir := t.TempDir()
	cfg, over := filepath.Join(dir, "chaosctl.yaml"), filepath.Join(dir, "compose.yml")
	mount := fmt.Sprintf("services: { server: { volumes: [{ type: bind, source: %q, target: /etc/chaos/chaosctl.yaml, read_only: true }] } }\n", filepath.ToSlash(cfg))
	if err := errors.Join(os.WriteFile(cfg, []byte(text), 0o644), os.WriteFile(over, []byte(mount), 0o600)); err != nil {
		t.Fatal(err)
	}
	recreate := func(files ...string) {
		serverFiles = files
		compose1(t, "up", "-d", "--no-deps", "--no-build", "--force-recreate", "--wait", "server")
		serverReady(t)
	}
	if normal := serverFiles[0]; len(serverFiles) == 1 {
		t.Cleanup(func() { recreate(normal) })
	}
	recreate(serverFiles[0], over)
}

// teamed gives services of the mesh to the team Money, whose engineer is nora,
// and takes them away again afterwards. emil is in no team.
func teamed(t *testing.T, services ...string) (emil, nora, anna *person) {
	t.Helper()
	anna = signIn(t, "anna")
	anna.call("POST", "/api/teams", `{"name":"Money"}`, nil)                                               // may exist from the scenario before
	anna.call("POST", "/api/users", `{"name":"nora","role":"engineer","password":"`+e2ePassword+`"}`, nil) // this one too
	if code := anna.call("PUT", "/api/users/nora/team", `{"team":"Money"}`, nil); code != 200 {
		t.Fatalf("put nora into the team: %d", code)
	}
	for _, s := range services {
		anna.owner(s, "", "Money")
		t.Cleanup(func() { // also after a scenario that stopped half-way
			a := signIn(t, "anna")
			for _, team := range []string{"Money", "Shop"} {
				a.call("PUT", "/api/owners", `{"environment":"mesh","service":"`+s+`","from":"`+team+`","team":""}`, nil)
			}
		})
	}
	return signIn(t, "emil"), signIn(t, "nora"), anna
}

func (p *person) owner(service, from, to string) {
	p.t.Helper()
	if code := p.call("PUT", "/api/owners", `{"environment":"mesh","service":"`+service+`","from":"`+from+`","team":"`+to+`"}`, nil); code != 204 {
		p.t.Fatalf("give %s from %q to %q: %d", service, from, to, code)
	}
}

func (p *person) answer(id string, yes bool, reason string) (run, int) {
	p.t.Helper()
	var r run
	code := p.call("POST", "/api/runs/"+id+"/approval", fmt.Sprintf(`{"team":"Money","approved":%v,"reason":%q}`, yes, reason), &r)
	return r, code
}

// waiting starts a run and wants it to wait for an approval.
func (p *person) waiting(experiment string) run {
	p.t.Helper()
	r := p.start(experiment)
	if r.Status != "WaitingApproval" {
		p.t.Fatalf("%+v", r)
	}
	return r
}

// gatewayRequests is how many requests the gateway answered so far.
func gatewayRequests(t *testing.T) float64 {
	t.Helper()
	res, err := http.Get("http://localhost:8080/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	sum := 0.0
	for _, m := range servedRe.FindAllStringSubmatch(string(b), -1) {
		v, _ := strconv.ParseFloat(m[1], 64)
		sum += v
	}
	return sum
}

type trafficTotals struct {
	Sent, Failed, Dropped int64
	AverageMs             float64
}

// traffic is what the report says about the extra traffic of a run.
func (p *person) traffic(id string) trafficTotals {
	p.t.Helper()
	var rep struct{ Traffic *trafficTotals }
	if code := p.call("GET", "/api/runs/"+id+"/report", "", &rep); code != 200 || rep.Traffic == nil {
		p.t.Fatalf("report %s: %d %+v", id, code, rep)
	}
	p.t.Logf("report: %+v", *rep.Traffic)
	return *rep.Traffic
}

// onlyOurWatchdog makes sure that what is cleaned up was cleaned up by the
// watchdog under test.
func onlyOurWatchdog(t *testing.T) {
	t.Helper()
	cs, err := engine.List(context.Background(), map[string]string{"com.docker.compose.service": "watchdog"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.State == "running" && c.Labels["com.docker.compose.project"] != serverProject {
			t.Fatalf("container %s watches the same mesh: stop it while this suite runs", c.Name)
		}
	}
}

func watchdogLog(t *testing.T) string {
	t.Helper()
	out, err := composeServer("", "logs", "--no-color", "--no-log-prefix", "watchdog")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return out
}

// removedRuns are the runs whose fault the watchdog removed, from its log.
func removedRuns(log string) (ids []string) {
	for _, line := range strings.Split(log, "\n") {
		var e struct{ Msg, Run string }
		if json.Unmarshal([]byte(line), &e) == nil && strings.Contains(e.Msg, "outlived its run") {
			ids = append(ids, e.Run)
		}
	}
	return ids
}

type limitFound struct {
	Held, BrokeAt int
	Steps         []struct {
		Rate   int
		Result string
		Sent   float64
	}
}

// limit is what the report says about a search for the traffic limit.
func (p *person) limit(id string) limitFound {
	p.t.Helper()
	var rep struct{ Limit *limitFound }
	if code := p.call("GET", "/api/runs/"+id+"/report", "", &rep); code != 200 || rep.Limit == nil {
		p.t.Fatalf("report %s: %d %+v", id, code, rep)
	}
	p.t.Logf("report: %+v", *rep.Limit)
	return *rep.Limit
}

func (p *person) dryRun(doc string) run {
	p.t.Helper()
	var r run
	if code := p.call("POST", "/api/experiments/dry-run", doc, &r, "Content-Type", "application/yaml"); code >= 300 {
		p.t.Fatalf("dry run: %d %s %s", code, r.Code, r.Detail)
	}
	waitUntil(p.t, time.Minute, "the dry run is done", func() bool { r = p.get(r.RunID); return r.State == "Done" })
	return r
}

// searchDoc looks for the traffic limit. The real limit differs per computer, so
// its check is one that must break at a known step: with the usual 30 requests
// per second, at most 60 more may arrive at the gateway.
func searchDoc(environment string, rate, step, peak, goal int) string {
	return fmt.Sprintf(`apiVersion: chaos/v1
kind: Experiment
metadata: { name: e2e-traffic-limit, team: qa }
spec:
  environment: %s
  load: { type: k6, params: { target: gateway, pattern: steps, rate: %d, step: %d, peak: %d, stepFor: 40s, goal: %d } }
  steadyState:
    - name: arriving
      query: sum(rate(demo_http_requests_total{service="gateway"}[30s]))
      min: 1
      max: 90
  recovery: { within: 90s }
`, environment, rate, step, peak, goal)
}

func searchFile(t *testing.T, environment string, rate, step, peak, goal int) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "search.yaml")
	if err := os.WriteFile(file, []byte(searchDoc(environment, rate, step, peak, goal)), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// browserTests runs one file of web/e2e against the web container.
func browserTests(t *testing.T, file string) {
	t.Helper()
	dir := filepath.Join(root, "web")
	if _, err := os.Stat(filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal("run `npm ci` in web/ first")
	}
	c := exec.Command("node", filepath.Join("node_modules", "@playwright", "test", "cli.js"), "test", file)
	c.Dir = dir
	c.Env = append(os.Environ(), "CHAOS_WEB_URL="+webURL, "CHAOS_E2E_PASSWORD="+e2ePassword, "FORCE_COLOR=0", "NO_COLOR=1")
	out, err := c.CombinedOutput()
	recordCommand([]string{"(web) playwright test " + file}, c.ProcessState.ExitCode(), string(out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
