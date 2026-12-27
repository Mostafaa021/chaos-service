// Package report renders a run result as JSON, JUnit XML (for Jenkins) and a
// human summary.
package report

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/runner"
)

// WriteJSON writes the full result.
func WriteJSON(path string, r *runner.Result) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

type junitSuites struct {
	XMLName xml.Name     `xml:"testsuites"`
	Suites  []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Errors   int         `xml:"errors,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Time     float64     `xml:"time,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Time      float64       `xml:"time,attr"`
	Failure   *junitMessage `xml:"failure,omitempty"`
	Error     *junitMessage `xml:"error,omitempty"`
	Skipped   *junitMessage `xml:"skipped,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
}

type junitMessage struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr,omitempty"`
	Body    string `xml:",chardata"`
}

// WriteJUnit writes one test case per run so Jenkins shows chaos results next to tests.
func WriteJUnit(path string, r *runner.Result) error {
	dur := r.FinishedAt.Sub(r.StartedAt).Seconds()
	c := junitCase{
		Name: r.Experiment, Classname: "chaos." + r.Environment, Time: dur,
		SystemOut: Summary(r),
	}
	s := junitSuite{Name: "chaos", Tests: 1, Time: dur}
	msg := &junitMessage{Message: string(r.Status) + ": " + r.Reason, Type: string(r.Status), Body: r.Reason}
	switch r.Status {
	case runner.StatusPassed, runner.StatusMeasured, runner.StatusDryRun:
	case runner.StatusFailed:
		c.Failure, s.Failures = msg, 1
	case runner.StatusError, runner.StatusNeedsManualIntervention:
		c.Error, s.Errors = msg, 1
	default:
		c.Skipped, s.Skipped = msg, 1
	}
	s.Cases = []junitCase{c}
	b, err := xml.MarshalIndent(junitSuites{Suites: []junitSuite{s}}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append([]byte(xml.Header), b...), 0o644)
}

// Summary is the human-readable end-of-run block.
func Summary(r *runner.Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run %s — %s (exit %d)\n", r.RunID, r.Status, r.ExitCode)
	fmt.Fprintf(&b, "  experiment : %s (version %s, env %s)\n", r.Experiment, r.Version, r.Environment)
	if r.Fault != "" {
		fmt.Fprintf(&b, "  fault      : %s\n", r.Fault)
	}
	fmt.Fprintf(&b, "  reason     : %s\n", r.Reason)
	if r.Page != "" {
		fmt.Fprintf(&b, "  page       : %s\n", r.Page)
	}
	fmt.Fprintf(&b, "  duration   : %s\n", r.FinishedAt.Sub(r.StartedAt).Round(time.Second))
	if r.Selection != nil && len(r.Selection.Selected) > 0 {
		n := make([]string, len(r.Selection.Selected))
		for i, t := range r.Selection.Selected {
			n[i] = t.Name
		}
		fmt.Fprintf(&b, "  targets    : %s (seed %d)\n", strings.Join(n, ", "), r.Seed)
	}
	if t := r.Traffic; t != nil {
		fmt.Fprintf(&b, "  traffic    : %s: %d sent, %d failed, %d never sent, %.0f ms on average\n", t.LoadParams, t.Sent, t.Failed, t.Dropped, t.AverageMs)
	}
	if l := r.Limit; l != nil {
		b.WriteString("  steps      : extra requests/s, sent, failed, average, result\n")
		for _, s := range l.Steps {
			fmt.Fprintf(&b, "    %6d  %6.0f  %5.1f%%  %6.0f ms  %s", s.Rate, s.Sent, 100*s.Failed, s.AverageMs, s.Result)
			if s.Why != "" {
				fmt.Fprintf(&b, ": %s", s.Why)
			}
			b.WriteByte('\n')
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "  meanwhile  : %s\n", n)
	}
	if r.RecoveredIn != nil {
		fmt.Fprintf(&b, "  recovered  : %s\n", r.RecoveredIn.Round(time.Millisecond))
	}
	phases := []string{"precheck", "observe", "recovery"}
	for _, p := range phases {
		m := r.Checks[p]
		if len(m) == 0 {
			continue
		}
		names := make([]string, 0, len(m))
		for k := range m {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			s := m[name]
			fmt.Fprintf(&b, "  %-9s  %-16s samples=%d min=%.4g max=%.4g last=%.4g violations=%d gaps=%d\n",
				p, name, s.Samples, s.Min, s.Max, s.Last, s.Violations, s.Gaps)
		}
	}
	if r.Rollback != nil {
		fmt.Fprintf(&b, "  rollback   : %d rolled back, %d failed, %d swept\n", r.Rollback.RolledBack, len(r.Rollback.Failed), len(r.Rollback.Swept))
	}
	if len(r.ManualSteps) > 0 || r.Page != "" && r.Status == runner.StatusNeedsManualIntervention {
		b.WriteString("  !!! FAULT MAY STILL BE ACTIVE — undo by hand:\n")
		for _, s := range r.ManualSteps {
			fmt.Fprintf(&b, "      %s\n", s)
		}
		if r.Page != "" {
			b.WriteString("      then: choose \"Retry rollback\" on its page\n")
		} else {
			fmt.Fprintf(&b, "      then: chaosctl cleanup --run-id %s\n", r.RunID)
		}
	}
	return b.String()
}

// PrintEvent renders one live event line (the CLI's version of the SSE stream).
func PrintEvent(w io.Writer, e runner.Event) {
	ts := e.Time.Format("15:04:05")
	switch e.Type {
	case "state":
		fmt.Fprintf(w, "%s  ▶ %-24s %s\n", ts, e.Status, e.Message)
	case "warn":
		fmt.Fprintf(w, "%s    ! %s\n", ts, e.Message)
	default:
		fmt.Fprintf(w, "%s    %s\n", ts, e.Message)
	}
}
