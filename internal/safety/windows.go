package safety

import (
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // a computer without time zone files, such as Windows, knows the names too

	"github.com/Mostafaa021/chaos-service/internal/experiment"
)

// WindowsConfig says when experiments may run in an environment (design §7.2).
type WindowsConfig struct {
	// Timezone is an IANA name, such as Africa/Cairo. It knows daylight saving time.
	Timezone string   `yaml:"timezone" json:"timezone"`
	Open     []Window `yaml:"open" json:"open"`
}

// Window opens on each of Days at From and closes at To. If To is not after
// From, it closes on the next day.
type Window struct {
	Days []string `yaml:"days" json:"days"` // mon, tue, wed, thu, fri, sat, sun
	From string   `yaml:"from" json:"from"` // 08:00
	To   string   `yaml:"to" json:"to"`     // 18:00, or 24:00
}

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} // in the order of time.Weekday

func (w WindowsConfig) validate(add func(string, ...any)) {
	if _, err := time.LoadLocation(w.Timezone); err != nil || w.Timezone == "" || w.Timezone == "Local" {
		add("windows.timezone must be a name such as Europe/Berlin or UTC, got %q", w.Timezone)
	}
	if len(w.Open) == 0 {
		add("windows.open must list at least one window (leave windows out to allow every hour)")
	}
	for i, o := range w.Open {
		if len(o.Days) == 0 {
			add("windows.open[%d].days must list at least one of %s", i, strings.Join(weekdays, ", "))
		}
		for _, d := range o.Days {
			if !slices.Contains(weekdays, d) {
				add("windows.open[%d].days: %q is not one of %s", i, d, strings.Join(weekdays, ", "))
			}
		}
		if _, ok := minutes(o.From); !ok || o.From == "24:00" {
			add("windows.open[%d].from must be a time such as \"08:00\", got %q", i, o.From)
		}
		if _, ok := minutes(o.To); !ok {
			add("windows.open[%d].to must be a time such as \"18:00\", or \"24:00\", got %q", i, o.To)
		}
	}
}

// minutes reads "08:30" as minutes after midnight.
func minutes(s string) (int, bool) {
	if s == "24:00" {
		return 24 * 60, true
	}
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), err == nil && len(s) == 5
}

type span struct{ from, to time.Time }

// spans lists the open times from yesterday to a week ahead. Windows that touch
// or overlap are one span: a run may go on from one into the next.
func (w WindowsConfig) spans(now time.Time) []span {
	loc, err := time.LoadLocation(w.Timezone)
	if err != nil {
		return nil // validate refuses it
	}
	today := now.In(loc)
	var all []span
	for day := -1; day <= 8; day++ {
		date := time.Date(today.Year(), today.Month(), today.Day()+day, 12, 0, 0, 0, loc) // noon exists on every day
		for _, o := range w.Open {
			if !slices.Contains(o.Days, weekdays[date.Weekday()]) {
				continue
			}
			from, _ := minutes(o.From)
			to, _ := minutes(o.To)
			if to <= from {
				to += 24 * 60
			}
			at := func(m int) time.Time { return time.Date(date.Year(), date.Month(), date.Day(), 0, m, 0, 0, loc) }
			all = append(all, span{at(from), at(to)})
		}
	}
	slices.SortFunc(all, func(a, b span) int { return a.from.Compare(b.from) })
	var out []span
	for _, s := range all {
		if last := len(out) - 1; last >= 0 && !s.from.After(out[last].to) {
			if s.to.After(out[last].to) {
				out[last].to = s.to
			}
		} else {
			out = append(out, s)
		}
	}
	return out
}

// Next is the earliest moment, now or later, at which something that takes
// length fits into a window. ok is false if no window is long enough.
func (w WindowsConfig) Next(now time.Time, length time.Duration) (at time.Time, ok bool) {
	for _, s := range w.spans(now) {
		if at = s.from; now.After(at) {
			at = now
		}
		if !at.Add(length).After(s.to) {
			return at, true
		}
	}
	return time.Time{}, false
}

// Local is t on the clock of the environment.
func (w WindowsConfig) Local(t time.Time) time.Time {
	loc, err := time.LoadLocation(w.Timezone)
	if err != nil {
		return t // validate refuses it
	}
	return t.In(loc)
}

// AdmitWindow refuses a run that can't end, recovery included, while its
// environment is open. Only a start asks: nothing ever holds back a rollback.
func AdmitWindow(env Environment, exp *experiment.Experiment, now time.Time) error {
	if env.Windows == nil {
		return nil
	}
	length := exp.Longest()
	at, ok := env.Windows.Next(now, length)
	if ok && at.Equal(now) {
		return nil
	}
	const rule = "this can take %s with its recovery, and must end while environment %q is open"
	if !ok {
		return reject(CodeOutsideWindow, rule+": no time window is that long", length, exp.Spec.Environment)
	}
	return reject(CodeOutsideWindow, rule+". It can start from %s (%s)",
		length, exp.Spec.Environment, env.Windows.Local(at).Format("Mon 2 Jan, 15:04"), env.Windows.Timezone)
}
