package api

import (
	"context"
	"strings"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

const rulesPath = "/api/environments/mesh/rules"

func rules(version int, r map[string]any) map[string]any {
	return map[string]any{"version": version, "rules": r}
}

func TestSafetyRulesAreSetInTheAppAndCountAtOnce(t *testing.T) {
	c := newClient(t)
	anna, emil := c.as("anna"), c.as("emil")
	mesh := func() map[string]any {
		return emil.want(emil.call("GET", "/api/environments", nil), 200, "")["environments"].([]any)[0].(map[string]any)
	}
	if l := mesh()["limits"].(map[string]any); l["maxDuration"] != "10m0s" || l["maxBlastRadiusPercent"] != 50.0 || l["maxTargets"] != 3.0 {
		t.Fatal(l)
	}
	saved := emil.want(emil.call("POST", "/api/experiments", document(latency("orders"))), 201, "") // 90 seconds

	set := anna.want(anna.call("PUT", rulesPath, rules(0, map[string]any{"maxDuration": "1m", "maxTargets": 1})), 200, "")
	if set["version"] != 1.0 || set["updatedBy"] != "anna" || set["rules"].(map[string]any)["maxDuration"] != "1m0s" {
		t.Fatal(set)
	}
	if l := mesh()["limits"].(map[string]any); l["maxDuration"] != "1m0s" || l["maxBlastRadiusPercent"] != 50.0 || l["maxTargets"] != 1.0 {
		t.Fatal(l)
	}
	// What was saved before may not start any more, and nothing like it can be saved.
	emil.want(emil.call("POST", "/api/runs", map[string]any{"experimentId": saved["id"]}), 422, "GUARDRAIL_EXCEEDED")
	emil.want(emil.call("POST", "/api/experiments", document(latency("orders"))), 422, "GUARDRAIL_EXCEEDED")
	emil.want(emil.call("POST", "/api/experiments/dry-run", document(latency("orders"))), 422, "GUARDRAIL_EXCEEDED")

	anna.want(anna.call("PUT", rulesPath, rules(1, map[string]any{"blockedFaults": []string{"toxiproxy.latency"}})), 200, "")
	if f := mesh()["allowedFaults"].([]any); len(f) != 0 {
		t.Fatal(f)
	}
	emil.want(emil.call("POST", "/api/runs", map[string]any{"experimentId": saved["id"]}), 403, "FAULT_NOT_ALLOWED")

	anna.want(anna.call("PUT", rulesPath, rules(2, map[string]any{})), 200, "") // as in the file again
	emil.want(emil.call("POST", "/api/runs", map[string]any{"experimentId": saved["id"]}), 201, "")

	log, err := c.store.ListAudit(context.Background(), storage.AuditFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var changes []string
	for _, a := range log {
		if a.Action == "rules.change" {
			changes = append(changes, a.User+" "+a.Object+" "+a.Detail)
		}
	}
	if want := "anna mesh faults switched off: toxiproxy.latency -> none" +
		"|anna mesh longest run: 1m0s -> settings file; most targets: 1 -> settings file; faults switched off: none -> toxiproxy.latency" +
		"|anna mesh longest run: settings file -> 1m0s; most targets: settings file -> 1"; strings.Join(changes, "|") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(changes, "|"), want)
	}
}

func TestSafetyRulesThatCantBeSetChangeNothing(t *testing.T) {
	c := newClient(t)
	anna := c.as("anna")
	anna.want(anna.call("PUT", rulesPath, rules(0, map[string]any{"maxTargets": 2})), 200, "")
	for name, tc := range map[string]struct {
		body   any
		status int
		code   string
	}{
		"looser than the file":      {rules(1, map[string]any{"maxTargets": 4}), 422, "INVALID_PARAMS"},
		"not allowed in the file":   {rules(1, map[string]any{"blockedFaults": []string{"docker.container-stop"}}), 422, "INVALID_PARAMS"},
		"not a duration":            {rules(1, map[string]any{"maxDuration": "ten minutes"}), 422, "INVALID_PARAMS"},
		"a limit of nothing":        {rules(1, map[string]any{"maxTargets": 0}), 422, "INVALID_PARAMS"},
		"an unknown rule":           {rules(1, map[string]any{"maxCost": 1}), 422, "INVALID_PARAMS"},
		"someone else was faster":   {rules(0, map[string]any{"maxTargets": 1}), 409, "CONFLICT"},
		"without the version shown": {map[string]any{"rules": map[string]any{}}, 400, "BAD_REQUEST"},
		"without rules":             {map[string]any{"version": 1}, 400, "BAD_REQUEST"},
		"rules that are null":       {`{"version":1,"rules":null}`, 400, "BAD_REQUEST"},
	} {
		t.Run(name, func(t *testing.T) {
			c := *anna
			c.t = t
			c.want(c.call("PUT", rulesPath, tc.body), tc.status, tc.code)
		})
	}
	anna.want(anna.call("PUT", "/api/environments/nope/rules", rules(0, map[string]any{})), 404, "NOT_FOUND")
	all, err := c.store.Rules(context.Background())
	if err != nil || len(all) != 1 || all[0].Version != 1 || string(all[0].Rules) != `{"maxTargets":2}` {
		t.Fatalf("%+v %v", all, err)
	}
}

func TestAnAdministratorSeesTheFileAndWhatWasSet(t *testing.T) {
	w, _ := withWindow(t)
	w.want(w.call("PUT", rulesPath, rules(0, map[string]any{"maxBlastRadiusPercent": 10})), 200, "")
	body := w.call("GET", "/api/rules", nil).Body.String()
	for _, want := range []string{`"environment":"mesh"`, `"file":{"maxDuration":"10m0s","maxBlastRadiusPercent":50,"maxTargets":3,"allowedFaults":["toxiproxy.latency"],"windows":{"timezone":"UTC"`,
		`"rules":{"maxBlastRadiusPercent":10}`, `"version":1`, `"updatedBy":"anna"`} {
		if !strings.Contains(body, want) {
			t.Errorf("%s is missing in %s", want, body)
		}
	}
	// The file has hours, so nobody can change them here.
	p := w.want(w.call("PUT", rulesPath, rules(1, map[string]any{"windows": map[string]any{"timezone": "UTC",
		"open": []any{map[string]any{"days": []string{"mon"}, "from": "08:00", "to": "18:00"}}}})), 422, "INVALID_PARAMS")
	if !strings.Contains(p["detail"].(string), "settings file sets the opening hours") {
		t.Fatal(p)
	}
}

func TestOpeningHoursSetInTheAppCount(t *testing.T) {
	w, clock := withWindow(t)
	env := w.cfg.Environments["mesh"]
	env.Windows = nil // not in the file
	w.cfg.Environments["mesh"] = env
	clock("20:00")
	w.emil.startRun(latency("orders"))

	hours := map[string]any{"windows": map[string]any{"timezone": "UTC", "open": []any{map[string]any{"days": []string{"wed"}, "from": "08:00", "to": "18:00"}}}}
	w.want(w.call("PUT", rulesPath, rules(0, hours)), 200, "")
	if id := w.claim(); id != "" {
		t.Fatal("a run that waited must be checked again:", id)
	}
	id := w.emil.want(w.emil.call("POST", "/api/experiments", document(latency("orders"))), 201, "")["id"]
	w.emil.want(w.emil.call("POST", "/api/runs", map[string]any{"experimentId": id}), 409, "OUTSIDE_WINDOW")
	m := w.vera.want(w.vera.call("GET", "/api/environments", nil), 200, "")["environments"].([]any)[0].(map[string]any)["windows"].(map[string]any)
	if m["openNow"] != false || m["opensAt"] != "2026-12-30T08:00:00Z" {
		t.Fatal(m)
	}
	clock("12:00")
	w.emil.want(w.emil.call("POST", "/api/runs", map[string]any{"experimentId": id}), 201, "")
}

func TestTheAgentIsToldTheMostTargets(t *testing.T) {
	c := newClient(t)
	anna := c.as("anna")
	anna.want(anna.call("PUT", rulesPath, rules(0, map[string]any{"maxTargets": 1})), 200, "")
	anna.startRun(latency("orders"))
	a, err := c.svc.Claim(context.Background(), "mesh", "a1", storage.JobRun)
	if err != nil || a == nil || a.MaxTargets != 1 {
		t.Fatalf("%+v %v", a, err)
	}
}

// A newer server may have stored a rule that this one doesn't know.
func TestARuleThatCantBeReadStopsNewRuns(t *testing.T) {
	c := newClient(t)
	emil := c.as("emil")
	saved := emil.want(emil.call("POST", "/api/experiments", document(latency("orders"))), 201, "")
	if _, err := c.store.SetRules(context.Background(), 0, storage.EnvironmentRules{Environment: "mesh", Rules: []byte(`{"maxCostPerDay":5}`), UpdatedBy: "anna"}); err != nil {
		t.Fatal(err)
	}
	emil.want(emil.call("POST", "/api/runs", map[string]any{"experimentId": saved["id"]}), 503, "UNAVAILABLE")
	if runs, err := c.store.ListJobs(context.Background(), storage.JobFilter{Limit: 5}); err != nil || len(runs) != 0 {
		t.Fatalf("a run was stored: %v %v", runs, err)
	}
}
