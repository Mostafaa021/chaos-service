package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// clock lets a test choose the time.
type clock struct {
	storage.ControlStore
	now time.Time
}

func (c *clock) Now(context.Context) (time.Time, error) { return c.now, nil }

// withWindow opens the environment on Wednesdays from 08:00 to 18:00.
func withWindow(t *testing.T) (*teamed, func(clock string)) {
	w := withTeams(t)
	env := w.cfg.Environments["mesh"]
	env.Windows = &safety.WindowsConfig{Timezone: "UTC", Open: []safety.Window{{Days: []string{"wed"}, From: "08:00", To: "18:00"}}}
	w.cfg.Environments["mesh"] = env
	c := &clock{ControlStore: w.store}
	w.svc.Store = c
	set := func(s string) {
		at, err := time.Parse("15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		c.now = time.Date(2026, 12, 23, at.Hour(), at.Minute(), 0, 0, time.UTC)
	}
	set("12:00")
	return w, set
}

func TestARunStartsOnlyInsideTheTimeWindow(t *testing.T) {
	w, clock := withWindow(t)
	w.emil.startRun(latency("orders")) // open

	// 90 s and the recovery don't fit any more. Saving is always possible.
	clock("17:58")
	id := w.emil.want(w.emil.call("POST", "/api/experiments", document(latency("payments"))), 201, "")["id"]
	p := w.emil.want(w.emil.call("POST", "/api/runs", map[string]any{"experimentId": id}), 409, "OUTSIDE_WINDOW")
	if !strings.Contains(p["detail"].(string), "It can start from Wed 30 Dec, 08:00 (UTC)") {
		t.Fatal(p)
	}
	// The app asks before it offers "Start".
	w.emil.want(w.emil.call("POST", "/api/experiments/approvers", document(latency("payments"))), 409, "OUTSIDE_WINDOW")
	w.emil.want(w.emil.call("POST", "/api/experiments/dry-run", document(latency("payments"))), 202, "") // breaks nothing
}

func TestAnApprovalCountsOnlyInsideTheTimeWindow(t *testing.T) {
	w, clock := withWindow(t)
	r := w.emil.startRun(latency("payments"))
	clock("18:30")
	w.nora.want(w.nora.answer(r, "Money", true, ""), 409, "OUTSIDE_WINDOW")
	if got := w.emil.state(r); got["state"] != "WaitingApproval" {
		t.Fatal("the run must go on waiting:", got)
	}
	if _, free, err := w.store.TryLock(context.Background(), "mesh/toxiproxy///payments", "other", time.Minute); err != nil || !free {
		t.Fatal("a refused approval must not lock the target:", err)
	}
}

func TestAnAnswerNoIsPossibleAtAnyHour(t *testing.T) {
	w, clock := withWindow(t)
	r := w.emil.startRun(latency("payments"))
	clock("23:00")
	if got := w.nora.want(w.nora.answer(r, "Money", false, "not today"), 200, ""); got["status"] != "Cancelled" {
		t.Fatal(got)
	}
}

func TestARunThatWaitedUntilTheWindowClosedDoesNotStart(t *testing.T) {
	w, clock := withWindow(t)
	r := w.emil.startRun(latency("orders"))
	clock("17:59")
	if id := w.claim(); id != "" {
		t.Fatal("an agent got the run", id)
	}
	if got := w.emil.state(r); got["status"] != "Rejected" || !strings.Contains(got["reason"].(string), "OUTSIDE_WINDOW") {
		t.Fatal(got)
	}
}

func TestTheAppShowsWhenAnEnvironmentIsOpen(t *testing.T) {
	w, clock := withWindow(t)
	windows := func() map[string]any {
		return w.vera.want(w.vera.call("GET", "/api/environments", nil), 200, "")["environments"].([]any)[0].(map[string]any)["windows"].(map[string]any)
	}
	if got := windows(); got["openNow"] != true || got["timezone"] != "UTC" || len(got["open"].([]any)) != 1 {
		t.Fatal(got)
	}
	clock("18:01")
	if got := windows(); got["openNow"] != false || got["opensAt"] != "2026-12-30T08:00:00Z" {
		t.Fatal(got)
	}
	w.cfg.Environments["mesh"].Windows.Timezone = "Africa/Cairo"
	if got := windows(); got["opensAt"] != "2026-12-30T08:00:00+02:00" { // so the browser needs no time zones
		t.Fatal(got)
	}
	c := newClient(t).as("vera")
	if env := c.want(c.call("GET", "/api/environments", nil), 200, "")["environments"].([]any)[0].(map[string]any); env["windows"] != nil {
		t.Fatal("no windows: open at any hour", env)
	}
}
