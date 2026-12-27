// Package blast picks which targets a fault hits (design §8): only eligible
// targets, never more than the blast radius, always leaving the minimum number
// of healthy replicas, chosen at random but reproducibly (seeded).
package blast

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"sort"
	"strings"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

type Outcome string

const (
	OK         Outcome = "ok"
	NoTargets  Outcome = "no-targets"   // selector matched nothing → Error
	NotOptedIn Outcome = "not-opted-in" // matches exist but none opted in → Rejected
	NoHealthy  Outcome = "no-healthy"   // opted in but none Ready, or all protected → Skipped
	TooFew     Outcome = "too-few"      // can't keep minHealthyRemaining → Skipped
)

type Selection struct {
	Outcome  Outcome          `json:"outcome"`
	Reason   string           `json:"reason,omitempty"`
	Selected []plugins.Target `json:"selected"`
	Eligible int              `json:"eligible"`
	Excluded []plugins.Target `json:"excluded,omitempty"`
	Seed     int64            `json:"seed"`
	// CappedBy says why fewer targets were hit than the blast radius asked for.
	CappedBy string `json:"cappedBy,omitempty"`
}

// DefaultBlastRadius is used when an experiment sets none: one target, keep one healthy.
var DefaultBlastRadius = experiment.BlastRadius{Mode: experiment.BlastCount, Value: 1, MinHealthyRemaining: 1}

// Select applies the blast radius. usesBlastRadius=false (single-target faults)
// selects every eligible target. maxTargets (guardrails.maxTargets, 0 = none)
// caps the count in every mode: 50 % of 20 replicas is 10, but never more
// than the guardrail allows.
func Select(candidates []plugins.Target, br *experiment.BlastRadius, usesBlastRadius bool, maxTargets int, seed int64) Selection {
	sel := Selection{Seed: seed}
	if len(candidates) == 0 {
		sel.Outcome, sel.Reason = NoTargets, "selector matched no targets"
		return sel
	}
	// Stable order first, so the seeded shuffle is reproducible.
	c := append([]plugins.Target(nil), candidates...)
	sort.Slice(c, func(i, j int) bool { return c[i].ID < c[j].ID })

	var eligible []plugins.Target
	optedIn := 0
	for _, t := range c {
		if t.OptedIn {
			optedIn++
		}
		if t.Eligible() {
			eligible = append(eligible, t)
			continue
		}
		if t.Reason == "" {
			switch {
			case !t.OptedIn:
				t.Reason = "not opted in"
			case !t.Ready:
				t.Reason = "not ready"
			}
		}
		sel.Excluded = append(sel.Excluded, t)
	}
	sel.Eligible = len(eligible)
	if optedIn == 0 {
		sel.Outcome, sel.Reason = NotOptedIn, fmt.Sprintf("%d target(s) matched but none is opted in (label %s=true)", len(c), plugins.OptInLabel)
		return sel
	}
	if len(eligible) == 0 {
		var why []string
		for _, t := range sel.Excluded {
			if t.OptedIn && !slices.Contains(why, t.Reason) {
				why = append(why, t.Reason)
			}
		}
		sel.Outcome, sel.Reason = NoHealthy, "no opted-in target can be hit: "+strings.Join(why, ", ")
		return sel
	}
	if !usesBlastRadius {
		sel.Outcome, sel.Selected = OK, eligible
		return sel
	}
	if br == nil {
		d := DefaultBlastRadius
		br = &d
	}
	total := len(eligible)
	count := br.Value
	if br.Mode == experiment.BlastPercent {
		count = int(math.Ceil(float64(total) * float64(br.Value) / 100))
	}
	if count > total {
		count = total
	}
	if maxTargets > 0 && count > maxTargets {
		count = maxTargets
		sel.CappedBy = fmt.Sprintf("guardrail maxTargets=%d", maxTargets)
	}
	// Leaving nothing healthy is a full outage, and only allowFullOutage may
	// ask for that: minHealthyRemaining: 0 alone still keeps one target healthy.
	minHealthy := br.MinHealthyRemaining
	if minHealthy < 1 && !br.AllowFullOutage {
		minHealthy = 1
	}
	if total-count < minHealthy && !br.AllowFullOutage {
		count = total - minHealthy
		if br.MinHealthyRemaining < 1 && count >= 1 {
			sel.CappedBy = "one target kept healthy (a full outage needs allowFullOutage)"
		}
	}
	if count < 1 {
		sel.Outcome = TooFew
		sel.Reason = fmt.Sprintf("%d ready target(s) and minHealthyRemaining=%d leaves nothing safe to hit", total, br.MinHealthyRemaining)
		if br.MinHealthyRemaining < 1 {
			sel.Reason = fmt.Sprintf("%d ready target(s): hitting all of them is a full outage, which needs allowFullOutage (minHealthyRemaining: 0 is not enough)", total)
		}
		return sel
	}
	r := rand.New(rand.NewSource(seed))
	r.Shuffle(len(eligible), func(i, j int) { eligible[i], eligible[j] = eligible[j], eligible[i] })
	sel.Outcome, sel.Selected = OK, eligible[:count]
	for _, t := range eligible[count:] {
		t.Reason = "spared by blast radius"
		sel.Excluded = append(sel.Excluded, t)
	}
	return sel
}
