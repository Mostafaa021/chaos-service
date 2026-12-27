package control

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

var ctx = context.Background()

type planner struct {
	*testing.T
	store *memory.Store
	svc   *Service
}

func newPlanner(t *testing.T) *planner {
	cfg := &safety.Config{
		Environments: map[string]safety.Environment{"mesh": {
			Toxiproxy: safety.ToxiproxyConfig{URL: "http://toxiproxy:8474", Proxies: []string{"payments", "orders"}}}},
		Guardrails: safety.Guardrails{MaxDuration: experiment.Duration(10 * time.Minute), MaxBlastRadiusPercent: 50, MaxTargets: 3,
			AllowedFaults: []string{"toxiproxy.latency"}},
	}
	st := memory.New()
	p := &planner{T: t, store: st, svc: &Service{Store: st, Config: cfg, Timings: DefaultTimings(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Plugins: func(name string) *plugins.Registry {
			env, _ := cfg.Env(name)
			return wiring.Registry(env, "", cfg.Guardrails.MaxDuration.D())
		}}}
	for _, name := range []string{"emil", "sara"} {
		p.must(st.CreateUser(ctx, storage.User{Name: name, Role: RoleEngineer}))
	}
	return p
}

func (p *planner) must(err error) {
	p.Helper()
	if err != nil {
		p.Fatal(err)
	}
}

// experiment saves one that slows down a proxy, and returns its ID.
func (p *planner) experiment(proxy string) string {
	p.Helper()
	e, err := p.svc.CreateExperiment(ctx, "emil", []byte(`{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"slow-`+proxy+`","team":"qa"},
	"spec":{"environment":"mesh","target":{"kind":"toxiproxy"},"fault":{"type":"toxiproxy.latency","params":{"proxy":"`+proxy+`","latencyMs":2000}},
	"duration":"90s","steadyState":[{"name":"errors","query":"up","max":0.01}]}}`))
	p.must(err)
	return e.ID
}

func (p *planner) team(name, team string) {
	p.Helper()
	_, err := p.store.UpdateUser(ctx, name, storage.UserChange{Team: &team})
	p.must(err)
}

// change makes the latency of an experiment longer.
func (p *planner) change(by, id string) {
	p.Helper()
	e, err := p.store.GetExperiment(ctx, id, 0)
	p.must(err)
	_, err = p.svc.UpdateExperiment(ctx, by, id, e.Version, []byte(strings.Replace(string(e.Document), "2000", "3000", 1)))
	p.must(err)
}

func daily(experiments ...string) Plan {
	return Plan{Experiments: experiments, Days: slices.Clone(weekdays), From: "10:00", Timezone: "UTC"}
}

func (p *planner) user(name string) storage.User {
	p.Helper()
	u, err := p.store.GetUser(ctx, name)
	p.must(err)
	return u
}

// save stores a schedule of emil that is on.
func (p *planner) save(plan Plan) string {
	p.Helper()
	sc, err := p.svc.SaveSchedule(ctx, p.user("emil"), 0, ScheduleInfo{Name: "Daily", On: true, Plan: plan})
	p.must(err)
	return sc.ID
}

func (p *planner) get(id string) storage.Schedule {
	p.Helper()
	sc, err := p.store.GetSchedule(ctx, id)
	p.must(err)
	return sc
}

// until moves the clock to a moment after the next start.
func (p *planner) until(id string, after time.Duration) {
	p.Helper()
	now, err := p.store.Now(ctx)
	p.must(err)
	p.store.Advance(p.get(id).NextAt.Sub(now) + after)
}

func (p *planner) look() {
	p.Helper()
	p.must((&Scheduler{Service: p.svc}).look(ctx))
}

func (p *planner) runs() []storage.Job {
	p.Helper()
	all, err := p.store.ListJobs(ctx, storage.JobFilter{Limit: 100})
	p.must(err)
	return all
}

func TestTheNextStart(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for name, tc := range map[string]struct {
		days     []string
		timezone string
		now      string // UTC; 2026-12-24 is a Thursday
		want     string // UTC
	}{
		"later today":                        {[]string{"thu"}, "UTC", "2026-12-24 09:59", "2026-12-24 10:00"},
		"the time is now, so next week":      {[]string{"thu"}, "UTC", "2026-12-24 10:00", "2026-12-31 10:00"},
		"the next chosen day":                {[]string{"mon", "sat"}, "UTC", "2026-12-24 12:00", "2026-12-26 10:00"},
		"the day of the time zone counts":    {[]string{"fri"}, "Asia/Tokyo", "2026-12-24 20:00", "2026-12-25 01:00"},
		"the clock goes forward on this day": {[]string{"sun"}, "Europe/Berlin", "2026-03-28 12:00", "2026-03-29 08:00"},
		"and the week before it is winter":   {[]string{"sun"}, "Europe/Berlin", "2026-03-21 12:00", "2026-03-22 09:00"},
	} {
		p := Plan{Experiments: []string{"e"}, Days: tc.days, From: "10:00", Timezone: tc.timezone}
		if got := p.next(at(tc.now)); got == nil || !got.Equal(at(tc.want)) {
			t.Errorf("%s: %v, want %s", name, got, tc.want)
		}
	}
}

func TestASurpriseStartsAtARandomMomentOfItsTimeSpan(t *testing.T) {
	p := Plan{Experiments: []string{"e"}, Days: []string{"thu"}, From: "10:00", To: "10:01", Timezone: "UTC"}
	from := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	seen := map[time.Time]bool{}
	for range 500 {
		got := p.next(from.Add(-time.Hour))
		if got.Before(from) || got.After(from.Add(time.Minute)) {
			t.Fatal(got)
		}
		seen[*got] = true
	}
	if len(seen) < 30 {
		t.Fatalf("only %d different moments", len(seen))
	}
	// Once a day: after a start in the middle of the span, the next one is a week later.
	if got := p.next(from.Add(30 * time.Second)); got.Before(from.AddDate(0, 0, 7)) {
		t.Fatal(got)
	}
}

func TestThePickIsRandomButTheSameForASecondTry(t *testing.T) {
	due, seen := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), map[int]int{}
	for day := range 300 {
		at := due.AddDate(0, 0, day)
		if pick("s-1", at, 3) != pick("s-1", at, 3) {
			t.Fatal("a second try would start something else")
		}
		seen[pick("s-1", at, 3)]++
	}
	if seen[0] < 60 || seen[1] < 60 || seen[2] < 60 || len(seen) != 3 {
		t.Fatalf("not evenly picked: %v", seen)
	}
}

func TestOneOfSeveralServersStartsARunThatIsDue(t *testing.T) {
	p := newPlanner(t)
	e := p.experiment("orders")
	id := p.save(daily(e))
	p.look()
	if len(p.runs()) != 0 {
		t.Fatal("started before its time")
	}
	due := *p.get(id).NextAt
	p.until(id, time.Second)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(p.look)
	}
	wg.Wait()
	p.look()
	all := p.runs()
	if len(all) != 1 || all[0].ExperimentID != e || all[0].Schedule != "Daily" || all[0].RequestedBy != "emil" || all[0].State != storage.JobPending {
		t.Fatalf("%+v", all)
	}
	sc := p.get(id)
	if sc.Last == nil || sc.Last.Run != all[0].RunID || !sc.Last.Due.Equal(due) || sc.Last.Note != "" || !sc.NextAt.Equal(due.AddDate(0, 0, 1)) {
		t.Fatalf("%+v %+v", sc, sc.Last)
	}
	log, err := p.store.ListAudit(ctx, storage.AuditFilter{Action: "run.start", Limit: 5})
	if err != nil || len(log) != 1 || log[0].User != "emil" || log[0].Detail != "slow-orders version 1 on mesh, by the schedule Daily" {
		t.Fatalf("%+v %v", log, err)
	}
}

func TestAServerThatDiesAfterTheStartDoesNotStartItTwice(t *testing.T) {
	p := newPlanner(t)
	id := p.save(daily(p.experiment("orders"), p.experiment("payments")))
	p.until(id, time.Second)
	sc := p.get(id)
	now, _ := p.store.Now(ctx)
	if won, err := p.store.ClaimSchedule(ctx, id, *sc.NextAt, claimFor); !won || err != nil {
		t.Fatal(won, err)
	}
	var plan Plan
	p.must(json.Unmarshal(sc.Plan, &plan))
	run, err := p.svc.startPlanned(ctx, sc, plan, now)
	p.must(err)
	p.look() // another server, too early
	if p.get(id).Last != nil {
		t.Fatal("the first server may still be at work")
	}
	p.store.Advance(lateness + claimFor) // even long after its time, the run that exists is found
	p.look()
	if all := p.runs(); len(all) != 1 || p.get(id).Last == nil || p.get(id).Last.Run != run || p.get(id).Last.Note != "" {
		t.Fatalf("%+v %+v", all, p.get(id).Last)
	}
}

func TestWhyAPlannedRunDoesNotStart(t *testing.T) {
	disabled, viewer := true, RoleViewer
	for name, tc := range map[string]struct {
		before func(p *planner, id, exp string)
		after  time.Duration // its time
		want   string
	}{
		"the server was off": {nil, lateness + time.Second, "the server was off at that time"},
		"the account is switched off": {func(p *planner, _, _ string) {
			_, err := p.store.UpdateUser(ctx, "emil", storage.UserChange{Disabled: &disabled})
			p.must(err)
		}, time.Second, "emil may not start experiments any more"},
		"the account may only read now": {func(p *planner, _, _ string) {
			_, err := p.store.UpdateUser(ctx, "emil", storage.UserChange{Role: &viewer})
			p.must(err)
		}, time.Second, "emil may not start experiments any more"},
		"everything is stopped": {func(p *planner, _, _ string) {
			_, err := p.svc.ActivateKillSwitch(ctx, "sara", "release")
			p.must(err)
		}, time.Second, "release"},
		"someone uses the target": {func(p *planner, _, exp string) {
			_, _, err := p.svc.Start(ctx, "sara", StartRequest{ExperimentID: exp})
			p.must(err)
		}, time.Second, "target"},
		"the rules are stricter now": {func(p *planner, _, _ string) {
			_, err := p.svc.SetRules(ctx, "anna", "mesh", 0, safety.Rules{MaxDuration: experiment.Duration(time.Minute)})
			p.must(err)
		}, time.Second, "exceeds guardrail maxDuration 1m0s"},
		"the environment is closed": {func(p *planner, id, _ string) {
			closed := []string{weekdays[(int(p.get(id).NextAt.Weekday())+3)%7]}
			_, err := p.svc.SetRules(ctx, "anna", "mesh", 0, safety.Rules{Windows: &safety.WindowsConfig{Timezone: "UTC", Open: []safety.Window{{Days: closed, From: "08:00", To: "18:00"}}}})
			p.must(err)
		}, time.Second, "must end while environment"},
		"the service got an owner": {func(p *planner, _, _ string) {
			p.must(p.store.CreateTeam(ctx, "Shop"))
			p.must(p.svc.SetOwner(ctx, "anna", "", storage.Owner{Environment: "mesh", Service: "orders", Team: "Shop"}))
		}, time.Second, "team Shop must approve every run"},
		"someone from outside the team changed it": {func(p *planner, _, exp string) {
			p.must(p.store.CreateTeam(ctx, "Shop"))
			p.team("emil", "Shop")
			p.must(p.svc.SetOwner(ctx, "anna", "", storage.Owner{Environment: "mesh", Service: "orders", Team: "Shop"}))
			p.change("sara", exp)
		}, time.Second, "sara changed slow-orders after it was planned, and team Shop must approve that"},
		"archived in spite of the check": {func(p *planner, _, exp string) {
			p.must(p.store.ArchiveExperiment(ctx, exp, true))
		}, time.Second, "its experiments are archived"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlanner(t)
			exp := p.experiment("orders")
			id := p.save(daily(exp))
			p.until(id, -time.Minute) // a lock doesn't last for hours
			if tc.before != nil {
				tc.before(p, id, exp)
			}
			runs := len(p.runs())
			p.until(id, tc.after)
			p.look()
			sc := p.get(id)
			if sc.Last == nil || sc.Last.Run != "" || !strings.Contains(sc.Last.Note, tc.want) || len(p.runs()) != runs {
				t.Fatalf("%+v, want %q; runs: %+v", sc.Last, tc.want, p.runs())
			}
			if now, _ := p.store.Now(ctx); sc.NextAt == nil || !sc.NextAt.After(now) {
				t.Fatalf("it must be planned again: %v", sc.NextAt)
			}
			log, err := p.store.ListAudit(ctx, storage.AuditFilter{Action: "schedule.skip", Limit: 5})
			if err != nil || len(log) != 1 || log[0].User != SchedulerName || log[0].Object != id || log[0].Detail != "Daily: "+sc.Last.Note {
				t.Fatalf("%+v %v", log, err)
			}
		})
	}
}

func TestAPlannedRunWaitsForTheEndOfTheOneBefore(t *testing.T) {
	p := newPlanner(t)
	id := p.save(daily(p.experiment("orders"), p.experiment("payments"))) // the other target would be free
	p.until(id, time.Second)
	p.look()
	first := p.get(id).Last.Run
	p.until(id, time.Second)
	p.look()
	if l := p.get(id).Last; l.Run != "" || l.Note != "the run before it has not ended yet" || len(p.runs()) != 1 {
		t.Fatalf("%+v", l)
	}
	_, err := p.svc.Abort(ctx, "emil", first, "")
	p.must(err)
	p.until(id, time.Second)
	p.look()
	if l := p.get(id).Last; l.Run == "" || l.Run == first {
		t.Fatalf("%+v", l)
	}
}

func TestAPlannedRunUsesTheNewestVersion(t *testing.T) {
	p := newPlanner(t)
	p.must(p.store.CreateTeam(ctx, "Shop"))
	p.team("emil", "Shop")
	exp := p.experiment("orders")
	id := p.save(daily(exp))
	p.store.Advance(time.Second)
	p.change("sara", exp) // nobody owns the service: every engineer may
	p.until(id, time.Second)
	p.look()
	all := p.runs()
	if len(all) != 1 || all[0].ExperimentVersion != 2 {
		t.Fatalf("%+v %+v", all, p.get(id).Last)
	}
	_, err := p.svc.Abort(ctx, "emil", all[0].RunID, "")
	p.must(err)

	// The team owns it now. emil looks at what sara changed, and saves the schedule again.
	p.must(p.svc.SetOwner(ctx, "anna", "", storage.Owner{Environment: "mesh", Service: "orders", Team: "Shop"}))
	_, err = p.svc.SaveSchedule(ctx, p.user("emil"), 1, ScheduleInfo{ID: id, Name: "Daily", On: true, Plan: daily(exp)})
	p.must(err)
	p.until(id, time.Second)
	p.look()
	if l := p.get(id).Last; l.Run == "" || len(p.runs()) != 2 {
		t.Fatalf("%+v", l)
	}
}

// brokenStore can't look up runs while it is broken.
type brokenStore struct {
	*memory.Store
	broken bool
}

func (b *brokenStore) FindJobByKey(ctx context.Context, key string) (*storage.Job, error) {
	if b.broken {
		return nil, errors.New("connection refused")
	}
	return b.Store.FindJobByKey(ctx, key)
}

func TestADatabaseThatFailsMeansAnotherTry(t *testing.T) {
	p := newPlanner(t)
	bad := &brokenStore{Store: p.store, broken: true}
	p.svc.Store = bad
	bad.broken = false
	id := p.save(daily(p.experiment("orders")))
	other := p.save(daily(p.experiment("payments")))
	p.until(id, time.Second)
	bad.broken = true
	if err := (&Scheduler{Service: p.svc}).look(ctx); err == nil || strings.Count(err.Error(), "connection refused") != 2 {
		t.Fatalf("both must be tried and reported: %v", err)
	}
	if p.get(id).Last != nil || p.get(other).Last != nil {
		t.Fatal("nothing is decided yet")
	}
	bad.broken = false
	p.store.Advance(claimFor)
	p.look()
	if p.get(id).Last == nil || p.get(id).Last.Run == "" || p.get(other).Last.Run == "" {
		t.Fatalf("%+v", p.get(id).Last)
	}
}

func TestAScheduleThatCantWorkIsNotSaved(t *testing.T) {
	p := newPlanner(t)
	orders, payments := p.experiment("orders"), p.experiment("payments")
	p.must(p.store.CreateTeam(ctx, "Shop"))
	p.must(p.svc.SetOwner(ctx, "anna", "", storage.Owner{Environment: "mesh", Service: "payments", Team: "Shop"}))
	_, err := p.svc.SetRules(ctx, "anna", "mesh", 0, safety.Rules{Windows: &safety.WindowsConfig{Timezone: "UTC",
		Open: []safety.Window{{Days: []string{"mon", "tue"}, From: "09:00", To: "12:00"}}}})
	p.must(err)
	for name, tc := range map[string]struct {
		change func(i *ScheduleInfo)
		want   string
	}{
		"no name":                     {func(i *ScheduleInfo) { i.Name = "  " }, "needs a name"},
		"no experiment":               {func(i *ScheduleInfo) { i.Plan.Experiments = nil }, "choose 1 to 50 experiments"},
		"no day":                      {func(i *ScheduleInfo) { i.Plan.Days = nil }, "choose at least one day"},
		"not a day":                   {func(i *ScheduleInfo) { i.Plan.Days = []string{"monday"} }, `"monday" is not one of`},
		"not a time":                  {func(i *ScheduleInfo) { i.Plan.From = "9am" }, "must look like"},
		"ends before it starts":       {func(i *ScheduleInfo) { i.Plan.To = "09:30" }, "must be later on the same day"},
		"not a time zone":             {func(i *ScheduleInfo) { i.Plan.Timezone = "Cairo" }, "the time zone must be a name"},
		"a service of another team":   {func(i *ScheduleInfo) { i.Plan.Experiments = []string{orders, payments} }, "slow-payments: team Shop must approve"},
		"closed on one of the days":   {func(i *ScheduleInfo) { i.Plan.Days = []string{"mon", "wed"} }, "slow-orders on Wednesday at 10:00: this can take"},
		"closed at the latest moment": {func(i *ScheduleInfo) { i.Plan.To = "11:59" }, "at 11:59: this can take"},
		"an unknown experiment":       {func(i *ScheduleInfo) { i.Plan.Experiments = []string{"e-nothing"} }, "not found"},
	} {
		in := ScheduleInfo{Name: "Weekly", On: true, Plan: Plan{Experiments: []string{orders}, Days: []string{"mon", "tue"}, From: "10:00", Timezone: "UTC"}}
		if _, err := p.svc.SaveSchedule(ctx, p.user("emil"), 0, in); err != nil {
			t.Fatalf("without the mistake: %v", err)
		}
		tc.change(&in)
		if _, err := p.svc.SaveSchedule(ctx, p.user("emil"), 0, in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// Switched off, it may wait for better times.
	sc, err := p.svc.SaveSchedule(ctx, p.user("emil"), 0, ScheduleInfo{Name: "Weekly", Plan: daily(payments)})
	if err != nil || sc.On || sc.NextFrom != nil {
		t.Fatalf("%+v %v", sc, err)
	}
}

func TestASwitchedOffScheduleStartsNothing(t *testing.T) {
	p := newPlanner(t)
	id := p.save(daily(p.experiment("orders")))
	sc, err := p.svc.SaveSchedule(ctx, p.user("sara"), 1, ScheduleInfo{ID: id, Name: "Daily", Plan: daily(p.experiment("payments"))})
	if err != nil || sc.On || sc.SavedBy != "sara" || sc.Version != 2 {
		t.Fatalf("%+v %v", sc, err)
	}
	p.store.Advance(48 * time.Hour)
	p.look()
	if len(p.runs()) != 0 || p.get(id).Last != nil {
		t.Fatal("it is off")
	}
}

func TestAScheduleThatCantBeReadHoldsNoMessageBack(t *testing.T) {
	r := newNewsroom(t)
	now, _ := r.store.Now(ctx)
	soon := now.Add(time.Minute)
	if _, err := r.store.CreateSchedule(ctx, storage.Schedule{ID: "s-1", Name: "from the future", Plan: json.RawMessage(`{"days":"all"}`), NextAt: &soon}); err != nil {
		t.Fatal(err)
	}
	r.enqueue("r1", "Shop")
	r.look("Shop|Approval needed: slow r1")
}

func TestPeopleAreToldAboutPlannedRuns(t *testing.T) {
	p := newPlanner(t)
	r := &newsroom{T: t, store: p.store, send: &fakeSender{}}
	r.a = r.announcer()
	orders := p.experiment("orders")
	id := p.save(daily(orders))
	p.until(id, -announceBefore-time.Second)
	r.look()
	p.store.Advance(2 * time.Second)
	r.look("|Starts soon: Daily")
	if n := r.send.last; n.Text != "A schedule starts this experiment by itself at 10:00 (UTC)." || n.Facts[0].Value != "slow-orders" || n.Facts[1].Value != "mesh" ||
		n.Facts[2].Value != "emil" || n.Link != "https://chaos.test/schedules" {
		t.Fatalf("%+v", n)
	}
	r.look() // once
	p.until(id, lateness+time.Second)
	p.look()
	r.look("|Did not start: Daily")
	if n := r.send.last; !strings.Contains(n.Text, "at 10:00 (UTC), but it did not") || !strings.Contains(n.Facts[0].Value, "the server was off") {
		t.Fatalf("%+v", n)
	}
	r.look()

	// A surprise is no surprise for whoever gets the message: it says when.
	p.must(p.store.DeleteSchedule(ctx, id))
	id = p.save(Plan{Experiments: []string{orders, p.experiment("payments")}, Days: weekdays, From: "10:00", To: "16:00", Timezone: "UTC"})
	p.until(id, -time.Minute)
	r.look("|Starts soon: Daily")
	if n := r.send.last; !strings.Contains(n.Text, "one of these experiments by itself at "+p.get(id).NextAt.Format("15:04")) || n.Facts[0].Value != "slow-orders, slow-payments" || n.Facts[1].Value != "mesh" {
		t.Fatalf("%+v", n)
	}
	p.until(id, time.Second)
	p.look()
	r.look() // it started: that is no news
}
