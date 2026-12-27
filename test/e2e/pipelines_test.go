//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A build of a pipeline is chaosctl in a container that only knows the address
// of the app and a token, as a Jenkins agent does (design §17).

// machine is the account of a pipeline.
type machine struct {
	t           *testing.T
	name, token string
}

// pipeline adds the account if it is missing, and gives it a new token.
func (p *person) pipeline(name string) *machine {
	p.t.Helper()
	p.call("POST", "/api/users", `{"name":"`+name+`","role":"pipeline"}`, nil) // may exist from the scenario before
	var made struct{ Token string }
	if code := p.call("POST", "/api/users/"+name+"/token", `{"days":1}`, &made); code != 201 || !strings.HasPrefix(made.Token, "chaos_") {
		p.t.Fatalf("new token for %s: %d", name, code)
	}
	return &machine{p.t, name, made.Token}
}

type build struct {
	t         *testing.T
	container string
	args      []string
}

// chaosctl starts a build step. It talks to the web app, as people do.
func (m *machine) chaosctl(args ...string) *build {
	m.t.Helper()
	b := &build{m.t, fmt.Sprintf("chaos-e2e-build-%d", time.Now().UnixNano()), args}
	c := exec.Command("docker", append([]string{"run", "-d", "--name", b.container, "--network", serverProject + "_control", "-e", "CHAOS_TOKEN",
		"chaos-service/chaosctl:latest"}, args...)...)
	c.Env = append(os.Environ(), "CHAOS_TOKEN="+m.token)
	if out, err := c.CombinedOutput(); err != nil {
		m.t.Fatalf("start the build: %v\n%s", err, out)
	}
	m.t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", b.container).Run() })
	return b
}

func (m *machine) run(experiment, key string, more ...string) *build {
	m.t.Helper()
	return m.chaosctl(append([]string{"run", experiment, "--server", "http://web:8080", "--idempotency-key", key,
		"--build-url", "https://jenkins.example.com/job/" + key + "/", "--junit", "out/junit.xml", "--report", "out/report.json"}, more...)...)
}

func (b *build) output() string {
	b.t.Helper()
	return dockerCmd(b.t, "logs", b.container)
}

// says waits until the build has printed something.
func (b *build) says(what string) {
	b.t.Helper()
	waitUntil(b.t, 2*time.Minute, fmt.Sprintf("the build says %q", what), func() bool {
		if strings.Contains(b.output(), what) {
			return true
		}
		if dockerCmd(b.t, "inspect", "-f", "{{.State.Running}}", b.container) == "false\n" && !strings.Contains(b.output(), what) {
			b.t.Fatalf("the build ended without saying %q:\n%s", what, b.output())
		}
		return false
	})
}

func (b *build) ends(exit int, want ...string) string {
	b.t.Helper()
	got := strings.TrimSpace(dockerCmd(b.t, "wait", b.container))
	out := b.output()
	n, _ := strconv.Atoi(got)
	recordCommand(append([]string{"(build) chaosctl"}, b.args...), n, out)
	if got != strconv.Itoa(exit) {
		b.t.Fatalf("exit code %s, want %d\n%s", got, exit, out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			b.t.Fatalf("%q is missing in:\n%s", w, out)
		}
	}
	return out
}

func (b *build) file(path string) string {
	b.t.Helper()
	return dockerCmd(b.t, "cp", b.container+":/work/"+path, "-") // a tar with one file, good enough to search
}

// runOf finds the run of a key.
func (p *person) runOf(key string) run {
	p.t.Helper()
	var found []run
	if code := p.call("GET", "/api/runs?key="+key, "", &found); code != 200 || len(found) != 1 {
		p.t.Fatalf("runs of the key %s: %d %+v", key, code, found)
	}
	return found[0]
}

func pipelineScenarios(t *testing.T, faultOn, noToxics func(t *testing.T)) {
	serverScenario(t, "S34 a build runs a saved experiment and gets its result, its files and its exit code; the same key starts nothing twice", func(t *testing.T) {
		e, a := signIn(t, "emil"), signIn(t, "anna")
		jenkins := a.pipeline("jenkins")
		key := fmt.Sprintf("pay-%d", time.Now().Unix())
		e.experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: "+key, "duration: 45s", "duration: 20s")
		b := jenkins.run(key, key)
		b.says("observing for")
		faultOn(t)
		r := e.runOf(key)
		if r.RequestedBy != "jenkins" || r.BuildURL != "https://jenkins.example.com/job/"+key+"/" {
			t.Fatalf("%+v", r)
		}
		page := "http://web:8080/runs/" + r.RunID
		out := b.ends(0, page, "Passed (exit 0)")
		if strings.Contains(out, jenkins.token) {
			t.Fatal("the token is in the log of the build")
		}
		if x := b.file("out/junit.xml"); !strings.Contains(x, `failures="0"`) || !strings.Contains(x, page) {
			t.Fatal(x)
		}
		if x := b.file("out/report.json"); !strings.Contains(x, `"runId": "`+r.RunID+`"`) || !strings.Contains(x, `"status": "Passed"`) {
			t.Fatal(x)
		}
		noToxics(t)

		jenkins.run(key, key).ends(0, "was used before", r.RunID, "Passed (exit 0)")
		if again := e.runOf(key); again.RunID != r.RunID {
			t.Fatalf("%+v", again)
		}

		// The same service with a critical dependency that is slow: a weakness.
		weak := key + "-weak"
		e.experiment("mesh-payments-latency.yaml", "name: mesh-payments-latency", "name: "+weak)
		b = jenkins.run(weak, weak)
		b.ends(1, "Failed (exit 1)", "abort rule")
		if x := b.file("out/junit.xml"); !strings.Contains(x, `failures="1"`) {
			t.Fatal(x)
		}
		noToxics(t)
	})

	serverScenario(t, "S35 a stopped build undoes its fault; a killed one can be ended by its key; a restart of the server doesn't break a build", func(t *testing.T) {
		e, a := signIn(t, "emil"), signIn(t, "anna")
		jenkins := a.pipeline("jenkins")
		key := fmt.Sprintf("stop-%d", time.Now().Unix())
		e.experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: "+key, "duration: 45s", "duration: 9m")

		b := jenkins.run(key, key+"-term")
		b.says("observing for")
		faultOn(t)
		dockerCmd(t, "stop", "-t", "120", b.container) // what Jenkins does: SIGTERM, then patience
		b.ends(2, "asking the server to end the run", "aborted by jenkins: the build was stopped")
		noToxics(t)

		b = jenkins.run(key, key+"-kill")
		b.says("observing for")
		dockerCmd(t, "kill", b.container)
		time.Sleep(5 * time.Second)
		faultOn(t) // the server owns the run, not the build
		if r := e.runOf(key + "-kill"); r.State != "Running" {
			t.Fatalf("%+v", r)
		}
		jenkins.chaosctl("abort", "--server", "http://web:8080", "--idempotency-key", key+"-kill").ends(0, "aborted by jenkins")
		noToxics(t)
		jenkins.chaosctl("abort", "--server", "http://web:8080", "--idempotency-key", "never-used").ends(0, "nothing to end")

		short := key + "-short"
		e.experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: "+short, "duration: 45s", "duration: 40s")
		b = jenkins.run(short, short)
		b.says("observing for")
		compose1(t, "restart", "-t", "5", "server")
		serverReady(t)
		if out := b.ends(0, "Passed (exit 0)"); strings.Count(out, "observing for") != 1 {
			t.Fatalf("an event is missing or shown twice:\n%s", out)
		}
		noToxics(t)
	})

	serverScenario(t, "S36 a pipeline can do nothing else: no sign-in, no foreign run, no service of another team, no old token", func(t *testing.T) {
		e, nora, a := teamed(t, "payments")
		old := a.pipeline("jenkins")
		jenkins := a.pipeline("jenkins")
		old.run("anything", "old").ends(3, "BAD_TOKEN")
		if code := (&person{t: t}).call("POST", "/api/login", `{"name":"jenkins","password":""}`, nil); code != 401 {
			t.Fatalf("a pipeline signed in: %d", code)
		}
		bearer := func(method, path, body string) int {
			return (&person{t: t}).call(method, path, body, nil, "Authorization", "Bearer "+jenkins.token)
		}
		for _, c := range [][3]string{{"GET", "/api/users", ""}, {"POST", "/api/users/jenkins/token", `{"days":1}`}, {"POST", "/api/experiments", "{}"},
			{"POST", "/api/killswitch", `{"reason":"x"}`}, {"GET", "/api/audit", ""}, {"POST", "/api/schedules", "{}"}} {
			if code := bearer(c[0], c[1], c[2]); code != 403 {
				t.Fatalf("%s %s: %d", c[0], c[1], code)
			}
		}

		theirs := e.start(e.experiment("mesh-reviews-latency.yaml", "duration: 45s", "duration: 9m"))
		jenkins.chaosctl("abort", "--server", "http://web:8080", theirs.RunID).ends(3, "FORBIDDEN")
		if r := e.get(theirs.RunID); r.State == "Done" {
			t.Fatalf("%+v", r)
		}
		if code := e.call("POST", "/api/runs/"+theirs.RunID+"/abort", `{"reason":"seen enough"}`, nil); code != 202 {
			t.Fatalf("abort = %d", code)
		}
		waitUntil(t, 2*time.Minute, "the run of emil ended", func() bool { return e.get(theirs.RunID).State == "Done" })

		// payments belongs to Money. Nobody waits for an approval in a build.
		name := fmt.Sprintf("money-%d", time.Now().Unix())
		id := nora.experiment("mesh-payments-latency.yaml", "name: mesh-payments-latency", "name: "+name, "duration: 90s", "duration: 60s")
		b := jenkins.run(name, name)
		b.ends(2, "Rejected (exit 2)", "NEEDS_APPROVAL")
		if x := b.file("out/junit.xml"); !strings.Contains(x, `skipped="1"`) {
			t.Fatal(x)
		}
		if code := a.call("PUT", "/api/users/jenkins/team", `{"team":"Money"}`, nil); code != 200 {
			t.Fatalf("team of jenkins: %d", code)
		}
		t.Cleanup(func() { signIn(t, "anna").call("PUT", "/api/users/jenkins/team", `{"team":""}`, nil) })
		// emil is not in Money: what emil changed is not started with the rights of Money.
		var saved struct {
			Version  int
			Document map[string]any
		}
		e.call("GET", "/api/experiments/"+id, "", &saved)
		if code := e.call("PUT", "/api/experiments/"+id, jsonOf(t, map[string]any{"version": saved.Version, "document": saved.Document}), nil); code != 200 {
			t.Fatalf("change by emil: %d", code)
		}
		jenkins.run(name, name+"-2").ends(2, "NEEDS_APPROVAL", "emil changed")
		if code := nora.call("PUT", "/api/experiments/"+id, jsonOf(t, map[string]any{"version": saved.Version + 1, "document": saved.Document}), nil); code != 200 {
			t.Fatalf("change by nora: %d", code)
		}
		jenkins.run(name, name+"-3").ends(1, "Failed (exit 1)") // payments is critical
		noToxics(t)

		if code := a.call("PATCH", "/api/users/jenkins", `{"disabled":true}`, nil); code != 200 {
			t.Fatalf("disable jenkins: %d", code)
		}
		t.Cleanup(func() { signIn(t, "anna").call("PATCH", "/api/users/jenkins", `{"disabled":false}`, nil) })
		jenkins.run(name, name+"-4").ends(3, "BAD_TOKEN")
		var log []struct{ User, Object string }
		if code := a.call("GET", "/api/audit?action=user.token&limit=5", "", &log); code != 200 || len(log) == 0 || log[0].User != "anna" || log[0].Object != "jenkins" {
			t.Fatalf("%d %+v", code, log)
		}
	})
}
