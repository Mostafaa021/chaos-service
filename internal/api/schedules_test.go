package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

func schedule(version int, change map[string]any, experiments ...any) map[string]any {
	plan := map[string]any{"experiments": experiments, "days": []string{"mon", "wed"}, "from": "10:00", "timezone": "Africa/Cairo"}
	for k, v := range change {
		plan[k] = v
	}
	return map[string]any{"name": "Weekly orders", "on": true, "plan": plan, "version": version}
}

func (c *client) schedules() (out []map[string]any) {
	c.t.Helper()
	w := c.call("GET", "/api/schedules", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
		c.t.Fatal(w.Code, err)
	}
	return out
}

func TestSchedulesAreCreatedChangedAndDeleted(t *testing.T) {
	c := newClient(t)
	emil, anna, vera := c.as("emil"), c.as("anna"), c.as("vera")
	id := emil.want(emil.call("POST", "/api/experiments", document(latency("orders"))), 201, "")["id"]
	if len(vera.schedules()) != 0 {
		t.Fatal("none yet")
	}
	s := emil.want(emil.call("POST", "/api/schedules", schedule(0, nil, id)), 201, "")
	if s["version"] != 1.0 || s["savedBy"] != "emil" || s["on"] != true || s["nextFrom"] == nil || s["nextFrom"] != s["nextTo"] || s["last"] != nil {
		t.Fatal(s)
	}
	path := "/api/schedules/" + s["id"].(string)
	vera.want(vera.call("POST", "/api/schedules", schedule(0, nil, id)), 403, "FORBIDDEN")
	vera.want(vera.call("PUT", path, schedule(1, nil, id)), 403, "FORBIDDEN")
	vera.want(vera.call("DELETE", path, nil), 403, "FORBIDDEN")

	// A surprise: the app says between which times, and never when exactly.
	s = anna.want(anna.call("PUT", path, schedule(1, map[string]any{"to": "16:00"}, id)), 200, "")
	if s["version"] != 2.0 || s["savedBy"] != "anna" || s["nextFrom"] == s["nextTo"] {
		t.Fatal(s)
	}
	stored, err := c.store.GetSchedule(context.Background(), s["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if body := vera.call("GET", "/api/schedules", nil).Body.String(); strings.Contains(body, stored.NextAt.Format("15:04:05")) && stored.NextAt.Second() != 0 {
		t.Fatalf("this tells when it starts: %s", body)
	}
	emil.want(emil.call("PUT", path, schedule(1, nil, id)), 409, "CONFLICT") // did not see the change
	emil.want(emil.call("PUT", "/api/schedules/s-nothing", schedule(1, nil, id)), 404, "NOT_FOUND")
	emil.want(emil.call("POST", "/api/schedules", schedule(0, map[string]any{"days": []string{}}, id)), 422, "INVALID_PARAMS")

	// The experiment stays as long as a schedule needs it.
	archive := "/api/experiments/" + id.(string) + "/archive"
	if p := emil.want(emil.call("POST", archive, nil), 409, "IN_USE"); !strings.Contains(p["detail"].(string), `"Weekly orders"`) {
		t.Fatal(p)
	}
	emil.want(emil.call("DELETE", path, nil), 204, "")
	emil.want(emil.call("DELETE", path, nil), 404, "NOT_FOUND")
	emil.want(emil.call("POST", archive, nil), 204, "")
	emil.want(emil.call("POST", "/api/schedules", schedule(0, nil, id)), 422, "INVALID_PARAMS") // archived now

	log, err := c.store.ListAudit(context.Background(), storage.AuditFilter{Action: "schedule.edit", Limit: 5})
	if err != nil || len(log) != 1 || log[0].User != "anna" || log[0].Detail != "Weekly orders, mon,wed between 10:00 and 16:00 (Africa/Cairo), 1 experiment(s)" {
		t.Fatalf("%+v %v", log, err)
	}
}
