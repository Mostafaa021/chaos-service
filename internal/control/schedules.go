package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Schedules start saved experiments by themselves (design §18).

const (
	// SchedulerName acts in the audit log when no person did. No account can have
	// a name with a colon.
	SchedulerName = "system:scheduler"
	// lateness is how long after its time a run may still start. Later, nobody
	// expects it any more.
	lateness = 10 * time.Minute
	// claimFor is how long one server has to start a run that is due. If it dies,
	// another one tries after it.
	claimFor       = time.Minute
	mostToPickFrom = 50
)

// Plan is what a schedule starts, and when.
type Plan struct {
	Experiments []string `json:"experiments"` // IDs; one of them is picked each time
	Days        []string `json:"days"`        // mon, tue, wed, thu, fri, sat, sun
	From        string   `json:"from"`        // "10:00"
	// To makes it a surprise: it starts at a random moment between From and To.
	To       string `json:"to,omitempty"`
	Timezone string `json:"timezone"`
}

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} // in the order of time.Weekday

func (p Plan) validate() error {
	var bad []string
	if len(p.Experiments) == 0 || len(p.Experiments) > mostToPickFrom {
		bad = append(bad, fmt.Sprintf("choose 1 to %d experiments", mostToPickFrom))
	}
	if len(p.Days) == 0 {
		bad = append(bad, "choose at least one day")
	}
	for _, d := range p.Days {
		if !slices.Contains(weekdays, d) {
			bad = append(bad, fmt.Sprintf("%q is not one of %s", d, strings.Join(weekdays, ", ")))
		}
	}
	from, okFrom := clock(p.From)
	to, okTo := clock(p.To)
	switch {
	case !okFrom || p.To != "" && !okTo:
		bad = append(bad, `a time must look like "08:30"`)
	case p.To != "" && to <= from:
		bad = append(bad, "the end of the time span must be later on the same day than its start")
	}
	if _, err := time.LoadLocation(p.Timezone); err != nil || p.Timezone == "" || p.Timezone == "Local" {
		bad = append(bad, fmt.Sprintf("the time zone must be a name such as Africa/Cairo or UTC, got %q", p.Timezone))
	}
	if len(bad) > 0 {
		return safety.Reject(safety.CodeInvalidParams, "%s", strings.Join(bad, "; "))
	}
	return nil
}

// clock reads "08:30" as minutes after midnight.
func clock(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), err == nil && len(s) == 5
}

func (p Plan) location() *time.Location {
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		return time.UTC // validate refuses it
	}
	return loc
}

// span is the time of the plan on the day of t, on the clock of its time zone.
// Without To both ends are the same.
func (p Plan) span(t time.Time) (from, to time.Time) {
	loc := p.location()
	t = t.In(loc)
	at := func(s string) time.Time {
		m, _ := clock(s)
		return time.Date(t.Year(), t.Month(), t.Day(), 0, m, 0, 0, loc)
	}
	if from = at(p.From); p.To == "" {
		return from, from
	}
	return from, at(p.To)
}

// days lists the next span of every chosen day that begins after t, soonest first.
func (p Plan) days(t time.Time) (out [][2]time.Time) {
	local := t.In(p.location())
	for day := range 8 { // today's may be over: then the same day of next week
		noon := time.Date(local.Year(), local.Month(), local.Day()+day, 12, 0, 0, 0, local.Location()) // exists on every day
		if from, to := p.span(noon); from.After(t) && len(out) < len(p.Days) && slices.Contains(p.Days, weekdays[noon.Weekday()]) {
			out = append(out, [2]time.Time{from, to})
		}
	}
	return out
}

// next is when it starts for the first time after t.
func (p Plan) next(t time.Time) *time.Time {
	days := p.days(t)
	if len(days) == 0 {
		return nil // validate refuses it
	}
	at, to := days[0][0], days[0][1]
	if s := int64(to.Sub(at) / time.Second); s > 0 {
		at = at.Add(time.Duration(rand.Int64N(s+1)) * time.Second)
	}
	at = at.UTC()
	return &at
}

// ScheduleInfo is a schedule as people see it.
type ScheduleInfo struct {
	ID      string    `json:"id"`
	Version int       `json:"version"`
	Name    string    `json:"name"`
	On      bool      `json:"on"`
	Plan    Plan      `json:"plan"`
	SavedBy string    `json:"savedBy"`
	SavedAt time.Time `json:"savedAt"`
	// NextFrom and NextTo are the same for an exact time. The random moment
	// between them stays a secret.
	NextFrom *time.Time `json:"nextFrom,omitempty"`
	NextTo   *time.Time `json:"nextTo,omitempty"`
	Last     *LastStart `json:"last,omitempty"`
}

type LastStart struct {
	At   time.Time `json:"at"`
	Run  string    `json:"runId,omitempty"`
	Note string    `json:"note,omitempty"` // why nothing started
}

func info(sc storage.Schedule) (ScheduleInfo, error) {
	i := ScheduleInfo{ID: sc.ID, Version: sc.Version, Name: sc.Name, On: sc.NextAt != nil, SavedBy: sc.SavedBy, SavedAt: sc.SavedAt}
	if err := json.Unmarshal(sc.Plan, &i.Plan); err != nil {
		return i, fmt.Errorf("schedule %s: %w", sc.ID, err)
	}
	if sc.NextAt != nil {
		from, to := i.Plan.span(*sc.NextAt)
		from, to = from.UTC(), to.UTC()
		i.NextFrom, i.NextTo = &from, &to
	}
	if sc.Last != nil {
		i.Last = &LastStart{At: sc.Last.Due, Run: sc.Last.Run, Note: sc.Last.Note}
	}
	return i, nil
}

func (s *Service) Schedules(ctx context.Context) ([]ScheduleInfo, error) {
	all, err := s.Store.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ScheduleInfo, len(all))
	for i, sc := range all {
		if out[i], err = info(sc); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SaveSchedule creates a schedule (ID "") or saves version from+1 of one.
// storage.ErrConflict means someone else saved first. From now on it starts in
// the name of u.
func (s *Service) SaveSchedule(ctx context.Context, u storage.User, from int, in ScheduleInfo) (ScheduleInfo, error) {
	in.Name = strings.TrimSpace(in.Name)
	if n := len([]rune(in.Name)); n == 0 || n > 100 || strings.ContainsFunc(in.Name, unicode.IsControl) {
		return in, safety.Reject(safety.CodeInvalidParams, "a schedule needs a name of 1 to 100 characters")
	}
	p := in.Plan
	p.Experiments = unique(p.Experiments)
	p.Days = slices.DeleteFunc(unique(p.Days), func(d string) bool { return d == "" })
	if err := p.validate(); err != nil {
		return in, err
	}
	now, err := s.Store.Now(ctx)
	if err != nil {
		return in, err
	}
	for _, id := range p.Experiments {
		if err := s.checkPlanned(ctx, u, p, id, in.On, now); err != nil {
			return in, err
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return in, err
	}
	sc := storage.Schedule{ID: in.ID, Name: in.Name, Plan: b, SavedBy: u.Name}
	if in.On {
		sc.NextAt = p.next(now)
	}
	what := "schedule.edit"
	if sc.ID == "" {
		what = "schedule.create"
		sc.ID = "s-" + randomHex(6)
		sc, err = s.Store.CreateSchedule(ctx, sc)
	} else {
		sc, err = s.Store.UpdateSchedule(ctx, from, sc)
	}
	if err != nil {
		return in, err
	}
	s.Audit(ctx, u.Name, what, sc.ID, sc.Name+", "+p.text(in.On))
	return info(sc)
}

// checkPlanned refuses an experiment that could not start as planned.
func (s *Service) checkPlanned(ctx context.Context, u storage.User, p Plan, id string, on bool, now time.Time) error {
	e, err := s.Store.GetExperiment(ctx, id, 0)
	if err != nil {
		return err
	}
	if e.Archived {
		return safety.Reject(safety.CodeInvalidParams, "the experiment %s is archived: restore it, or choose another one", e.Name)
	}
	if !on {
		return nil
	}
	exp, err := s.ParseExperiment(ctx, e.Document)
	if err != nil {
		return about(e.Name, err)
	}
	asked, err := s.Approvers(ctx, u.Name, exp)
	if err != nil {
		return err
	}
	if len(asked) > 0 {
		return about(e.Name, needsApproval(asked))
	}
	cfg, err := safety.InForce(ctx, s.Store, s.Config, exp.Spec.Environment)
	if err != nil {
		return err
	}
	env, _ := cfg.Env(exp.Spec.Environment)
	for _, d := range p.days(now) {
		for _, at := range d {
			if err := safety.AdmitWindow(env, exp, at); err != nil {
				return about(e.Name+" on "+at.Format("Monday at 15:04"), err)
			}
		}
	}
	return nil
}

func needsApproval(teams []string) error {
	return safety.Reject(safety.CodeNeedsApproval, "%s must approve every run of this. A schedule can't wait for an approval: start it by hand, or ask that team to plan it", safety.TeamNames(teams))
}

// about says which experiment of a schedule was refused.
func about(what string, err error) error {
	var invalid *experiment.ValidationError
	if r, ok := safety.AsRejection(err); ok {
		return safety.Reject(r.Code, "%s: %s", what, r.Message)
	} else if errors.As(err, &invalid) {
		return safety.Reject(safety.CodeInvalidParams, "%s has mistakes: %s", what, strings.Join(invalid.Problems, "; "))
	}
	return err
}

func unique(xs []string) (out []string) {
	for _, x := range xs {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// text is the plan for the audit log.
func (p Plan) text(on bool) string {
	if !on {
		return "switched off"
	}
	at := "at " + p.From
	if p.To != "" {
		at = "between " + p.From + " and " + p.To
	}
	return fmt.Sprintf("%s %s (%s), %d experiment(s)", strings.Join(p.Days, ","), at, p.Timezone, len(p.Experiments))
}

func (s *Service) DeleteSchedule(ctx context.Context, user, id string) error {
	sc, err := s.Store.GetSchedule(ctx, id)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteSchedule(ctx, id); err != nil {
		return err
	}
	s.Audit(ctx, user, "schedule.delete", id, sc.Name)
	return nil
}

// Archive hides an experiment, or shows it again. One that a schedule uses
// stays: the schedule would fail, and nobody would notice.
func (s *Service) Archive(ctx context.Context, user, id string, on bool) error {
	e, err := s.Store.GetExperiment(ctx, id, 0) // before the change: a failure after it would look as if nothing happened
	if err != nil {
		return err
	}
	done := "restored"
	if on {
		done = "archived"
		all, err := s.Schedules(ctx)
		if err != nil {
			return err
		}
		for _, sc := range all {
			if slices.Contains(sc.Plan.Experiments, id) {
				return safety.Reject(safety.CodeInUse, "the schedule %q uses this experiment: change or delete the schedule first", sc.Name)
			}
		}
	}
	if err := s.Store.ArchiveExperiment(ctx, id, on); err != nil {
		return err
	}
	s.Audit(ctx, user, "experiment.archive", id, e.Name+", "+done)
	return nil
}

// Scheduler starts what is due. Any number of servers may run one: the store
// lets only one of them handle each start.
type Scheduler struct {
	Service *Service
	Every   time.Duration // between two looks (default 10s)
}

// Run looks for schedules that are due until ctx ends.
func (d *Scheduler) Run(ctx context.Context) {
	if d.Every <= 0 {
		d.Every = 10 * time.Second
	}
	for {
		if err := d.look(ctx); err != nil && ctx.Err() == nil {
			d.Service.Log.Error("schedules", "err", err)
		}
		if !sleep(ctx, d.Every) {
			return
		}
	}
}

func (d *Scheduler) look(ctx context.Context) error {
	store := d.Service.Store
	now, err := store.Now(ctx)
	if err != nil {
		return err
	}
	all, err := store.ListSchedules(ctx)
	if err != nil {
		return err
	}
	var failed []error
	for _, sc := range all {
		if sc.NextAt != nil && !sc.NextAt.After(now) {
			failed = append(failed, d.fire(ctx, sc, now)) // one that fails must not hold up the others
		}
	}
	return errors.Join(failed...)
}

// fire starts the run that is due, or notes why it didn't. An error means that
// this could not be decided now: the claim runs out, and it is tried again.
func (d *Scheduler) fire(ctx context.Context, sc storage.Schedule, now time.Time) error {
	s, due := d.Service, *sc.NextAt
	won, err := s.Store.ClaimSchedule(ctx, sc.ID, due, claimFor)
	if err != nil || !won {
		return err
	}
	var p Plan
	if err := json.Unmarshal(sc.Plan, &p); err != nil {
		return fmt.Errorf("schedule %s (%s): %w", sc.ID, sc.Name, err)
	}
	o := storage.ScheduleOutcome{Next: p.next(now)}
	if o.Run, err = s.startPlanned(ctx, sc, p, now); err != nil {
		var refused bool
		if o.Note, refused = refusal(err); !refused {
			return fmt.Errorf("schedule %s (%s): %w", sc.ID, sc.Name, err)
		}
		s.Log.Info("a planned run did not start", "schedule", sc.ID, "name", sc.Name, "reason", o.Note)
		s.Audit(ctx, SchedulerName, "schedule.skip", sc.ID, sc.Name+": "+o.Note)
	}
	return s.Store.ScheduleDone(context.WithoutCancel(ctx), sc.ID, due, o)
}

// startPlanned returns the run that was started.
func (s *Service) startPlanned(ctx context.Context, sc storage.Schedule, p Plan, now time.Time) (string, error) {
	due := *sc.NextAt
	key := fmt.Sprintf("schedule:%s:%d", sc.ID, due.Unix())
	if prev, err := s.Store.FindJobByKey(ctx, key); err != nil {
		return "", err
	} else if prev != nil { // a server started it and died before it could say so
		return prev.RunID, nil
	}
	if now.Sub(due) > lateness {
		return "", notStarted("the server was off at that time, or could not reach its database")
	}
	if sc.Last != nil && sc.Last.Run != "" {
		if j, err := s.Store.GetJob(ctx, sc.Last.Run); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return "", err
		} else if err == nil && j.State != storage.JobDone {
			return "", notStarted("the run before it has not ended yet")
		}
	}
	u, err := s.Store.GetUser(ctx, sc.SavedBy)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return "", err
	}
	if err != nil || u.Disabled || !AtLeast(u.Role, RoleEngineer) {
		return "", notStarted(sc.SavedBy + " may not start experiments any more: someone else has to save the schedule")
	}
	var from []storage.SavedExperiment
	for _, id := range p.Experiments {
		if e, err := s.Store.GetExperiment(ctx, id, 0); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return "", err
		} else if err == nil && !e.Archived {
			from = append(from, e)
		}
	}
	if len(from) == 0 {
		return "", notStarted("its experiments are archived")
	}
	e := from[pick(sc.ID, due, len(from))]
	if err := s.checkEditor(ctx, sc, e); err != nil {
		return "", err
	}
	j, _, err := s.Start(ctx, u.Name, StartRequest{ExperimentID: e.ID, Version: e.Version, IdempotencyKey: key, Schedule: sc.Name})
	if err != nil {
		return "", err // j may hold a run that was never stored
	}
	return j.RunID, nil
}

// checkEditor closes a way around an approval: a member of the team that owns
// the service planned the experiment, and somebody else changed it afterwards.
func (s *Service) checkEditor(ctx context.Context, sc storage.Schedule, e storage.SavedExperiment) error {
	if e.UpdatedBy == sc.SavedBy || !e.UpdatedAt.After(sc.SavedAt) {
		return nil
	}
	exp, err := s.ParseExperiment(ctx, e.Document)
	if err != nil {
		return err
	}
	asked, err := s.Approvers(ctx, e.UpdatedBy, exp)
	if err != nil || len(asked) == 0 {
		return err
	}
	return notStarted(fmt.Sprintf("%s changed %s after it was planned, and %s must approve that: someone who may has to look at it and save the schedule again",
		e.UpdatedBy, e.Name, safety.TeamNames(asked)))
}

// notStarted is a reason that only a schedule can have.
type notStarted string

func (n notStarted) Error() string { return string(n) }

// pick chooses one of n at random. The same start always gives the same answer:
// a second try must not start something else.
func pick(id string, due time.Time, n int) int {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	return rand.New(rand.NewPCG(h.Sum64(), uint64(due.Unix()))).IntN(n)
}

// refusal is the reason for people why a run was not started. false: err says
// nothing about the run, and another try may work.
func refusal(err error) (string, bool) {
	var invalid *experiment.ValidationError
	var n notStarted
	if r, ok := safety.AsRejection(err); ok {
		return r.Message, true
	} else if errors.As(err, &n) {
		return string(n), true
	} else if errors.As(err, &invalid) {
		return "the experiment has mistakes: " + strings.Join(invalid.Problems, "; "), true
	} else if errors.Is(err, storage.ErrConflict) || errors.Is(err, storage.ErrNotFound) {
		return err.Error(), true
	}
	return "", false
}
