package api

import (
	"encoding/json"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

func list[T any](c *client, path string, q url.Values) (out []T) {
	c.t.Helper()
	w := c.call("GET", path+"?"+q.Encode(), nil)
	c.want(w, 200, "")
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		c.t.Fatal(err)
	}
	return out
}

func TestWhoIsSignedInReadsTheAuditLog(t *testing.T) {
	c := newClient(t)
	emil, vera := c.as("emil"), c.as("vera") // an auditor is a viewer
	c.want(c.call("GET", "/api/audit", nil), 401, "NOT_SIGNED_IN")

	emil.want(emil.call("POST", "/api/killswitch", map[string]string{"reason": "Site down"}), 202, "")
	logins := list[storage.AuditEntry](vera, "/api/audit", url.Values{"action": {"login"}, "user": {"emil"}})
	if len(logins) != 1 || logins[0].User != "emil" {
		t.Fatalf("%+v", logins)
	}
	stop := list[storage.AuditEntry](vera, "/api/audit", url.Values{"about": {"site DOWN"}})
	if len(stop) != 1 || stop[0].User != "emil" || stop[0].Action != "killswitch.on" {
		t.Fatalf("%+v", stop)
	}
	soon := time.Now().Add(time.Hour).In(time.FixedZone("", 7200)).Format(time.RFC3339) // with a time zone
	if n := len(list[storage.AuditEntry](vera, "/api/audit", url.Values{"from": {soon}})); n != 0 {
		t.Fatalf("%d entries of the future", n)
	}
	if first := list[storage.AuditEntry](vera, "/api/audit", url.Values{"limit": {"1"}}); len(first) != 1 || first[0].Seq != stop[0].Seq {
		t.Fatalf("%+v", first)
	}
	for _, q := range []string{"limit=0", "limit=501", "from=yesterday", "to=2026-12-23", "from=0000-01-01T00:00:00Z", "to=9999-12-31T23:00:00-02:00", "before=x", "before=-1"} {
		vera.want(vera.call("GET", "/api/audit?"+q, nil), 400, "BAD_REQUEST")
	}
}

func TestOldRunsAreFoundByWhatPeopleRemember(t *testing.T) {
	c := newClient(t)
	emil, vera := c.as("emil"), c.as("vera")
	e := emil.want(emil.call("POST", "/api/experiments", document(latency("payments"))), 201, "")
	r := emil.want(emil.call("POST", "/api/runs", map[string]any{"experimentId": e["id"]}), 201, "")
	id := r["runId"].(string)
	name := r["name"].(string)
	finished := url.Values{"state": {"finished"}}
	if n := len(list[storage.Job](vera, "/api/runs", finished)); n != 0 {
		t.Fatalf("%d finished runs, but it still waits", n)
	}
	emil.want(emil.call("POST", "/api/runs/"+id+"/abort", map[string]string{"reason": "wrong one"}), 202, "")
	all := url.Values{"state": {"finished"}, "status": {"Cancelled"}, "environment": {"mesh"}, "by": {"emil"}, "name": {name[1:4]},
		"from": {time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, "to": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}
	if got := list[storage.Job](vera, "/api/runs", all); len(got) != 1 || got[0].RunID != id {
		t.Fatalf("%+v", got)
	}
	for k, v := range map[string]string{"status": "Passed", "environment": "other", "by": "anna", "name": "nothing like it", "before": id,
		"to": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)} {
		q := url.Values{}
		for a, b := range all {
			q[a] = b
		}
		q.Set(k, v)
		if got := list[storage.Job](vera, "/api/runs", q); len(got) != 0 {
			t.Errorf("%s=%s is ignored", k, v)
		}
	}
	vera.want(vera.call("GET", "/api/runs?state=old", nil), 400, "BAD_REQUEST")
}

// People remember the name of an experiment, not the ID of a run.
func TestTheAuditLogNamesTheExperiment(t *testing.T) {
	c := newClient(t)
	emil := c.as("emil")
	doc := latency("payments")
	e := emil.want(emil.call("POST", "/api/experiments", document(doc)), 201, "")
	path := "/api/experiments/" + e["id"].(string)
	name := e["name"].(string)
	run := func(reason string) {
		t.Helper()
		r := emil.want(emil.call("POST", "/api/runs", map[string]any{"experimentId": e["id"]}), 201, "")
		emil.want(emil.call("POST", "/api/runs/"+r["runId"].(string)+"/abort", map[string]string{"reason": reason}), 202, "")
	}
	run("wrong one")
	run("")
	emil.want(emil.call("POST", path+"/archive", nil), 204, "")
	emil.want(emil.call("POST", path+"/restore", nil), 204, "")
	emil.want(emil.call("POST", "/api/experiments/nothing/archive", nil), 404, "NOT_FOUND")

	var got []string
	for _, a := range list[storage.AuditEntry](emil, "/api/audit", url.Values{"about": {name}}) {
		got = append(got, a.Action+" "+a.Detail)
	}
	want := []string{"experiment.archive " + name + ", restored", "experiment.archive " + name + ", archived",
		"run.abort " + name, "run.start " + name + " version 1 on mesh", "run.abort " + name + ": wrong one", "run.start " + name + " version 1 on mesh",
		"experiment.create " + name}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}
