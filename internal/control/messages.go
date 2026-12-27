package control

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/notify"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// newsFor is how long something is worth a message. After it, a message that
// could not be sent is given up, and one that nobody sent yet is old news.
const newsFor = time.Hour

// announceBefore is how long before a planned start people are told.
const announceBefore = 10 * time.Minute

const statusFailed = string(runner.StatusFailed)

// Announcer tells people what they should know or do (design §21.1). It looks
// at what is stored instead of being called when something happens: a run can
// end in many ways, and a message must survive a restart. Any number of servers
// may run one; the store lets only one of them send each message.
type Announcer struct {
	Service   *Service
	Sender    notify.Sender
	PublicURL string        // of the app, for links; "" = no links
	Every     time.Duration // between two looks (default 5s)
	Retry     time.Duration // after a message that failed (default 1m)
	Pace      time.Duration // between two messages (default 350ms: Teams slows down senders above 4/s)
}

// Run announces until ctx ends.
func (a *Announcer) Run(ctx context.Context) {
	for _, d := range []struct {
		v   *time.Duration
		def time.Duration
	}{{&a.Every, 5 * time.Second}, {&a.Retry, time.Minute}, {&a.Pace, 350 * time.Millisecond}} {
		if *d.v <= 0 {
			*d.v = d.def
		}
	}
	for {
		if err := a.look(ctx); err != nil && ctx.Err() == nil {
			a.Service.Log.Error("messages", "err", err)
		}
		if !sleep(ctx, a.Every) {
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// news is one message and who gets it.
type news struct {
	key  string // the same for every server and every look
	team string // "" = everybody
	notify.Notice
}

func (a *Announcer) look(ctx context.Context) error {
	all, err := a.news(ctx)
	if err != nil {
		return err
	}
	store, log := a.Service.Store, a.Service.Log
	for _, n := range all {
		mine, err := store.ClaimNotice(ctx, n.key, a.Retry)
		if err != nil {
			return err
		}
		if !mine {
			continue
		}
		if err := a.Sender.Send(ctx, n.team, n.Notice); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Warn("message not sent, trying again later", "message", n.key, "err", err)
		} else if err := store.NoticeSent(context.WithoutCancel(ctx), n.key); err != nil {
			log.Warn("message sent, but not remembered: it may come twice", "message", n.key, "err", err)
		}
		if !sleep(ctx, a.Pace) {
			return nil
		}
	}
	return nil
}

func (a *Announcer) news(ctx context.Context) ([]news, error) {
	store := a.Service.Store
	now, err := store.Now(ctx)
	if err != nil {
		return nil, err
	}
	since := now.Add(-newsFor)
	var out []news
	k, err := store.KillSwitch(ctx)
	if err != nil {
		return nil, err
	}
	if k.On && k.At != nil && !k.At.Before(since) {
		out = append(out, news{key: fmt.Sprintf("stop:%d", k.At.UnixMilli()), Notice: notify.Notice{
			Level: notify.Problem, Title: "Everything was stopped",
			Text:  k.By + " pressed “Stop everything”. No experiment can start until an administrator allows it again.",
			Facts: []notify.Fact{{Name: "Reason", Value: k.Reason}}, Link: a.page("/"),
		}})
	}
	planned, err := a.planned(ctx, now)
	if err != nil {
		return nil, err
	}
	out = append(out, planned...)
	jobs, err := store.ListJobs(ctx, storage.JobFilter{Since: since, Limit: 1000})
	if err != nil {
		return nil, err
	}
	for i := len(jobs) - 1; i >= 0; i-- { // oldest first
		out = append(out, a.newsOf(jobs[i], since)...)
	}
	return out, nil
}

func (a *Announcer) newsOf(j storage.Job, since time.Time) (out []news) {
	n := notify.Notice{Link: a.page("/runs/" + j.RunID), Facts: []notify.Fact{{Name: "Environment", Value: j.Environment}}}
	if j.Fault != "" {
		n.Facts = append(n.Facts, notify.Fact{Name: "Fault", Value: j.Fault})
	}
	by := j.RequestedBy
	if j.Schedule != "" {
		by += ", by the schedule " + j.Schedule
	}
	n.Facts = append(n.Facts, notify.Fact{Name: "Started by", Value: by})

	switch {
	case j.State == storage.JobWaitingApproval && !j.CreatedAt.Before(since):
		n.Level, n.Title = notify.Action, "Approval needed: "+j.Name
		for _, ap := range j.Approvals {
			if ap.By != "" {
				continue
			}
			n.Text = fmt.Sprintf("%s wants to run this experiment. It waits until %s approved it, for %s at the most.",
				j.RequestedBy, haveApproved(ap.Team), hours(a.Service.Timings.MaxApproval))
			out = append(out, news{key: "run:" + j.RunID + ":approval:" + strings.ToLower(ap.Team), team: ap.Team, Notice: n})
		}
	case j.State == storage.JobDone && j.FinishedAt != nil && !j.FinishedAt.Before(since):
		switch {
		case j.ExitCode == storage.ExitNeedsManual:
			n.Level, n.Title = notify.Problem, "Needs attention: "+j.Name
			n.Text = "The run is over, but its fault may still be active. The app shows how to remove it."
		case j.Status == statusFailed:
			n.Level, n.Title = notify.Problem, "Weakness found: "+j.Name
			n.Text = "The services did not stay healthy during this experiment, or did not recover after it. The fault is removed."
			if j.Fault == "" { // a search for the traffic limit
				n.Text = "The services took less extra traffic than they should, or did not recover after it."
			}
		default:
			return nil
		}
		if j.Reason != "" {
			n.Facts = append(n.Facts, notify.Fact{Name: "Reason", Value: j.Reason})
		}
		// With the time: another rollback of the same run may fail again.
		out = append(out, news{key: fmt.Sprintf("run:%s:end:%d", j.RunID, j.FinishedAt.UnixMilli()), Notice: n})
	}
	return out
}

// planned announces what a schedule will start soon, and what it could not start.
// Nobody looks at the app at that moment.
func (a *Announcer) planned(ctx context.Context, now time.Time) (out []news, err error) {
	all, err := a.Service.Store.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	for _, sc := range all {
		i, err := info(sc)
		if err != nil {
			continue // one that can't be read must not hold up every other message
		}
		clock := func(t time.Time) string {
			return t.In(i.Plan.location()).Format("15:04") + " (" + i.Plan.Timezone + ")"
		}
		key := func(due time.Time, what string) string {
			return fmt.Sprintf("schedule:%s:%d:%s", sc.ID, due.Unix(), what)
		}
		inTheNameOf := notify.Fact{Name: "In the name of", Value: sc.SavedBy}
		if at := sc.NextAt; at != nil && at.After(now) && !at.After(now.Add(announceBefore)) {
			names, environments, err := a.namesOf(ctx, i.Plan)
			if err != nil {
				return nil, err
			}
			n := notify.Notice{Title: "Starts soon: " + sc.Name, Link: a.page("/schedules"),
				Text:  "A schedule starts this experiment by itself at " + clock(*at) + ".",
				Facts: []notify.Fact{{Name: "Experiment", Value: strings.Join(names, ", ")}, {Name: "Environment", Value: strings.Join(environments, ", ")}, inTheNameOf}}
			if len(names) > 1 {
				n.Text = "A schedule starts one of these experiments by itself at " + clock(*at) + "."
				n.Facts[0].Name = "One of"
			}
			out = append(out, news{key: key(*at, "soon"), Notice: n})
		}
		if l := sc.Last; l != nil && l.Note != "" && !l.Due.Before(now.Add(-newsFor)) {
			out = append(out, news{key: key(l.Due, "skipped"), Notice: notify.Notice{Level: notify.Action, Title: "Did not start: " + sc.Name, Link: a.page("/schedules"),
				Text:  "A schedule should have started an experiment at " + clock(l.Due) + ", but it did not. There is no second try before the next planned time.",
				Facts: []notify.Fact{{Name: "Reason", Value: l.Note}, inTheNameOf}}})
		}
	}
	return out, nil
}

// namesOf lists the experiments a schedule picks from, and where they run.
func (a *Announcer) namesOf(ctx context.Context, p Plan) (names, environments []string, err error) {
	for _, id := range p.Experiments {
		e, err := a.Service.Store.GetExperiment(ctx, id, 0)
		if err != nil {
			return nil, nil, err
		}
		names, environments = append(names, e.Name), append(environments, e.Environment)
	}
	return names, unique(environments), nil
}

func haveApproved(team string) string {
	if team == "" {
		return "an administrator has"
	}
	return storage.TeamName(team) + " has"
}

func hours(d time.Duration) string {
	if d == time.Hour {
		return "1 hour"
	}
	return fmt.Sprintf("%g hours", d.Hours())
}

func (a *Announcer) page(path string) string {
	if a.PublicURL == "" {
		return ""
	}
	return strings.TrimRight(a.PublicURL, "/") + path
}
