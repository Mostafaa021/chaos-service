package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// machine is a client that works with a token instead of a cookie.
type machine struct {
	*client
	token string
}

func (m machine) call(method, path string, body any) map[string]any {
	m.t.Helper()
	w := m.client.call(method, path, body, "Authorization", "Bearer "+m.token)
	out := m.want(w, w.Code, "")
	if out == nil {
		out = map[string]any{"list": w.Body.String()}
	}
	out["http"] = w.Code
	return out
}

func (m machine) start(experiment any, more ...string) map[string]any {
	m.t.Helper()
	body := map[string]any{"experimentId": experiment}
	if len(more) > 0 {
		body["buildUrl"] = more[0]
	}
	return m.call("POST", "/api/runs", body)
}

// pipeline adds the account of a pipeline and gives it a token.
func (c *client) pipeline(admin *client, name string) machine {
	c.t.Helper()
	admin.want(admin.call("POST", "/api/users", map[string]string{"name": name, "role": "pipeline"}), 201, "")
	return machine{&client{t: c.t, h: c.h, store: c.store, cfg: c.cfg, svc: c.svc}, c.token(admin, name)}
}

func (c *client) token(admin *client, name string) string {
	c.t.Helper()
	return admin.want(admin.call("POST", "/api/users/"+name+"/token", map[string]int{"days": 90}), 201, "")["token"].(string)
}

func (c *client) save(doc string) string {
	c.t.Helper()
	return c.want(c.call("POST", "/api/experiments", document(doc)), 201, "")["id"].(string)
}

// Whatever is added to the server later stays closed for a pipeline, until
// somebody opens it on purpose.
func TestAPipelineMayOnlyStartWatchAndEndRuns(t *testing.T) {
	c := newClient(t)
	jenkins := c.pipeline(c.as("anna"), "jenkins")
	open := []string{"GET /api/experiments", "GET /api/runs", "POST /api/runs", "GET /api/runs/x", "GET /api/runs/x/report", "GET /api/runs/x/events", "POST /api/runs/x/abort"}
	for _, tc := range matrix {
		call := tc.method + " " + tc.path
		got := jenkins.call(tc.method, tc.path, "{}")
		if refused := got["http"] == 403; refused == slices.Contains(open, call) {
			t.Errorf("%s: %v", call, got)
		}
	}
	if got := jenkins.call("GET", "/agent/claim", nil); got["http"] == 200 {
		t.Error("the token of a pipeline is not one of an agent")
	}
}

func TestAPipelineRunsASavedExperimentAndLinksToItsBuild(t *testing.T) {
	c := newClient(t)
	jenkins := c.pipeline(c.as("anna"), "jenkins")
	id := c.as("emil").save(latency("payments"))
	r := jenkins.start(id, "https://jenkins.example.com/job/pay/7/")
	if r["http"] != 201 || r["requestedBy"] != "jenkins" || r["buildUrl"] != "https://jenkins.example.com/job/pay/7/" {
		t.Fatal(r)
	}
	if got := jenkins.call("GET", "/api/runs/"+r["runId"].(string), nil); got["state"] != "Pending" {
		t.Fatal(got)
	}
	for _, bad := range []string{"javascript:alert(1)", "jenkins/7", "https://user:pass@jenkins.example.com/7", "https://" + strings.Repeat("a", 1000), "file:///etc/passwd"} {
		if got := jenkins.start(id, bad); got["http"] != 422 {
			t.Errorf("%.40s: %v", bad, got)
		}
	}
}

func TestAPipelineEndsOnlyItsOwnRuns(t *testing.T) {
	c := newClient(t)
	a, e := c.as("anna"), c.as("emil")
	jenkins, other := c.pipeline(a, "jenkins"), c.pipeline(a, "other")
	theirs := e.startRun(latency("orders"))["runId"].(string)
	mine := jenkins.start(e.save(latency("payments")))["runId"].(string)
	for who, m := range map[string]machine{theirs: jenkins, mine: other} {
		if got := m.call("POST", "/api/runs/"+who+"/abort", "{}"); got["http"] != 403 {
			t.Error(got)
		}
	}
	if got := jenkins.call("POST", "/api/runs/"+mine+"/abort", `{"reason":"build stopped"}`); got["status"] != "Cancelled" || got["reason"] != "aborted by jenkins: build stopped" {
		t.Error(got)
	}
	if got := jenkins.call("POST", "/api/runs/none/abort", "{}"); got["http"] != 404 {
		t.Error(got)
	}
}

func TestTheRunOfAKeyIsFound(t *testing.T) {
	c := newClient(t)
	jenkins := c.pipeline(c.as("anna"), "jenkins")
	id := c.as("emil").save(latency("payments"))
	if got := jenkins.call("GET", "/api/runs?key=pay:7", nil)["list"]; strings.TrimSpace(got.(string)) != "[]" {
		t.Fatal(got)
	}
	w := jenkins.client.call("POST", "/api/runs", map[string]any{"experimentId": id}, "Authorization", "Bearer "+jenkins.token, "Idempotency-Key", "pay:7")
	run := jenkins.want(w, 201, "")["runId"].(string)
	if got := jenkins.call("GET", "/api/runs?key=pay:7", nil)["list"].(string); !strings.Contains(got, run) {
		t.Fatal(got)
	}
	if got := jenkins.call("GET", "/api/runs?key=", nil)["list"]; strings.TrimSpace(got.(string)) != "[]" {
		t.Fatalf("runs without a key belong to no key: %v", got)
	}
}

func TestTheTokenOfAPipeline(t *testing.T) {
	c := newClient(t)
	a := c.as("anna")
	jenkins := c.pipeline(a, "jenkins")
	if !strings.HasPrefix(jenkins.token, "chaos_") || len(jenkins.token) < 40 {
		t.Fatal("a token must be long, and easy to recognise")
	}
	list := a.call("GET", "/api/users", nil).Body.String()
	if strings.Contains(list, jenkins.token) || strings.Count(list, "tokenUntil") != 1 {
		t.Fatalf("the list shows until when, for pipelines only, and never the token: %s", list)
	}
	works := func(m machine) bool { return m.call("GET", "/api/experiments", nil)["http"] == 200 }
	if !works(jenkins) {
		t.Fatal("it must work")
	}
	next := machine{jenkins.client, c.token(a, "jenkins")}
	if works(jenkins) || !works(next) {
		t.Fatal("a new token replaces the old one at once")
	}
	if got := jenkins.call("GET", "/api/experiments", nil); got["code"] != "BAD_TOKEN" {
		t.Fatal(got)
	}
	a.want(a.call("PATCH", "/api/users/jenkins", `{"disabled":true}`), 200, "")
	a.want(a.call("POST", "/api/users/jenkins/token", `{"days":90}`), 422, "INVALID_ACCOUNT")
	a.want(a.call("PATCH", "/api/users/jenkins", `{"disabled":false}`), 200, "")
	if works(next) {
		t.Fatal("who was disabled needs a new token")
	}
	last := machine{jenkins.client, c.token(a, "jenkins")}
	c.store.Advance(91 * 24 * time.Hour)
	if works(last) {
		t.Fatal("a token ends")
	}
}

func TestTokensAndSessionsAreNotInterchangeable(t *testing.T) {
	c := newClient(t)
	e := c.as("emil")
	jenkins := c.pipeline(c.as("anna"), "jenkins")
	// A session that somebody stole from a browser doesn't work as a token.
	w := c.call("GET", "/api/experiments", nil, "Authorization", "Bearer "+e.cookie.Value)
	c.want(w, 401, "BAD_TOKEN")
	cookie := *e.cookie
	cookie.Value = jenkins.token
	e.cookie = &cookie
	e.want(e.call("GET", "/api/experiments", nil), 401, "NOT_SIGNED_IN")
}

func TestThePipelineAccountHasNoPassword(t *testing.T) {
	c := newClient(t)
	a := c.as("anna")
	c.pipeline(a, "jenkins")
	// "no such user" is what an unknown name is compared with.
	for _, guess := range []string{"", "no such user", pw} {
		c.want(c.call("POST", "/api/login", map[string]string{"name": "jenkins", "password": guess}), 401, "BAD_LOGIN")
	}
	for what, body := range map[string]string{"a password": `{"password":"` + pw + `"}`, "another role": `{"role":"admin"}`} {
		if m := a.want(a.call("PATCH", "/api/users/jenkins", body), 422, "INVALID_ACCOUNT"); m["detail"] == "" {
			t.Error(what)
		}
	}
	a.want(a.call("POST", "/api/users", map[string]string{"name": "other", "role": "pipeline", "password": pw}), 422, "INVALID_ACCOUNT")
	a.want(a.call("PATCH", "/api/users/emil", `{"role":"pipeline"}`), 422, "INVALID_ACCOUNT")
	a.want(a.call("POST", "/api/users/emil/token", `{"days":90}`), 422, "INVALID_ACCOUNT")
	a.want(a.call("POST", "/api/users/nobody/token", `{"days":90}`), 404, "NOT_FOUND")
	for _, days := range []string{"0", "-1", "367"} {
		a.want(a.call("POST", "/api/users/jenkins/token", `{"days":`+days+`}`), 422, "INVALID_ACCOUNT")
	}
}

func TestAPipelineCantWaitForAnApproval(t *testing.T) {
	w := withTeams(t) // payments belongs to Money
	jenkins := w.pipeline(w.client, "jenkins")
	id := w.nora.save(latency("payments"))
	if got := jenkins.start(id); got["code"] != "NEEDS_APPROVAL" || !strings.Contains(got["detail"].(string), "team Money") {
		t.Fatal(got)
	}
	w.member("jenkins", "Money")
	r := jenkins.start(id)
	if r["status"] != "Pending" {
		t.Fatal(r)
	}
	if got := w.claim(); got != r["runId"] {
		t.Fatal("the team of the pipeline counts when an agent takes the run, too")
	}
}

// Without this, somebody outside the team could change what the pipeline starts.
func TestAPipelineDoesntStartWhatAnOutsiderChanged(t *testing.T) {
	w := withTeams(t)
	jenkins := w.pipeline(w.client, "jenkins")
	w.member("jenkins", "Money")
	id := w.nora.save(latency("payments"))
	change := func(c *client, version string) {
		c.want(c.call("PUT", "/api/experiments/"+id, `{"version":`+version+`,"document":`+latency("payments", "2000", "4000")+"}"), 200, "")
	}
	change(w.emil, "1") // of another team
	if got := jenkins.start(id); got["code"] != "NEEDS_APPROVAL" || !strings.Contains(got["detail"].(string), "emil changed") {
		t.Fatal(got)
	}
	change(w.nora, "2")
	if got := jenkins.start(id); got["http"] != 201 {
		t.Fatal(got)
	}
}

func TestAPipelineNeverApproves(t *testing.T) {
	w := withTeams(t)
	jenkins := w.pipeline(w.client, "jenkins")
	w.member("jenkins", "Money")
	r := w.emil.startRun(latency("payments"))
	if got := jenkins.call("POST", "/api/runs/"+r["runId"].(string)+"/approval", `{"team":"Money","approved":true}`); got["http"] != 403 {
		t.Fatal(got)
	}
	if may := control.MayAnswer(storage.User{Name: "jenkins", Role: control.RolePipeline, Team: "Money"}, storage.Job{State: storage.JobWaitingApproval, Approvals: []storage.Approval{{Team: "Money"}}}); len(may) != 0 {
		t.Fatal(may)
	}
}
