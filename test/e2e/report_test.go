//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The suite writes a Markdown report of every run to docs/reports/
// (E2E_REPORT=0 turns it off), so a local run leaves a dated record of what
// was checked and what happened, next to the docs that describe it.

type command struct {
	Args    string
	Exit    int
	Verdict string // "Run … — Passed (exit 0)" line, if any
	Reason  string
	Tail    string // last lines of output, kept for failed scenarios
}

type scenarioResult struct {
	Name     string
	Passed   bool
	Duration time.Duration
	Commands []command
}

var (
	resMu     sync.Mutex
	results   []*scenarioResult
	current   *scenarioResult
	suiteFrom time.Time
)

var (
	verdictRe = regexp.MustCompile(`(?m)^Run \S+ — .+$`)
	reasonRe  = regexp.MustCompile(`(?m)^\s+reason\s+: (.+)$`)
)

func beginScenario(name string) {
	resMu.Lock()
	defer resMu.Unlock()
	current = &scenarioResult{Name: name}
	results = append(results, current)
}

func endScenario(passed bool, d time.Duration) {
	resMu.Lock()
	defer resMu.Unlock()
	if current != nil {
		current.Passed, current.Duration = passed, d
	}
}

func recordCommand(args []string, exit int, out string) {
	resMu.Lock()
	defer resMu.Unlock()
	if current == nil {
		return
	}
	short := make([]string, len(args))
	for i, a := range args {
		short[i] = a
		if strings.HasPrefix(a, os.TempDir()) { // a file that the scenario wrote
			short[i] = filepath.Base(a)
		}
	}
	joined := strings.Join(short, " ")
	// Paths relative to the repo, so the report reads the same on any machine.
	joined = strings.ReplaceAll(joined, root+string(filepath.Separator), "")
	joined = strings.ReplaceAll(filepath.ToSlash(joined), filepath.ToSlash(root)+"/", "")
	c := command{Args: joined, Exit: exit, Verdict: verdictRe.FindString(out)}
	if m := reasonRe.FindStringSubmatch(out); m != nil {
		c.Reason = m[1]
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) > 25 {
		lines = lines[len(lines)-25:]
	}
	c.Tail = strings.Join(lines, "\n")
	current.Commands = append(current.Commands, c)
}

func gitInfo() string {
	rev, err := exec.Command("git", "-C", root, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	s := strings.TrimSpace(string(rev))
	if dirty, _ := exec.Command("git", "-C", root, "status", "--porcelain").Output(); len(dirty) > 0 {
		s += " + uncommitted changes"
	}
	return s
}

func writeReport(exitCode int) {
	if os.Getenv("E2E_REPORT") == "0" || len(results) == 0 {
		return
	}
	end := time.Now()
	dir := filepath.Join(root, "docs", "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logf("report: %v", err)
		return
	}
	pass := 0
	for _, r := range results {
		if r.Passed {
			pass++
		}
	}
	verdict := "PASS"
	if pass != len(results) || exitCode != 0 {
		verdict = "FAIL"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# E2E report — %s — %s — %s\n\n", suiteFrom.Format("2006-01-02 15:04:05"), storageName(), verdict)
	fmt.Fprintf(&b, "| | |\n|---|---|\n")
	fmt.Fprintf(&b, "| Result | **%s**: %d of %d scenarios passed |\n", verdict, pass, len(results))
	fmt.Fprintf(&b, "| Started | %s |\n| Finished | %s (%s) |\n", suiteFrom.Format(time.RFC3339), end.Format(time.RFC3339), end.Sub(suiteFrom).Round(time.Second))
	fmt.Fprintf(&b, "| Storage | %s |\n", storageName())
	fmt.Fprintf(&b, "| Code | `%s` |\n", gitInfo())
	fmt.Fprintf(&b, "| Go / OS | %s / %s-%s |\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	switch storageKind {
	case "nodes":
		b.WriteString("| Cluster | kind, made for this run: one main node and two workers |\n\n")
		b.WriteString("After every scenario the suite checks that both nodes work and that each has a ready copy of both services.\n\n")
	case "pods":
		fmt.Fprintf(&b, "| Cluster | context `%s` |\n\n", podsContext)
		b.WriteString("After every scenario the suite checks that the three `payment-service` pods are ready and answer without errors.\n\n")
	case "cluster":
		b.WriteString("| Cluster | kind (context `kind-chaos`), Chaos Mesh; the demo mesh was stopped |\n\n")
		b.WriteString("After every scenario the suite checks the safety invariant: no Chaos Mesh object left in any namespace, no stress process left, all `payment-service` pods ready and answering fast, traffic back.\n\n")
	default:
		fmt.Fprintf(&b, "| Mesh | %d containers, project `%s` (Go, .NET, Java, Node.js) |\n\n", meshContainers, project)
		b.WriteString("After every scenario the suite checks the safety invariant: no chaos toxic left, no Docker run marker left, all mesh containers running and healthy, gateway error rate back under 1 %.\n\n")
	}
	b.WriteString("## Scenarios\n\n| Scenario | Result | Time | chaosctl verdicts |\n|---|---|---|---|\n")
	for _, r := range results {
		res := "✅ pass"
		if !r.Passed {
			res = "❌ FAIL"
		}
		var vs []string
		for _, c := range r.Commands {
			v := c.Verdict
			switch {
			case c.Exit == -1:
				v = "killed by the test"
			case v == "":
				v = fmt.Sprintf("exit %d", c.Exit)
			default:
				if j := strings.Index(v, " — "); j >= 0 {
					v = v[j+len(" — "):]
				}
			}
			vs = append(vs, "`"+strings.ReplaceAll(c.Args, "|", "\\|")+"` → "+strings.ReplaceAll(v, "|", "\\|"))
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", strings.ReplaceAll(r.Name, "|", "\\|"), res, r.Duration.Round(time.Second), strings.Join(vs, "<br>"))
	}
	b.WriteString("\n## Details\n")
	for _, r := range results {
		fmt.Fprintf(&b, "\n### %s — %s\n\n", r.Name, map[bool]string{true: "pass", false: "FAIL"}[r.Passed])
		if len(r.Commands) == 0 {
			b.WriteString("Checked in-process (no chaosctl command).\n")
			continue
		}
		for _, c := range r.Commands {
			if c.Exit == -1 {
				fmt.Fprintf(&b, "- `%s` → killed by the test (simulates a lost process)\n", commandName(c.Args))
				continue
			}
			fmt.Fprintf(&b, "- `%s` → exit %d", commandName(c.Args), c.Exit)
			if c.Reason != "" {
				fmt.Fprintf(&b, ": %s", c.Reason)
			}
			b.WriteString("\n")
			if !r.Passed {
				fmt.Fprintf(&b, "\n  ```text\n%s\n  ```\n", indent(c.Tail, "  "))
			}
		}
	}
	if verdict == "FAIL" {
		b.WriteString("\nThe full output of a failed scenario is in the `go test -v` log.\n")
	}
	name := fmt.Sprintf("e2e-%s-%s.md", suiteFrom.Format("2006-01-02_150405"), storageKind)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		logf("report: %v", err)
		return
	}
	logf("report written: %s", path)
}

func indent(s, p string) string { return p + strings.ReplaceAll(s, "\n", "\n"+p) }

func storageName() string {
	switch storageKind {
	case "nodes":
		return "command line on a cluster with several nodes"
	case "pods":
		return "command line on the cluster " + podsContext
	case "cluster":
		return "chaos server with the Kubernetes cluster"
	case "server":
		return "chaos server on SQL Server"
	case "jenkins":
		return "a real Jenkins with the chaos server"
	}
	return storageKind + " storage"
}

// commandName is what a report calls a verdict: a chaosctl command, or a run
// that was started over the server's API ("(server) run ID").
func commandName(args string) string {
	if id, ok := strings.CutPrefix(args, "(server) "); ok {
		return "server: " + id
	}
	if build, ok := strings.CutPrefix(args, "(Jenkins) "); ok {
		return "Jenkins: " + build
	}
	return "chaosctl " + args
}
