//go:build e2e

package e2e

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestJenkins runs the stage of examples/jenkins/Jenkinsfile in a real Jenkins
// (examples/jenkins/local) against the packaged app (design §17).
//
//	E2E_SUITE=jenkins go test -tags e2e -timeout 40m -count=1 -v -run TestJenkins ./test/e2e/
//
// The first run downloads the Jenkins image and its plugins.

const (
	jenkinsPort = "8086"
	jenkinsURL  = "http://localhost:" + jenkinsPort
)

// controller is Jenkins, used as its administrator.
type controller struct {
	t        *testing.T
	client   *http.Client
	password string
}

func startJenkins(t *testing.T, token string) *controller {
	t.Helper()
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	jar, _ := cookiejar.New(nil)
	j := &controller{t, &http.Client{Jar: jar, Timeout: 30 * time.Second}, hex.EncodeToString(b)}
	// After a restart, Jenkins looks for the lost process every 5 minutes. Here sooner.
	jenkinsTestFile = filepath.Join(t.TempDir(), "test.yml")
	must(os.WriteFile(jenkinsTestFile, []byte("services: { jenkins: { environment: { JAVA_TOOL_OPTIONS: "+
		"-Dorg.jenkinsci.plugins.durabletask.BourneShellScript.HEARTBEAT_CHECK_INTERVAL=15 } } }\n"), 0o600))
	if out, err := composeJenkins(append(os.Environ(), "CHAOS_JENKINS_TOKEN="+token, "JENKINS_ADMIN_PASSWORD="+j.password),
		"up", "-d", "--build", "--wait", "--wait-timeout", "300"); err != nil {
		logs, _ := composeJenkins(os.Environ(), "logs", "--no-color", "--tail", "80")
		t.Fatalf("start Jenkins: %v\n%s\n%s", err, out, logs)
	}
	j.ready()
	return j
}

func (j *controller) ready() {
	j.t.Helper()
	waitUntil(j.t, 3*time.Minute, "Jenkins has the job", func() bool {
		code, _ := j.get("/job/chaos/api/json")
		return code == 200
	})
}

var jenkinsTestFile string // what only the test changes

func composeJenkins(env []string, args ...string) (string, error) {
	files := []string{"compose", "-p", "chaos-jenkins-e2e", "-f", filepath.Join(root, "examples", "jenkins", "local", "docker-compose.yml")}
	if jenkinsTestFile != "" {
		files = append(files, "-f", jenkinsTestFile)
	}
	c := exec.Command("docker", append(files, args...)...)
	c.Env = append(env, "CHAOS_NETWORK="+serverProject+"_control", "JENKINS_PORT="+jenkinsPort)
	b, err := c.CombinedOutput()
	return string(b), err
}

func (j *controller) do(method, path string, headers map[string]string) (int, http.Header, string) {
	j.t.Helper()
	req, _ := http.NewRequest(method, jenkinsURL+path, nil)
	req.SetBasicAuth("admin", j.password)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := j.client.Do(req)
	if err != nil {
		return 0, nil, err.Error() // it is starting
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(b)
}

func (j *controller) get(path string) (int, string) {
	j.t.Helper()
	code, _, body := j.do("GET", path, nil)
	return code, body
}

func (j *controller) json(path string, out any) {
	j.t.Helper()
	code, body := j.get(path)
	if code != 200 {
		j.t.Fatalf("Jenkins GET %s: %d %s", path, code, body)
	}
	if err := json.Unmarshal([]byte(body), out); err != nil {
		j.t.Fatalf("Jenkins GET %s: %v\n%s", path, err, body)
	}
}

// post does what a click does: Jenkins wants a crumb of the same session.
func (j *controller) post(path string) http.Header {
	j.t.Helper()
	var crumb struct{ Crumb, CrumbRequestField string }
	j.json("/crumbIssuer/api/json", &crumb)
	code, head, body := j.do("POST", path, map[string]string{crumb.CrumbRequestField: crumb.Crumb})
	if code >= 400 || code == 0 {
		j.t.Fatalf("Jenkins POST %s: %d %s", path, code, body)
	}
	return head
}

// jenkinsBuild is one build of the job "chaos".
type jenkinsBuild struct {
	*controller
	experiment string
	path       string // "/job/chaos/3"
}

func (j *controller) build(experiment string) *jenkinsBuild {
	j.t.Helper()
	item, err := url.Parse(j.post("/job/chaos/buildWithParameters?EXPERIMENT=" + url.QueryEscape(experiment)).Get("Location"))
	if err != nil || item.Path == "" {
		j.t.Fatalf("Jenkins did not queue the build: %v", err)
	}
	b := &jenkinsBuild{controller: j, experiment: experiment}
	waitUntil(j.t, time.Minute, "the build of "+experiment+" starts", func() bool {
		var q struct{ Executable struct{ Number int } }
		j.json(item.Path+"api/json", &q)
		b.path = fmt.Sprintf("/job/chaos/%d", q.Executable.Number)
		return q.Executable.Number > 0
	})
	return b
}

func (b *jenkinsBuild) log() string {
	b.t.Helper()
	_, body := b.get(b.path + "/consoleText")
	return body
}

func (b *jenkinsBuild) result() string {
	b.t.Helper()
	var s struct {
		Building bool
		Result   string
	}
	b.json(b.path+"/api/json", &s)
	if s.Building {
		return ""
	}
	return s.Result
}

func (b *jenkinsBuild) says(what string) {
	b.t.Helper()
	waitUntil(b.t, 2*time.Minute, fmt.Sprintf("the build says %q", what), func() bool {
		if strings.Contains(b.log(), what) {
			return true
		}
		if r := b.result(); r != "" {
			b.t.Fatalf("the build ended %s without saying %q:\n%s", r, what, b.log())
		}
		return false
	})
}

var exitRe = regexp.MustCompile(`\(exit (-?\d+)\)`)

// ends waits for the build, and checks its result, and that only a success
// goes on to production.
func (b *jenkinsBuild) ends(want string, says ...string) string {
	b.t.Helper()
	got := ""
	waitUntil(b.t, 8*time.Minute, "the build of "+b.experiment+" ends", func() bool { got = b.result(); return got != "" })
	log := b.log()
	exit := 0
	if m := exitRe.FindAllStringSubmatch(log, -1); m != nil {
		exit, _ = strconv.Atoi(m[len(m)-1][1])
	}
	recordCommand([]string{"(Jenkins)", b.path, "EXPERIMENT=" + b.experiment, "→", got}, exit, log)
	if got != want {
		b.t.Fatalf("the build ended %s, want %s\n%s", got, want, log)
	}
	for _, s := range says {
		if !strings.Contains(log, s) {
			b.t.Fatalf("%q is missing in:\n%s", s, log)
		}
	}
	_, production, found := strings.Cut(log, "(Deploy to production)")
	if !found {
		b.t.Fatalf("no stage for production in:\n%s", log)
	}
	if went := !strings.Contains(production, `Stage "Deploy to production" skipped`); went != (want == "SUCCESS") {
		b.t.Fatalf("%s, and went to production: %v\n%s", got, went, log)
	}
	return log
}

// tests is what Jenkins read from the JUnit file.
func (b *jenkinsBuild) tests(passed, failed, skipped int) {
	b.t.Helper()
	var r struct{ PassCount, FailCount, SkipCount int }
	b.json(b.path+"/testReport/api/json", &r)
	if r.PassCount != passed || r.FailCount != failed || r.SkipCount != skipped {
		b.t.Fatalf("tests in Jenkins: %+v, want %d passed, %d failed, %d skipped", r, passed, failed, skipped)
	}
}

func TestJenkins(t *testing.T) {
	if storageKind != "jenkins" {
		t.Skip("E2E_SUITE=jenkins runs this")
	}
	_, _ = composeJenkins(append(os.Environ(), "CHAOS_JENKINS_TOKEN=x", "JENKINS_ADMIN_PASSWORD=x"), "down", "-v") // left over from an interrupted run
	startServer(t)
	account := signIn(t, "anna").pipeline("jenkins")
	t.Cleanup(func() {
		if os.Getenv("E2E_KEEP") == "" {
			jenkinsTestFile = "" // it is gone by now
			_, _ = composeJenkins(append(os.Environ(), "CHAOS_JENKINS_TOKEN=x", "JENKINS_ADMIN_PASSWORD=x"), "down", "-v")
		}
	})
	server := startJenkins(t, account.token)
	id := time.Now().Format("150405")
	noToxics := func(t *testing.T) {
		t.Helper()
		if tx := chaosToxics(t); len(tx) != 0 {
			t.Fatalf("toxics left: %v", tx)
		}
	}
	// runOf finds the run of a build: the app shows the address of the build.
	runOf := func(t *testing.T, b *jenkinsBuild) run {
		t.Helper()
		r := signIn(t, "emil").runOf("chaos:" + b.path[strings.LastIndex(b.path, "/")+1:] + ":payment-pod-kill")
		if r.RequestedBy != "jenkins" || r.BuildURL != jenkinsURL+b.path+"/" {
			t.Fatalf("%+v", r)
		}
		return r
	}
	on := func(t *testing.T) *controller { c := *server; c.t = t; return &c }

	serverScenario(t, "J01 the service holds → SUCCESS, on to production; test result, report and links in both directions", func(t *testing.T) {
		name := "holds-" + id
		signIn(t, "emil").experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: "+name, "duration: 45s", "duration: 20s")
		b := on(t).build(name)
		log := b.ends("SUCCESS", "Passed (exit 0)", "Chaos: passed")
		r := runOf(t, b)
		if !strings.Contains(log, "/runs/"+r.RunID) {
			t.Fatalf("no link to the run in:\n%s", log)
		}
		if strings.Contains(log, account.token) {
			t.Fatal("the token is in the log of the build")
		}
		b.tests(1, 0, 0)
		if code, report := b.get(b.path + "/artifact/reports/chaos.json"); code != 200 || !strings.Contains(report, `"runId": "`+r.RunID+`"`) {
			t.Fatalf("the report in Jenkins: %d %s", code, report)
		}
		noToxics(t)
	})

	serverScenario(t, "J02 the service has a weakness → FAILURE, nothing goes to production", func(t *testing.T) {
		name := "weak-" + id
		signIn(t, "emil").experiment("mesh-payments-latency.yaml", "name: mesh-payments-latency", "name: "+name)
		b := on(t).build(name)
		b.ends("FAILURE", "Failed (exit 1)", "Chaos: the service did not tolerate the fault")
		b.tests(0, 1, 0)
		noToxics(t)
	})

	serverScenario(t, "J03 somebody stops the build while the fault is on → ABORTED, the fault is undone before the build ends", func(t *testing.T) {
		name := "stopped-" + id
		signIn(t, "emil").experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: "+name, "duration: 45s", "duration: 9m")
		b := on(t).build(name)
		b.says("observing for")
		if tx := chaosToxics(t); len(tx) != 1 {
			t.Fatalf("expected exactly the toxic of this build, got %v", tx)
		}
		b.post(b.path + "/stop")
		b.ends("ABORTED", "aborted by jenkins")
		noToxics(t)
		if r := runOf(t, b); r.State != "Done" {
			t.Fatalf("%+v", r)
		}
	})

	serverScenario(t, "J04 no clear result: everything is stopped, or nobody saved this name → UNSTABLE, nothing goes to production", func(t *testing.T) {
		name := "refused-" + id
		a := signIn(t, "anna")
		a.experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: "+name)
		defer a.call("DELETE", "/api/killswitch", "", nil)
		if code := a.call("POST", "/api/killswitch", `{"reason":"site is down"}`, nil); code != 202 {
			t.Fatalf("stop everything = %d", code)
		}
		b := on(t).build(name)
		b.ends("UNSTABLE", "Rejected (exit 2)", "Chaos: no clear result (exit 2)")
		b.tests(0, 0, 1)
		on(t).build("nobody-saved-this-"+id).ends("UNSTABLE", "Chaos: no clear result (exit 3)")
		noToxics(t)
	})

	serverScenario(t, "J05 Jenkins is restarted in the middle of a build → the run ends as planned; the build is UNSTABLE, nothing goes to production", func(t *testing.T) {
		name := "restart-" + id
		signIn(t, "emil").experiment("mesh-reviews-latency.yaml", "name: mesh-reviews-latency", "name: "+name, "duration: 45s", "duration: 60s")
		b := on(t).build(name)
		b.says("observing for")
		dockerCmd(t, "restart", "-t", "20", "chaos-jenkins-e2e-jenkins-1")
		if tx := chaosToxics(t); len(tx) != 1 {
			t.Fatalf("the run must go on without Jenkins, got the toxics %v", tx)
		}
		b.ready()
		signIn(t, "emil").end(runOf(t, b).RunID, "Passed", 0, "")
		noToxics(t)
		b.ends("UNSTABLE", "Chaos: no clear result (exit -1)")
	})
}
