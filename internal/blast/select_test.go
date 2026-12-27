package blast

import (
	"fmt"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

func ready(n int) []plugins.Target {
	out := make([]plugins.Target, n)
	for i := range out {
		out[i] = plugins.Target{ID: fmt.Sprintf("t%02d", i), Name: fmt.Sprintf("t%02d", i), Ready: true, OptedIn: true}
	}
	return out
}

func TestMaxTargetsCapsEveryMode(t *testing.T) {
	cases := []struct {
		name string
		br   experiment.BlastRadius
		n    int
		max  int
		want int
	}{
		{"percent under cap", experiment.BlastRadius{Mode: experiment.BlastPercent, Value: 50, MinHealthyRemaining: 1}, 4, 3, 2},
		{"percent over cap", experiment.BlastRadius{Mode: experiment.BlastPercent, Value: 50, MinHealthyRemaining: 1}, 20, 3, 3},
		{"count over cap", experiment.BlastRadius{Mode: experiment.BlastCount, Value: 5, MinHealthyRemaining: 1}, 20, 3, 3},
		{"no cap", experiment.BlastRadius{Mode: experiment.BlastPercent, Value: 50, MinHealthyRemaining: 1}, 20, 0, 10},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			br := c.br
			sel := Select(ready(c.n), &br, true, c.max, 1)
			if sel.Outcome != OK || len(sel.Selected) != c.want {
				t.Fatalf("selected %d (%s), want %d", len(sel.Selected), sel.Outcome, c.want)
			}
			if capped := sel.CappedBy != ""; capped != (c.max > 0 && c.want == c.max && c.name != "percent under cap") {
				t.Fatalf("CappedBy = %q", sel.CappedBy)
			}
			if len(sel.Selected)+len(sel.Excluded) != c.n {
				t.Fatal("every candidate must be either selected or excluded with a reason")
			}
		})
	}
}

func TestMinHealthyWinsOverBlastRadius(t *testing.T) {
	br := experiment.BlastRadius{Mode: experiment.BlastPercent, Value: 100, MinHealthyRemaining: 1}
	if sel := Select(ready(1), &br, true, 0, 1); sel.Outcome != TooFew {
		t.Fatalf("1 replica with minHealthyRemaining 1: %s, want too-few", sel.Outcome)
	}
}

// "Not ready" alone would send a tester looking for a broken service.
func TestSaysWhyNoTargetCanBeHit(t *testing.T) {
	for want, reasons := range map[string][]string{
		"no opted-in target can be hit: protected":                {"protected", "protected"},
		"no opted-in target can be hit: protected, pod not ready": {"protected", "pod not ready"},
	} {
		ts := append(ready(2), plugins.Target{ID: "x", Reason: "not opted in"})
		for i, r := range reasons {
			ts[i].Ready, ts[i].Reason = false, r
		}
		if sel := Select(ts, nil, true, 0, 1); sel.Outcome != NoHealthy || sel.Reason != want {
			t.Errorf("%v: %s %q, want %q", reasons, sel.Outcome, sel.Reason, want)
		}
	}
}

// Gap G1: minHealthyRemaining: 0 must not allow a full outage; only
// allowFullOutage may (and admission refuses that in Phase 1).
func TestZeroMinHealthyIsNotAFullOutage(t *testing.T) {
	one := experiment.BlastRadius{Mode: experiment.BlastCount, Value: 1, MinHealthyRemaining: 0}
	s := Select(ready(1), &one, true, 0, 1)
	if s.Outcome != TooFew || len(s.Selected) != 0 {
		t.Fatalf("single target with minHealthyRemaining 0: outcome %s, selected %d — want TooFew, nothing", s.Outcome, len(s.Selected))
	}
	all := experiment.BlastRadius{Mode: experiment.BlastPercent, Value: 100, MinHealthyRemaining: 0}
	s = Select(ready(3), &all, true, 0, 1)
	if s.Outcome != OK || len(s.Selected) != 2 || s.CappedBy == "" {
		t.Fatalf("100%% of 3 with minHealthyRemaining 0: selected %d (cappedBy %q) — want 2, one kept healthy", len(s.Selected), s.CappedBy)
	}
	full := experiment.BlastRadius{Mode: experiment.BlastCount, Value: 1, MinHealthyRemaining: 0, AllowFullOutage: true}
	if s = Select(ready(1), &full, true, 0, 1); s.Outcome != OK || len(s.Selected) != 1 {
		t.Fatalf("allowFullOutage should be the only way to hit the last target: %s %d", s.Outcome, len(s.Selected))
	}
}
