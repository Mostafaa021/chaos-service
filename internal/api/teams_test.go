package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// teamed is a server where the team Money owns payments: nora (engineer) and
// vera (viewer) are in it, emil is in Shop, anna is an administrator without team.
type teamed struct {
	*client                 // anna
	emil, nora, vera, other *client
}

func withTeams(t *testing.T) *teamed {
	t.Helper()
	c := newClient(t)
	a := c.as("anna")
	for _, name := range []string{"nora", "otto"} {
		a.want(a.call("POST", "/api/users", map[string]string{"name": name, "role": "engineer", "password": pw}), 201, "")
	}
	for _, team := range []string{"Money", "Shop"} {
		a.want(a.call("POST", "/api/teams", map[string]string{"name": team}), 201, "")
	}
	w := &teamed{client: a, emil: c.as("emil"), nora: c.as("nora"), vera: c.as("vera"), other: c.as("otto")}
	w.member("nora", "Money")
	w.member("vera", "Money")
	w.member("emil", "Shop")
	w.owner("payments", "", "Money")
	return w
}

func (w *teamed) member(name, team string) {
	w.t.Helper()
	w.want(w.call("PUT", "/api/users/"+name+"/team", map[string]string{"team": team}), 200, "")
}

func (w *teamed) owner(service, from, to string) {
	w.t.Helper()
	w.want(w.call("PUT", "/api/owners", map[string]string{"environment": "mesh", "service": service, "from": from, "team": to}), 204, "")
}

func (c *client) startRun(doc string) map[string]any {
	c.t.Helper()
	id := c.want(c.call("POST", "/api/experiments", document(doc)), 201, "")["id"].(string)
	return c.want(c.call("POST", "/api/runs", map[string]any{"experimentId": id}), 201, "")
}

func (c *client) answer(run map[string]any, team string, yes bool, reason string) *httptest.ResponseRecorder {
	return c.call("POST", "/api/runs/"+run["runId"].(string)+"/approval", map[string]any{"team": team, "approved": yes, "reason": reason})
}

func (c *client) state(run map[string]any) map[string]any {
	c.t.Helper()
	return c.want(c.call("GET", "/api/runs/"+run["runId"].(string), nil), 200, "")
}

func (w *teamed) claim() string {
	w.t.Helper()
	a, err := w.svc.Claim(context.Background(), "mesh", "a1", storage.JobRun)
	if err != nil {
		w.t.Fatal(err)
	}
	if a == nil {
		return ""
	}
	return a.RunID
}

func TestARunOnAnotherTeamsServiceWaitsForThatTeam(t *testing.T) {
	w := withTeams(t)
	r := w.emil.startRun(latency("payments"))
	if r["status"] != "WaitingApproval" {
		t.Fatal(r)
	}
	if got := w.claim(); got != "" {
		t.Fatalf("an agent got %s before anybody approved it", got)
	}
	// Money's own run doesn't wait, and the waiting one doesn't keep it off the service.
	own := w.nora.startRun(latency("payments"))
	if own["status"] != "Pending" || w.state(own)["queuePosition"] != 0.0 {
		t.Fatal(own)
	}
	w.nora.want(w.nora.answer(r, "Money", true, ""), 409, "TARGET_BUSY")
	if w.state(r)["status"] != "WaitingApproval" {
		t.Fatal("a busy target must not use up the approval")
	}
	w.nora.want(w.nora.call("POST", "/api/runs/"+own["runId"].(string)+"/abort", `{}`), 202, "")

	for who, c := range map[string]*client{"the requester": w.emil, "a viewer of the team": w.vera, "an engineer of no team": w.other} {
		c.want(c.answer(r, "Money", true, ""), 403, "FORBIDDEN")
		if m := c.state(r)["mayAnswer"].([]any); len(m) != 0 {
			t.Fatalf("%s is offered to answer: %v", who, m)
		}
	}
	w.nora.want(w.nora.answer(r, "Shop", true, ""), 403, "FORBIDDEN") // was not asked
	if m := w.nora.state(r)["mayAnswer"].([]any); !slices.Equal(m, []any{"Money"}) {
		t.Fatal(m)
	}
	if l := w.nora.call("GET", "/api/runs?state=approval", nil).Body.String(); !strings.Contains(l, r["runId"].(string)) {
		t.Fatal(l)
	}
	if got := w.nora.want(w.nora.answer(r, "Money", true, ""), 200, ""); got["status"] != "Pending" {
		t.Fatal(got)
	}
	w.nora.want(w.nora.answer(r, "Money", false, "changed my mind"), 409, "CONFLICT")
	// From here the target is taken, as for any other run.
	id := w.nora.want(w.nora.call("POST", "/api/experiments", document(latency("payments"))), 201, "")["id"]
	w.nora.want(w.nora.call("POST", "/api/runs", map[string]any{"experimentId": id}), 409, "TARGET_BUSY")
	if got := w.claim(); got != r["runId"] {
		t.Fatalf("claimed %q", got)
	}
	audit, err := w.store.ListAudit(context.Background(), storage.AuditFilter{})
	if err != nil || !slices.ContainsFunc(audit, func(a storage.AuditEntry) bool {
		return a.Action == "run.approve" && a.User == "nora" && a.Object == r["runId"] && strings.HasSuffix(a.Detail, ", for team Money")
	}) {
		t.Fatalf("%v %+v", err, audit)
	}
}

func TestDecliningNeedsAReasonAndEndsTheRun(t *testing.T) {
	w := withTeams(t)
	r := w.emil.startRun(latency("payments"))
	w.nora.want(w.nora.answer(r, "Money", false, "  "), 422, "REASON_REQUIRED")
	w.nora.want(w.nora.answer(r, "Money", false, "release\ntoday"), 200, "")
	if got := w.state(r); got["status"] != "Cancelled" || got["reason"] != "declined by nora for team Money: release today" {
		t.Fatal(got)
	}
	w.nora.want(w.nora.answer(r, "Money", true, ""), 409, "CONFLICT")
}

func TestAnAdministratorMayApproveButNotTheirOwnRun(t *testing.T) {
	w := withTeams(t)
	r := w.startRun(latency("payments"))
	w.want(w.answer(r, "Money", true, ""), 403, "FORBIDDEN")
	w.want(w.call("POST", "/api/runs/"+r["runId"].(string)+"/abort", `{}`), 202, "")
	r = w.emil.startRun(latency("payments"))
	w.want(w.answer(r, "Money", true, "nobody else is here"), 200, "")
	audit, _ := w.store.ListAudit(context.Background(), storage.AuditFilter{Limit: 1})
	if !strings.HasSuffix(audit[0].Detail, ", for team Money as administrator: nobody else is here") {
		t.Fatalf("%+v", audit[0])
	}
}

func TestEveryOwnerIsAskedAndTheLastOneStartsIt(t *testing.T) {
	w := withTeams(t)
	w.want(w.call("POST", "/api/teams", map[string]string{"name": "Platform"}), 201, "")
	w.owner("gateway", "", "Platform")
	w.member("otto", "platform") // any spelling
	r := w.emil.startRun(withTraffic("50"))
	w.nora.want(w.nora.answer(r, "Money", true, ""), 200, "")
	if got := w.state(r); got["status"] != "WaitingApproval" {
		t.Fatal(got)
	}
	if got := w.other.want(w.other.answer(r, "Platform", true, ""), 200, ""); got["status"] != "Pending" {
		t.Fatal(got)
	}
}

// simultaneous lets the other team answer between the look at the run and the
// moment the own answer is stored.
type simultaneous struct {
	storage.ControlStore
	other storage.Approval
}

func (s simultaneous) Decide(ctx context.Context, id string, d storage.Approval) (storage.Job, error) {
	if _, err := s.ControlStore.Decide(ctx, id, s.other); err != nil {
		return storage.Job{}, err
	}
	return s.ControlStore.Decide(ctx, id, d)
}

func TestTwoTeamsApprovingAtOnceStillLockTheTarget(t *testing.T) {
	w := withTeams(t)
	w.want(w.call("POST", "/api/teams", map[string]string{"name": "Platform"}), 201, "")
	w.owner("gateway", "", "Platform")
	r := w.emil.startRun(withTraffic("50"))
	w.svc.Store = simultaneous{w.store, storage.Approval{Team: "Platform", By: "otto", Approved: true}}
	if got := w.nora.want(w.nora.answer(r, "Money", true, ""), 200, ""); got["status"] != "Pending" {
		t.Fatal(got)
	}
	w.svc.Store = w.store
	id := w.nora.want(w.nora.call("POST", "/api/experiments", document(latency("payments"))), 201, "")["id"]
	w.nora.want(w.nora.call("POST", "/api/runs", map[string]any{"experimentId": id}), 409, "TARGET_BUSY")
}

// Between the start and the agent, the rules are checked once more: what was
// approved by the old owner is not approved by the new one.
func TestAChangedOwnerStopsAnApprovedRun(t *testing.T) {
	w := withTeams(t)
	r := w.emil.startRun(latency("payments"))
	w.nora.want(w.nora.answer(r, "Money", true, ""), 200, "")
	w.owner("payments", "Money", "Shop") // now it is emil's own service
	w.member("emil", "")                 // and now it isn't
	if got := w.claim(); got != "" {
		t.Fatal(got)
	}
	if got := w.state(r); got["status"] != "Rejected" || !strings.Contains(got["reason"].(string), "team Shop must approve") {
		t.Fatal(got)
	}
	// The same before the approval: the old team can't start it any more.
	w.owner("payments", "Shop", "Money")
	r = w.emil.startRun(latency("payments"))
	w.owner("payments", "Money", "Shop")
	w.nora.want(w.nora.answer(r, "Money", true, ""), 403, "NEEDS_APPROVAL")
}

func TestTheStartPageKnowsWhoWillBeAsked(t *testing.T) {
	w := withTeams(t)
	if got := w.emil.want(w.emil.call("POST", "/api/experiments/dry-run", document(latency("payments"))), 202, ""); got["status"] != "Pending" {
		t.Fatalf("a dry run breaks nothing and needs nobody: %v", got)
	}
	for name, tc := range map[string]struct {
		c    *client
		want []any
	}{"another team": {w.emil, []any{"Money"}}, "the own team": {w.nora, []any{}}} {
		if got := tc.c.want(tc.c.call("POST", "/api/experiments/approvers", document(latency("payments"))), 200, "")["teams"].([]any); !slices.Equal(got, tc.want) {
			t.Fatalf("%s: %v", name, got)
		}
	}
	w.emil.want(w.emil.call("POST", "/api/experiments/approvers", document(latency("unknown", "90s", "90h"))), 422, "")
}

func TestTeamManagement(t *testing.T) {
	w := withTeams(t)
	w.want(w.call("POST", "/api/teams", map[string]string{"name": "money"}), 409, "CONFLICT") // same name for a person
	for _, bad := range []string{"", "x", " Money", "a/b", strings.Repeat("a", 65)} {
		w.want(w.call("POST", "/api/teams", map[string]string{"name": bad}), 422, "INVALID_TEAM")
	}
	w.want(w.call("DELETE", "/api/teams/Money", nil), 409, "CONFLICT")
	w.want(w.call("PUT", "/api/users/nora/team", `{}`), 400, "BAD_REQUEST")
	w.want(w.call("PUT", "/api/users/nora/team", `{"team":"Nobody"}`), 404, "NOT_FOUND")
	w.want(w.call("PUT", "/api/users/nobody/team", `{"team":"Money"}`), 404, "NOT_FOUND")
	set := func(service, from, team string) *httptest.ResponseRecorder {
		return w.call("PUT", "/api/owners", map[string]string{"environment": "mesh", "service": service, "from": from, "team": team})
	}
	w.want(set("payments", "", "Shop"), 409, "CONFLICT") // someone else was faster
	w.want(set("unknown", "", "Shop"), 404, "NOT_FOUND")
	w.want(set("orders", "", "Nobody"), 404, "NOT_FOUND")
	w.want(w.call("PUT", "/api/owners", `{"environment":"mesh","service":"orders","team":"Shop"}`), 400, "BAD_REQUEST")

	// A service that left the settings can still be taken from its team.
	if err := w.store.SetOwner(context.Background(), "", storage.Owner{Environment: "old", Service: "retired", Team: "Money"}); err != nil {
		t.Fatal(err)
	}
	w.nora.want(w.nora.call("GET", "/api/teams", nil), 403, "FORBIDDEN") // it lists every account
	page := w.call("GET", "/api/teams", nil).Body.String()
	for _, want := range []string{`"teams":["Money","Shop"]`, `{"environment":"mesh","service":"payments","team":"Money","known":true}`,
		`{"environment":"mesh","service":"orders","team":"","known":true}`, `{"environment":"old","service":"retired","team":"Money","known":false}`} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %s in %s", want, page)
		}
	}
	w.want(w.call("PUT", "/api/owners", map[string]string{"environment": "old", "service": "retired", "from": "Money", "team": ""}), 204, "")
	w.want(set("payments", "Money", ""), 204, "")
	w.member("nora", "")
	w.member("vera", "")
	w.want(w.call("DELETE", "/api/teams/Money", nil), 204, "")
}

// failing loses the answer of the last approval on its way to the database.
type failing struct {
	storage.ControlStore
	before func()
}

func (f failing) Decide(context.Context, string, storage.Approval) (storage.Job, error) {
	if f.before != nil {
		f.before()
	}
	return storage.Job{}, errors.New("connection lost")
}

func TestAnApprovalThatWasNotStoredLeavesNoLock(t *testing.T) {
	w := withTeams(t)
	r := w.emil.startRun(latency("payments"))
	ctx := context.Background()
	free := func() bool {
		j, err := w.store.GetJob(ctx, r["runId"].(string))
		if err != nil {
			t.Fatal(err)
		}
		_, ok, err := w.store.TryLock(ctx, j.TargetKey, "probe", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			_ = w.store.ReleaseLock(ctx, j.TargetKey, "probe")
		}
		return ok
	}
	w.svc.Store = failing{w.store, nil}
	w.nora.want(w.nora.answer(r, "Money", true, ""), 503, "UNAVAILABLE")
	if !free() {
		t.Fatal("the target stays locked although the run still waits")
	}
	// Another member approved at the same moment: the lock is that run's now.
	w.svc.Store = failing{w.store, func() {
		if _, err := w.store.Decide(ctx, r["runId"].(string), storage.Approval{Team: "Money", By: "vera", Approved: true}); err != nil {
			t.Error(err)
		}
	}}
	w.nora.want(w.nora.answer(r, "Money", true, ""), 503, "UNAVAILABLE")
	if free() {
		t.Fatal("the lock of an approved run was freed")
	}
}

func TestNobodyAnswersForATeamTheyAreNotIn(t *testing.T) {
	j := storage.Job{State: storage.JobWaitingApproval, RequestedBy: "Emil", Approvals: []storage.Approval{{Team: "Money"}, {Team: ""}, {Team: "Shop", By: "x"}}}
	for _, tc := range []struct {
		u    storage.User
		want []string
	}{
		{storage.User{Name: "a", Role: "engineer"}, []string{}}, // no team is not "the administrators"
		{storage.User{Name: "a", Role: "engineer", Team: "money"}, []string{"Money"}},
		{storage.User{Name: "a", Role: "engineer", Team: "Shop"}, []string{}}, // answered already
		{storage.User{Name: "a", Role: "viewer", Team: "Money"}, []string{}},
		{storage.User{Name: "a", Role: "admin"}, []string{"Money", ""}},
		{storage.User{Name: "emil", Role: "admin"}, []string{}},
	} {
		if got := control.MayAnswer(tc.u, j); !slices.Equal(got, tc.want) {
			t.Errorf("%+v: %q, want %q", tc.u, got, tc.want)
		}
	}
}
