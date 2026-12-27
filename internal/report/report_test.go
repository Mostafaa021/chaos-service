package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/runner"
)

func TestJUnitMapping(t *testing.T) {
	cases := map[runner.Status]string{
		runner.StatusPassed:                  `failures="0" errors="0" skipped="0"`,
		runner.StatusFailed:                  `<failure`,
		runner.StatusError:                   `<error`,
		runner.StatusNeedsManualIntervention: `<error`,
		runner.StatusSkipped:                 `<skipped`,
		runner.StatusInconclusive:            `<skipped`,
	}
	for status, want := range cases {
		p := filepath.Join(t.TempDir(), "r.xml")
		r := &runner.Result{RunID: "r1", Experiment: "e", Environment: "local", Status: status, Reason: "why",
			StartedAt: time.Now(), FinishedAt: time.Now()}
		if err := WriteJUnit(p, r); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(p)
		if !strings.Contains(string(b), want) {
			t.Errorf("%s: %q not in\n%s", status, want, b)
		}
	}
}

func TestSummaryShowsManualSteps(t *testing.T) {
	r := &runner.Result{RunID: "r1", Status: runner.StatusNeedsManualIntervention, ManualSteps: []string{"docker start x"}}
	s := Summary(r)
	if !strings.Contains(s, "docker start x") || !strings.Contains(s, "chaosctl cleanup --run-id r1") {
		t.Fatalf("summary missing undo steps:\n%s", s)
	}
}

func TestSummaryTellsWhatElseChanged(t *testing.T) {
	s := Summary(&runner.Result{RunID: "r1", Status: runner.StatusPassed, Notes: []string{"pod b was evicted"}})
	if !strings.Contains(s, "meanwhile  : pod b was evicted\n") {
		t.Fatal(s)
	}
}

func TestSummaryOfASearchShowsItsSteps(t *testing.T) {
	r := &runner.Result{RunID: "r1", Status: runner.StatusMeasured, Reason: "holds 25 extra requests/s, breaks at 50", Limit: &runner.LimitResult{Held: 25, BrokeAt: 50, Steps: []runner.Step{
		{Rate: 25, Result: runner.StepHeld, Sent: 25, AverageMs: 95}, {Rate: 50, Result: runner.StepBroke, Why: "errors = 0.5 (max 0.01)", Sent: 49, Failed: 0.31, AverageMs: 2400}}}}
	s := Summary(r)
	for _, want := range []string{"Measured (exit 0)", "breaks at 50", "held", "31.0%", "broke: errors = 0.5"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q is missing in\n%s", want, s)
		}
	}
	if strings.Contains(s, "fault") {
		t.Errorf("there was no fault:\n%s", s)
	}
	p := filepath.Join(t.TempDir(), "junit.xml")
	if err := WriteJUnit(p, r); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `failures="0" errors="0" skipped="0"`) {
		t.Errorf("Measured is no problem for Jenkins:\n%s", b)
	}
}
