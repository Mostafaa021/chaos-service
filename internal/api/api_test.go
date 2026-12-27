package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

const pw = "correct horse battery"

type client struct {
	t      *testing.T
	h      http.Handler
	store  *memory.Store
	cfg    *safety.Config
	svc    *control.Service
	cookie *http.Cookie
}

func newClient(t *testing.T) *client {
	t.Helper()
	st := memory.New()
	limit := 0.01
	cfg := &safety.Config{
		Environments: map[string]safety.Environment{"mesh": {
			Toxiproxy:     safety.ToxiproxyConfig{URL: "http://toxiproxy.secret:8474", Proxies: []string{"payments", "orders"}},
			AllowedFaults: []string{"toxiproxy.latency"},
			Load:          &safety.TrafficConfig{StartLimit: 100, HardLimit: 1000, Targets: []safety.LoadTarget{{Name: "gateway", URL: "http://gateway.secret/work"}}},
			Kubernetes: safety.KubernetesConfig{Contexts: []string{"secret-context"}, Services: []safety.KubernetesService{
				{Name: "pay", Namespace: "shop", Selector: map[string]string{"app": "pay"}}}},
			Checks: safety.Checks{Services: []string{"gateway"}, Templates: []safety.CheckTemplate{
				{ID: "errors", Name: "Error rate", Query: `rate(x{service="$service"}[30s])`, Max: &limit}}},
		}},
		Guardrails: safety.Guardrails{MaxDuration: experiment.Duration(10 * time.Minute), MaxBlastRadiusPercent: 50, MaxTargets: 3,
			AllowedFaults: []string{"toxiproxy.latency", "docker.container-stop"}},
	}
	svc := &control.Service{Store: st, Config: cfg, Timings: control.DefaultTimings(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Plugins: func(name string) *plugins.Registry {
			env, _ := cfg.Env(name)
			return wiring.Registry(env, "", cfg.Guardrails.MaxDuration.D())
		}}
	acc := &control.Accounts{Store: st, Audit: svc.Audit, Cost: 4}
	for name, role := range map[string]string{"vera": "viewer", "emil": "engineer", "anna": "admin"} {
		if _, err := acc.CreateUser(context.Background(), "test", name, role, pw); err != nil {
			t.Fatal(err)
		}
	}
	s, err := New(Options{Service: svc, Accounts: acc, PublicURL: "https://chaos.example.com",
		AgentTokens: map[string]string{"mesh": strings.Repeat("a", 32)}})
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, h: s.Handler(), store: st, cfg: cfg, svc: svc}
}

// call sends a request; body may be nil, a string (sent as is) or a value (JSON).
func (c *client) call(method, path string, body any, headers ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	var b []byte
	switch v := body.(type) {
	case nil:
	case string:
		b = []byte(v)
	default:
		b, _ = json.Marshal(v)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

// want checks the status and, for errors, the code; it returns the decoded body.
func (c *client) want(w *httptest.ResponseRecorder, status int, code string) map[string]any {
	c.t.Helper()
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	if w.Code != status || code != "" && m["code"] != code {
		c.t.Fatalf("%d %s; want %d %s", w.Code, w.Body, status, code)
	}
	if status >= 400 && w.Header().Get("Content-Type") != "application/problem+json" {
		c.t.Fatalf("errors must be problem+json, got %q", w.Header().Get("Content-Type"))
	}
	return m
}

func (c *client) as(name string) *client {
	c.t.Helper()
	n := *c
	n.cookie = nil
	w := n.call("POST", "/api/login", map[string]string{"name": name, "password": pw})
	n.want(w, 200, "")
	n.cookie = w.Result().Cookies()[0]
	return &n
}

func latency(proxy string, change ...string) string {
	d := `{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"slow","team":"payments"},"spec":{"environment":"mesh",
	"target":{"kind":"toxiproxy"},"fault":{"type":"toxiproxy.latency","params":{"proxy":"` + proxy + `","latencyMs":2000}},
	"duration":"90s","steadyState":[{"name":"errors","query":"up","max":0.01}]}}`
	return strings.NewReplacer(change...).Replace(d)
}

func document(d string) string { return `{"document":` + d + `}` }

func TestSignInSessionAndSignOut(t *testing.T) {
	c := newClient(t)
	c.want(c.call("GET", "/api/me", nil), 401, "NOT_SIGNED_IN")
	c.want(c.call("POST", "/api/login", map[string]string{"name": "vera", "password": "nope"}), 401, "BAD_LOGIN")
	c.want(c.call("POST", "/api/login", map[string]string{"name": "nobody", "password": pw}), 401, "BAD_LOGIN")
	v := c.as("vera")
	if k := v.cookie; !k.HttpOnly || !k.Secure || k.SameSite != http.SameSiteStrictMode || k.Path != "/" {
		t.Fatalf("unsafe cookie %+v", k)
	}
	if me := v.want(v.call("GET", "/api/me", nil), 200, ""); me["name"] != "vera" || me["role"] != "viewer" || me["passwordHash"] != nil {
		t.Fatalf("%v", me)
	}
	v.want(v.call("POST", "/api/logout", nil), 204, "")
	v.want(v.call("GET", "/api/me", nil), 401, "NOT_SIGNED_IN") // the old cookie is worthless now
}

func TestSignInIsRateLimitedPerAccount(t *testing.T) {
	c := newClient(t)
	for range 5 {
		c.want(c.call("POST", "/api/login", map[string]string{"name": "vera", "password": "guess"}), 401, "BAD_LOGIN")
	}
	c.want(c.call("POST", "/api/login", map[string]string{"name": "VERA", "password": pw}), 429, "TOO_MANY_ATTEMPTS")
	c.as("emil") // others are not affected
}

// matrix is every call of the server and the least role that gets through
// (request-flows §3.2).
var matrix = []struct{ method, path, min string }{
	{"GET", "/api/me", "vera"}, {"GET", "/api/plugins", "vera"}, {"GET", "/api/environments", "vera"},
	{"GET", "/api/check-templates?environment=mesh", "vera"}, {"GET", "/api/experiments", "vera"}, {"GET", "/api/experiments/x", "vera"},
	{"GET", "/api/experiments/x/export", "vera"}, {"GET", "/api/runs", "vera"}, {"GET", "/api/runs/x", "vera"},
	{"GET", "/api/runs/x/report", "vera"}, {"GET", "/api/runs/x/events", "vera"}, {"GET", "/api/killswitch", "vera"},
	{"POST", "/api/killswitch", "vera"}, {"POST", "/api/me/password", "vera"},
	{"POST", "/api/experiments", "emil"}, {"PUT", "/api/experiments/x", "emil"}, {"POST", "/api/experiments/dry-run", "emil"}, {"POST", "/api/experiments/approvers", "emil"},
	{"POST", "/api/experiments/x/clone", "emil"}, {"POST", "/api/experiments/x/archive", "emil"}, {"POST", "/api/experiments/x/restore", "emil"},
	{"POST", "/api/runs", "emil"}, {"POST", "/api/runs/x/abort", "emil"}, {"POST", "/api/runs/x/retry-rollback", "emil"},
	{"GET", "/api/users", "anna"}, {"POST", "/api/users", "anna"}, {"PATCH", "/api/users/x", "anna"}, {"DELETE", "/api/killswitch", "anna"},
	{"PUT", "/api/environments/mesh/traffic-limit", "anna"}, {"GET", "/api/rules", "anna"}, {"PUT", "/api/environments/mesh/rules", "anna"},
	{"GET", "/api/teams", "anna"}, {"POST", "/api/teams", "anna"}, {"DELETE", "/api/teams/x", "anna"},
	{"PUT", "/api/users/x/team", "anna"}, {"PUT", "/api/owners", "anna"}, {"POST", "/api/runs/x/approval", "emil"},
	{"GET", "/api/schedules", "vera"}, {"POST", "/api/schedules", "emil"}, {"PUT", "/api/schedules/x", "emil"}, {"DELETE", "/api/schedules/x", "emil"},
	{"GET", "/api/audit", "vera"}, {"POST", "/api/users/x/token", "anna"},
}

func TestRolesDecideWhatIsAllowed(t *testing.T) {
	c := newClient(t)
	people := map[string]*client{"nobody": c, "vera": c.as("vera"), "emil": c.as("emil"), "anna": c.as("anna")}
	for _, tc := range matrix {
		allowed := false
		for _, who := range []string{"nobody", "vera", "emil", "anna"} {
			allowed = allowed || who == tc.min
			w := people[who].call(tc.method, tc.path, "{bad json") // refused before anything happens
			switch {
			case who == "nobody" && w.Code != 401:
				t.Errorf("%s %s without a session = %d", tc.method, tc.path, w.Code)
			case who != "nobody" && allowed == (w.Code == 403):
				t.Errorf("%s %s as %s = %d", tc.method, tc.path, who, w.Code)
			}
		}
	}
}

func TestOtherSitesCannotWrite(t *testing.T) {
	c := newClient(t).as("emil")
	body := `{"reason":"x"}`
	c.want(c.call("POST", "/api/killswitch", body, "Origin", "https://evil.example.com"), 403, "FORBIDDEN")
	c.want(c.call("POST", "/api/killswitch", body, "Origin", "http://chaos.example.com"), 403, "FORBIDDEN")
	c.want(c.call("POST", "/api/killswitch", body, "Sec-Fetch-Site", "cross-site"), 403, "FORBIDDEN")
	c.want(c.call("POST", "/api/killswitch", body, "Content-Type", "text/plain"), 415, "UNSUPPORTED_MEDIA_TYPE")
	if k, _ := c.store.KillSwitch(context.Background()); k.On {
		t.Fatal("a refused request changed something")
	}
	c.want(c.call("POST", "/api/killswitch", body, "Origin", "https://chaos.example.com", "Sec-Fetch-Site", "same-origin"), 202, "")
}

func TestExperimentLifecycle(t *testing.T) {
	c := newClient(t).as("emil")
	e := c.want(c.call("POST", "/api/experiments", document(latency("payments"))), 201, "")
	path := "/api/experiments/" + e["id"].(string)
	if e["version"] != 1.0 || e["updatedBy"] != "emil" || e["name"] != "slow" {
		t.Fatalf("%v", e)
	}
	v2 := `{"version":1,"document":` + latency("orders") + `}`
	if e = c.want(c.call("PUT", path, v2), 200, ""); e["version"] != 2.0 {
		t.Fatalf("%v", e)
	}
	c.want(c.call("PUT", path, v2), 409, "CONFLICT") // someone saved version 2 meanwhile
	c.want(c.call("PUT", path, document(latency("orders"))), 400, "BAD_REQUEST")
	if old := c.call("GET", path+"?version=1", nil).Body.String(); !strings.Contains(old, `"proxy":"payments"`) {
		t.Fatalf("version 1 must not change: %s", old)
	}

	x := c.call("GET", path+"/export", nil)
	if _, err := experiment.Parse(x.Body.Bytes()); err != nil || !strings.Contains(x.Body.String(), "proxy: orders") {
		t.Fatalf("the export must be a file chaosctl accepts: %v\n%s", err, x.Body)
	}
	imported := c.want(c.call("POST", "/api/experiments", x.Body.String(), "Content-Type", "application/yaml"), 201, "")
	if imported["id"] == e["id"] {
		t.Fatal("an import is a new experiment")
	}
	if n := c.want(c.call("POST", path+"/clone", nil), 201, ""); n["name"] != "slow-copy" {
		t.Fatalf("%v", n)
	}
	c.want(c.call("POST", path+"/archive", nil), 204, "")
	c.want(c.call("POST", "/api/runs", map[string]any{"experimentId": e["id"]}), 409, "CONFLICT")
	c.want(c.call("POST", path+"/restore", nil), 204, "")
	c.want(c.call("GET", "/api/experiments/none", nil), 404, "NOT_FOUND")
}

func TestBadExperimentsAreRefusedWithEveryReason(t *testing.T) {
	c := newClient(t).as("emil")
	for name, tc := range map[string]struct {
		doc    string
		status int
		code   string
	}{
		"typo":            {latency("payments", `"max"`, `"maxx"`), 422, "INVALID_PARAMS"},
		"not JSON inside": {`"text"`, 422, "INVALID_PARAMS"},
		"no document":     {`null`, 422, "INVALID_PARAMS"},
		"too long":        {latency("payments", "90s", "11m"), 422, "GUARDRAIL_EXCEEDED"},
		"bad params":      {latency("payments", "2000", "-1"), 422, "INVALID_PARAMS"},
		"environment":     {latency("payments", `"mesh"`, `"prod"`), 403, "ENV_NOT_ALLOWED"},
		"name too long":   {latency("payments", `"slow"`, `"`+strings.Repeat("n", 257)+`"`), 422, "INVALID_PARAMS"},
		"forbidden fault": {latency("payments", "toxiproxy.latency", "kubernetes.pod-kill"), 403, "FAULT_NOT_ALLOWED"},
	} {
		t.Run(name, func(t *testing.T) {
			c := *c
			c.t = t
			c.want(c.call("POST", "/api/experiments", document(tc.doc)), tc.status, tc.code)
			c.want(c.call("POST", "/api/experiments/dry-run", document(tc.doc)), tc.status, tc.code)
		})
	}
	p := c.want(c.call("POST", "/api/experiments", document(latency("payments", `"90s"`, `"0s"`, `"up"`, `""`))), 422, "INVALID_PARAMS")
	if list, _ := p["problems"].([]any); len(list) != 2 {
		t.Fatalf("both mistakes must be listed: %v", p)
	}
	c.want(c.call("POST", "/api/experiments", document(latency(strings.Repeat("p", 2<<20)))), 413, "TOO_LARGE")
	c.want(c.call("POST", "/api/experiments", latency("payments", "0.01", ".inf"), "Content-Type", "application/yaml"), 422, "INVALID_PARAMS")
}

func TestStartRules(t *testing.T) {
	c := newClient(t).as("emil")
	create := func(d string) string {
		return c.want(c.call("POST", "/api/experiments", document(d)), 201, "")["id"].(string)
	}
	pay, ord := create(latency("payments")), create(latency("orders"))
	start := func(id, key string) *httptest.ResponseRecorder {
		return c.call("POST", "/api/runs", map[string]any{"experimentId": id}, "Idempotency-Key", key)
	}
	r1 := c.want(start(pay, "k1"), 201, "")
	if again := c.want(start(pay, "k1"), 200, ""); again["runId"] != r1["runId"] {
		t.Fatalf("one key, two runs: %v %v", r1, again)
	}
	c.want(start(ord, "k1"), 409, "CONFLICT") // a used key never answers with another experiment's run
	c.want(start(pay, "k2"), 409, "TARGET_BUSY")
	r2 := c.want(start(ord, ""), 201, "")
	if v := c.want(c.call("GET", "/api/runs/"+r2["runId"].(string), nil), 200, ""); v["queuePosition"] != 1.0 || v["status"] != "Pending" {
		t.Fatalf("%v", v)
	}
	if a := c.want(c.call("POST", "/api/runs/"+r1["runId"].(string)+"/abort", `{"reason":"never\nmind"}`), 202, ""); a["status"] != "Cancelled" || a["reason"] != "aborted by emil: never mind" {
		t.Fatalf("%v", a)
	}
	c.want(start(pay, "k3"), 201, "") // aborting freed the target
	c.want(c.call("POST", "/api/runs/"+r1["runId"].(string)+"/retry-rollback", nil), 409, "CONFLICT")

	c.want(c.call("POST", "/api/killswitch", `{"reason":" "}`), 422, "REASON_REQUIRED")
	c.want(c.call("POST", "/api/killswitch", `{"reason":"site down"}`), 202, "")
	c.want(start(ord, "k4"), 423, "KILL_SWITCH_ACTIVE")
	c.want(c.call("POST", "/api/experiments/dry-run", document(latency("orders"))), 423, "KILL_SWITCH_ACTIVE")
	c.want(c.call("DELETE", "/api/killswitch", nil), 403, "FORBIDDEN")
	a := c.as("anna")
	a.want(a.call("DELETE", "/api/killswitch", nil), 200, "")
	c.want(start(ord, "k4"), 201, "") // a refused start does not use up its key
	c.want(c.call("GET", "/api/runs?state=odd", nil), 400, "BAD_REQUEST")
	c.want(c.call("GET", "/api/runs?limit=0", nil), 400, "BAD_REQUEST")
}

// A double click sends one request twice. The second must get the run of the
// first, also in the moment when the target is locked and the run not yet queued.
func TestTheSameStartSentTwiceAtOnceIsOneRun(t *testing.T) {
	c := newClient(t).as("emil")
	id := c.want(c.call("POST", "/api/experiments", document(latency("payments"))), 201, "")["id"].(string)
	ctx := context.Background()
	exp, err := experiment.Parse([]byte(latency("payments")))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := c.store.TryLock(ctx, safety.TargetKey(exp), "r-first", time.Hour); err != nil || !ok {
		t.Fatal(ok, err)
	}
	time.AfterFunc(100*time.Millisecond, func() {
		_, _, _ = c.store.Enqueue(ctx, storage.Job{RunID: "r-first", Kind: storage.JobRun, ExperimentID: id, ExperimentVersion: 1, Environment: "mesh", IdempotencyKey: "click"})
	})
	r := c.want(c.call("POST", "/api/runs", map[string]any{"experimentId": id}, "Idempotency-Key", "click"), 200, "")
	if r["runId"] != "r-first" {
		t.Fatalf("%v", r)
	}
	c.want(c.call("POST", "/api/runs", map[string]any{"experimentId": id, "version": 2}, "Idempotency-Key", "click"), 409, "CONFLICT")
}

func TestWhatTheEditorNeeds(t *testing.T) {
	c := newClient(t).as("vera")
	env := c.call("GET", "/api/environments", nil).Body.String()
	if strings.Contains(env, "secret") || !strings.Contains(env, `"payments"`) || !strings.Contains(env, `"maxDuration":"10m0s"`) || !strings.Contains(env, `"agentConnected":false`) ||
		!strings.Contains(env, `"allowedFaults":["toxiproxy.latency"]`) || !strings.Contains(env, `{"name":"pay","namespace":"shop","selector":{"app":"pay"}}`) {
		t.Fatal(env)
	}
	ch := c.want(c.call("GET", "/api/check-templates?environment=mesh", nil), 200, "")
	q := ch["templates"].([]any)[0].(map[string]any)["queries"].(map[string]any)["gateway"]
	if q != `rate(x{service="gateway"}[30s])` {
		t.Fatal(q)
	}
	c.want(c.call("GET", "/api/check-templates?environment=nope", nil), 404, "NOT_FOUND")
	if p := c.call("GET", "/api/plugins", nil).Body.String(); !strings.Contains(p, `"latencyMs"`) || !strings.Contains(p, `"allowed":false`) {
		t.Fatal(p)
	}
}

func withTraffic(rate string) string {
	return latency("payments", `"duration":"90s"`, `"duration":"90s","load":{"type":"k6","params":{"target":"gateway","pattern":"steady","rate":`+rate+`}}`)
}

func TestTrafficLimitIsChangedInTheAppAndCountsAtOnce(t *testing.T) {
	c := newClient(t)
	anna, emil := c.as("anna"), c.as("emil")
	traffic := func() map[string]any {
		m := emil.want(emil.call("GET", "/api/environments", nil), 200, "")
		return m["environments"].([]any)[0].(map[string]any)["traffic"].(map[string]any)
	}
	if tr := traffic(); tr["limit"] != 100.0 || tr["hardLimit"] != 1000.0 || tr["version"] != 0.0 || tr["targets"].([]any)[0] != "gateway" {
		t.Fatalf("%v", tr)
	}
	emil.want(emil.call("POST", "/api/experiments", document(withTraffic("300"))), 422, "GUARDRAIL_EXCEEDED")

	const path = "/api/environments/mesh/traffic-limit"
	anna.want(anna.call("PUT", path, map[string]int{"limit": 300, "version": 0}), 200, "")
	if tr := traffic(); tr["limit"] != 300.0 || tr["previous"] != 100.0 || tr["updatedBy"] != "anna" || tr["version"] != 1.0 {
		t.Fatalf("%v", tr)
	}
	e := emil.want(emil.call("POST", "/api/experiments", document(withTraffic("300"))), 201, "")

	anna.want(anna.call("PUT", path, map[string]int{"limit": 50, "version": 0}), 409, "CONFLICT")
	anna.want(anna.call("PUT", path, map[string]int{"limit": 1001, "version": 1}), 422, "GUARDRAIL_EXCEEDED")
	anna.want(anna.call("PUT", path, map[string]int{"limit": -1, "version": 1}), 422, "GUARDRAIL_EXCEEDED")
	anna.want(anna.call("PUT", path, map[string]int{"limit": 5}), 400, "BAD_REQUEST")
	anna.want(anna.call("PUT", "/api/environments/nope/traffic-limit", map[string]int{"limit": 5, "version": 0}), 404, "NOT_FOUND")

	// Lowered: what was saved before may not start any more. 0 = none at all.
	anna.want(anna.call("PUT", path, map[string]int{"limit": 0, "version": 1}), 200, "")
	p := emil.want(emil.call("POST", "/api/runs", map[string]any{"experimentId": e["id"]}), 422, "GUARDRAIL_EXCEEDED")
	if !strings.Contains(p["detail"].(string), "switched off") {
		t.Fatal(p)
	}
	log, err := c.store.ListAudit(context.Background(), storage.AuditFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var changes []string
	for _, a := range log {
		if a.Action == "traffic.limit" {
			changes = append(changes, a.User+" "+a.Object+" "+a.Detail)
		}
	}
	if strings.Join(changes, "; ") != "anna mesh 300 -> 0 requests/s; anna mesh 100 -> 300 requests/s" {
		t.Fatalf("%q", changes)
	}
}

func TestUserManagement(t *testing.T) {
	c := newClient(t)
	a, v := c.as("anna"), c.as("vera")
	a.want(a.call("POST", "/api/users", map[string]string{"name": "omar", "role": "engineer", "password": "short"}), 422, "INVALID_ACCOUNT")
	a.want(a.call("POST", "/api/users", map[string]string{"name": "o mar", "role": "engineer", "password": pw}), 422, "INVALID_ACCOUNT")
	a.want(a.call("POST", "/api/users", map[string]string{"name": "omar", "role": "root", "password": pw}), 422, "INVALID_ACCOUNT")
	a.want(a.call("POST", "/api/users", map[string]string{"name": "Vera", "role": "viewer", "password": pw}), 409, "CONFLICT")
	a.want(a.call("PATCH", "/api/users/vera", `{"role":"engineer"}`), 200, "")
	if me := v.want(v.call("GET", "/api/me", nil), 200, ""); me["role"] != "engineer" {
		t.Fatal("a new role applies at once, also to open sessions")
	}
	a.want(a.call("PATCH", "/api/users/anna", `{"role":"viewer"}`), 422, "INVALID_ACCOUNT")
	a.want(a.call("PATCH", "/api/users/anna", `{"disabled":true}`), 422, "INVALID_ACCOUNT")
	a.want(a.call("PATCH", "/api/users/vera", `{"disabled":true}`), 200, "")
	v.want(v.call("GET", "/api/me", nil), 401, "NOT_SIGNED_IN")
	c.want(c.call("POST", "/api/login", map[string]string{"name": "vera", "password": pw}), 401, "BAD_LOGIN")

	e := c.as("emil")
	e.want(e.call("POST", "/api/me/password", map[string]string{"current": "wrong", "new": "another long one"}), 422, "BAD_LOGIN")
	e.want(e.call("POST", "/api/me/password", map[string]string{"current": pw, "new": "another long one"}), 204, "")
	e.want(e.call("GET", "/api/me", nil), 401, "NOT_SIGNED_IN")
	c.want(c.call("POST", "/api/login", map[string]string{"name": "emil", "password": "another long one"}), 200, "")
}

func TestUnsafeSetupsAreRefused(t *testing.T) {
	good := strings.Repeat("a", 32)
	for name, o := range map[string]Options{
		"http":        {PublicURL: "http://chaos.example.com"},
		"no scheme":   {PublicURL: "chaos.example.com"},
		"empty":       {PublicURL: ""},
		"path":        {PublicURL: "https://example.com/chaos"},
		"short token": {PublicURL: "http://localhost:8088", AgentTokens: map[string]string{"mesh": "short"}},
		"same token":  {PublicURL: "http://localhost:8088", AgentTokens: map[string]string{"mesh": good, "other": good}},
	} {
		o.Service, o.Accounts = &control.Service{}, &control.Accounts{}
		if _, err := New(o); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if _, err := New(Options{Service: &control.Service{}, PublicURL: "http://localhost:8088", AgentTokens: map[string]string{"mesh": good}}); err != nil {
		t.Error(err)
	}
}

func TestHealthNeedsNoSession(t *testing.T) {
	c := newClient(t)
	for _, p := range []string{"/healthz", "/readyz"} {
		if w := c.call("GET", p, nil); w.Code != 200 {
			t.Errorf("%s = %d", p, w.Code)
		}
	}
	c.want(c.call("GET", "/other", nil), 404, "NOT_FOUND")
}
