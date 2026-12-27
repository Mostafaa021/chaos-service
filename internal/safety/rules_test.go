package safety

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/docker"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/toxiproxy"
)

func TestRulesOfTheAppCanOnlyBeStricterThanTheFile(t *testing.T) {
	minutes := func(n int) experiment.Duration { return experiment.Duration(time.Duration(n) * time.Minute) }
	for name, tc := range map[string]struct {
		r    Rules
		want string // "" = allowed
	}{
		"nothing set":         {Rules{}, ""},
		"as strict as it is":  {Rules{MaxDuration: minutes(10), MaxBlastRadiusPercent: 50, MaxTargets: 3}, ""},
		"stricter":            {Rules{MaxDuration: minutes(1), MaxBlastRadiusPercent: 1, MaxTargets: 1, BlockedFaults: []string{docker.FaultContainerStop}, Windows: &workWeek}, ""},
		"longer":              {Rules{MaxDuration: minutes(11)}, "at most 10m0s"},
		"less than no time":   {Rules{MaxDuration: minutes(-1)}, "at most 10m0s"},
		"more of a service":   {Rules{MaxBlastRadiusPercent: 51}, "at most 50%"},
		"a negative share":    {Rules{MaxBlastRadiusPercent: -1}, "at most 50%"},
		"more targets":        {Rules{MaxTargets: 4}, "at most 3"},
		"negative targets":    {Rules{MaxTargets: -1}, "at most 3"},
		"a fault not in here": {Rules{BlockedFaults: []string{"kubernetes.pod-kill"}}, `"kubernetes.pod-kill"`},
		"unknown time zone":   {Rules{Windows: &WindowsConfig{Timezone: "Cairo", Open: workWeek.Open}}, "windows.timezone"},
	} {
		_, err := cfg().CheckRules("local", tc.r)
		if rej, ok := AsRejection(err); (err == nil) != (tc.want == "") || err != nil && (!ok || rej.Code != CodeInvalidParams || !strings.Contains(rej.Message, tc.want)) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
	fixed := cfg()
	fixed.Environments["local"] = Environment{Windows: &workWeek}
	if _, err := fixed.CheckRules("local", Rules{Windows: &workWeek}); err == nil || !strings.Contains(err.Error(), "settings file sets the opening hours") {
		t.Error(err)
	}
	r, err := cfg().CheckRules("local", Rules{BlockedFaults: []string{toxiproxy.FaultLatency, docker.FaultContainerStop, toxiproxy.FaultLatency}})
	if err != nil || !slices.Equal(r.BlockedFaults, []string{docker.FaultContainerStop, toxiproxy.FaultLatency}) {
		t.Errorf("each fault once, in order: %v %v", r.BlockedFaults, err)
	}
}

func TestOfFileAndRulesTheStricterOneCounts(t *testing.T) {
	c := cfg()
	strict := c.With("local", Rules{MaxDuration: experiment.Duration(30 * time.Second), MaxBlastRadiusPercent: 20, MaxTargets: 1,
		BlockedFaults: []string{docker.FaultContainerStop}, Windows: &workWeek})
	g, env := strict.Guardrails, strict.Environments["local"]
	if g.MaxDuration.D() != 30*time.Second || g.MaxBlastRadiusPercent != 20 || g.MaxTargets != 1 || env.Windows != &workWeek ||
		!slices.Equal(strict.FaultsIn(env), []string{toxiproxy.FaultLatency}) {
		t.Errorf("%+v %+v", g, env)
	}
	if _, err := Admit(strict, exp(nil), reg()); err == nil || !strings.Contains(err.Error(), CodeGuardrailExceeded) {
		t.Error("a minute is longer than 30 seconds:", err)
	}
	if _, err := Admit(c, exp(nil), reg()); err != nil || c.Environments["local"].Windows != nil {
		t.Error("the config of the file must stay as it is:", err)
	}

	// The file became stricter after the rules were set.
	c.Guardrails.MaxDuration, c.Guardrails.MaxBlastRadiusPercent, c.Guardrails.MaxTargets = experiment.Duration(time.Second), 5, 1
	night := WindowsConfig{Timezone: "UTC", Open: []Window{{Days: everyDay, From: "22:00", To: "02:00"}}}
	c.Environments["local"] = Environment{Windows: &night}
	late := c.With("local", Rules{MaxDuration: experiment.Duration(time.Minute), MaxBlastRadiusPercent: 20, MaxTargets: 2, Windows: &workWeek})
	if g := late.Guardrails; g.MaxDuration.D() != time.Second || g.MaxBlastRadiusPercent != 5 || g.MaxTargets != 1 || late.Environments["local"].Windows != &night {
		t.Errorf("%+v", late)
	}
}

func TestSwitchingOffFaultsLeavesTheOthersToTheFile(t *testing.T) {
	c := cfg()
	r := Rules{BlockedFaults: []string{docker.FaultContainerStop}}
	c.Guardrails.AllowedFaults = append(c.Guardrails.AllowedFaults, "new.fault") // added to the file later
	if s := c.With("local", r); !slices.Equal(s.FaultsIn(s.Environments["local"]), []string{toxiproxy.FaultLatency, "new.fault"}) {
		t.Error(s.Environments["local"].AllowedFaults)
	}
	r.BlockedFaults = c.Guardrails.AllowedFaults
	if s := c.With("local", r); len(s.FaultsIn(s.Environments["local"])) != 0 {
		t.Error("with every fault switched off none is allowed")
	}
}

func TestRulesAreStoredWithoutLosingAnything(t *testing.T) {
	in := Rules{MaxDuration: experiment.Duration(90 * time.Second), MaxTargets: 2, BlockedFaults: []string{"a.b"}, Windows: &workWeek}
	out, err := ParseRules(in.JSON())
	if err != nil || out.Changes(in) != "" || out.MaxDuration != in.MaxDuration {
		t.Fatalf("%+v %v from %s", out, err, in.JSON())
	}
	if r, err := ParseRules(Rules{}.JSON()); err != nil || r.Changes(Rules{}) != "" {
		t.Error(r, err)
	}
	for _, zero := range []string{`{"maxTargets":0}`, `{"maxBlastRadiusPercent":0}`, `{"maxDuration":"0s"}`} {
		if _, err := ParseRules([]byte(zero)); err == nil {
			t.Errorf("%s would count as not set", zero)
		}
	}
	// A newer server may know more limits: ignoring one would be the unsafe way.
	if _, err := ParseRules([]byte(`{"maxTargets":1,"maxCost":5}`)); err == nil {
		t.Error("an unknown rule must be an error")
	}
}

func TestChangesNameOldAndNew(t *testing.T) {
	before := Rules{MaxDuration: experiment.Duration(time.Minute), BlockedFaults: []string{"a.b"}, MaxTargets: 2}
	now := Rules{MaxBlastRadiusPercent: 25, BlockedFaults: []string{"a.b", "c.d"}, MaxTargets: 2, Windows: &workWeek}
	want := "longest run: 1m0s -> settings file; largest share of a service: settings file -> 25%; faults switched off: a.b -> a.b, c.d; " +
		"opening hours: settings file -> sun,mon,tue,wed,thu 08:00-18:00 (Africa/Cairo)"
	if got := now.Changes(before); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
