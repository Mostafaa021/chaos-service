package safety

import (
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
)

var (
	everyDay = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	workWeek = WindowsConfig{Timezone: "Africa/Cairo", Open: []Window{{Days: []string{"sun", "mon", "tue", "wed", "thu"}, From: "08:00", To: "18:00"}}}
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNextFindsTheFirstTimeThatFits(t *testing.T) {
	night := WindowsConfig{Timezone: "UTC", Open: []Window{{Days: []string{"fri"}, From: "22:00", To: "02:00"}}}
	always := WindowsConfig{Timezone: "UTC", Open: []Window{{Days: everyDay, From: "00:00", To: "24:00"}}}
	split := WindowsConfig{Timezone: "UTC", Open: []Window{
		{Days: []string{"wed"}, From: "12:00", To: "14:00"}, {Days: []string{"wed"}, From: "08:00", To: "12:00"}, {Days: []string{"wed"}, From: "09:00", To: "10:00"}}}
	berlin := WindowsConfig{Timezone: "Europe/Berlin", Open: []Window{{Days: everyDay, From: "08:00", To: "18:00"}}}
	for name, tc := range map[string]struct {
		w         WindowsConfig
		now, want string // want "" = never
		length    time.Duration
	}{
		"open, and enough time left":              {workWeek, "2026-12-23T10:00:00+02:00", "2026-12-23T10:00:00+02:00", time.Hour},
		"ends exactly when it closes":             {workWeek, "2026-12-23T17:00:00+02:00", "2026-12-23T17:00:00+02:00", time.Hour},
		"a second too late: the next day":         {workWeek, "2026-12-23T17:00:01+02:00", "2026-12-24T08:00:00+02:00", time.Hour},
		"before it opens":                         {workWeek, "2026-12-23T06:00:00+02:00", "2026-12-23T08:00:00+02:00", time.Hour},
		"over the weekend":                        {workWeek, "2026-12-24T18:30:00+02:00", "2026-12-27T08:00:00+02:00", time.Hour},
		"the day counts in its own time zone":     {workWeek, "2026-12-26T23:00:00Z", "2026-12-27T08:00:00+02:00", time.Hour},
		"longer than any window":                  {workWeek, "2026-12-23T10:00:00+02:00", "", 11 * time.Hour},
		"after midnight, opened the day before":   {night, "2026-12-26T01:00:00Z", "2026-12-26T01:00:00Z", time.Hour},
		"after midnight, too late: next week":     {night, "2026-12-26T01:30:00Z", "2027-01-01T22:00:00Z", time.Hour},
		"over midnight on days that touch":        {always, "2026-12-23T23:59:00Z", "2026-12-23T23:59:00Z", 10 * time.Hour},
		"windows that touch or overlap are one":   {split, "2026-12-23T11:30:00Z", "2026-12-23T11:30:00Z", 2 * time.Hour},
		"the same weekday again, a week later":    {split, "2026-12-23T13:30:00Z", "2026-12-30T08:00:00Z", time.Hour},
		"winter time":                             {berlin, "2026-03-28T00:00:00Z", "2026-03-28T07:00:00Z", time.Hour},
		"summer time: the same hour on the clock": {berlin, "2026-03-29T00:00:00Z", "2026-03-29T06:00:00Z", time.Hour},
	} {
		got, ok := tc.w.Next(at(t, tc.now), tc.length)
		if ok != (tc.want != "") || ok && !got.Equal(at(t, tc.want)) {
			t.Errorf("%s: got %s %v, want %s", name, got, ok, tc.want)
		}
	}
}

func TestARunMustEndWithItsRecoveryWhileOpen(t *testing.T) {
	e := exp(func(s *experiment.Spec) { s.Recovery.Within = experiment.Duration(time.Minute) }) // 1 minute + 1 minute
	env := Environment{Windows: &workWeek}
	if err := AdmitWindow(env, e, at(t, "2026-12-23T17:58:00+02:00")); err != nil {
		t.Error(err)
	}
	err := AdmitWindow(env, e, at(t, "2026-12-23T17:58:01+02:00"))
	if rej, ok := AsRejection(err); !ok || rej.Code != CodeOutsideWindow || !strings.Contains(rej.Message, `take 2m0s with its recovery`) ||
		!strings.HasSuffix(rej.Message, "It can start from Thu 24 Dec, 08:00 (Africa/Cairo)") {
		t.Error(err)
	}
	// Extra traffic begins up to 70 seconds before the fault.
	e.Spec.Load = &experiment.Load{Type: "k6", Params: experiment.LoadParams{Pattern: experiment.PatternSteady}}
	if err := AdmitWindow(env, e, at(t, "2026-12-23T17:56:50+02:00")); err != nil {
		t.Error(err)
	}
	if err := AdmitWindow(env, e, at(t, "2026-12-23T17:56:51+02:00")); err == nil {
		t.Error("the time of the extra traffic before the fault must count too")
	}
	e.Spec.Load = nil
	short := WindowsConfig{Timezone: "UTC", Open: []Window{{Days: everyDay, From: "12:00", To: "12:01"}}}
	if err := AdmitWindow(Environment{Windows: &short}, e, at(t, "2026-12-23T12:00:00Z")); err == nil || !strings.Contains(err.Error(), "no time window is that long") {
		t.Error(err)
	}
	if err := AdmitWindow(Environment{}, e, at(t, "2026-12-23T03:00:00Z")); err != nil {
		t.Error("without windows every hour is allowed:", err)
	}
}

func TestWindowsAreValidated(t *testing.T) {
	ok := Window{Days: []string{"mon"}, From: "08:00", To: "24:00"}
	for name, tc := range map[string]struct {
		w    WindowsConfig
		want string // "" = valid
	}{
		"good":            {WindowsConfig{"Africa/Cairo", []Window{ok}}, ""},
		"no time zone":    {WindowsConfig{"", []Window{ok}}, "windows.timezone"},
		"unknown zone":    {WindowsConfig{"Cairo", []Window{ok}}, "windows.timezone"},
		"this computer's": {WindowsConfig{"Local", []Window{ok}}, "windows.timezone"},
		"nothing open":    {WindowsConfig{"UTC", nil}, "at least one window"},
		"no days":         {WindowsConfig{"UTC", []Window{{nil, "08:00", "18:00"}}}, "windows.open[0].days"},
		"unknown day":     {WindowsConfig{"UTC", []Window{ok, {[]string{"Monday"}, "08:00", "18:00"}}}, `windows.open[1].days: "Monday"`},
		"hour alone":      {WindowsConfig{"UTC", []Window{{ok.Days, "8", "18:00"}}}, "windows.open[0].from"},
		"one digit":       {WindowsConfig{"UTC", []Window{{ok.Days, "8:00", "18:00"}}}, "windows.open[0].from"},
		"opens at 24:00":  {WindowsConfig{"UTC", []Window{{ok.Days, "24:00", "18:00"}}}, "windows.open[0].from"},
		"no such time":    {WindowsConfig{"UTC", []Window{{ok.Days, "08:00", "25:00"}}}, "windows.open[0].to"},
	} {
		c := cfg()
		c.Environments["local"] = Environment{Prometheus: PrometheusConfig{URL: "http://p"}, Windows: &tc.w}
		if err := c.validate(); (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}
