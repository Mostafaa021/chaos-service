// Package experiment holds the experiment model (design §5): loading it from
// YAML, applying defaults and validating its structure. Plugin-specific
// parameters are validated by the plugin itself (see internal/plugins).
package experiment

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	APIVersion = "chaos/v1"
	Kind       = "Experiment"
)

// Experiment is one versioned chaos experiment.
type Experiment struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind" json:"kind"`
	Metadata   Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec     `yaml:"spec" json:"spec"`

	// Version is a short content hash of the source file. A run is pinned to it.
	Version string `yaml:"-" json:"-"`
}

type Metadata struct {
	Name   string            `yaml:"name" json:"name"`
	Team   string            `yaml:"team" json:"team"`
	Labels map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

type Spec struct {
	Environment string       `yaml:"environment" json:"environment"`
	Target      Target       `yaml:"target" json:"target"`
	Fault       *Fault       `yaml:"fault,omitempty" json:"fault,omitempty"`
	BlastRadius *BlastRadius `yaml:"blastRadius,omitempty" json:"blastRadius,omitempty"`
	Duration    Duration     `yaml:"duration" json:"duration"`
	Load        *Load        `yaml:"load,omitempty" json:"load,omitempty"`
	SteadyState []Check      `yaml:"steadyState" json:"steadyState"`
	AbortWhen   []AbortRule  `yaml:"abortWhen,omitempty" json:"abortWhen,omitempty"`
	Recovery    Recovery     `yaml:"recovery" json:"recovery"`
	Observation Observation  `yaml:"observation" json:"observation"`
}

// Target describes what the experiment acts on.
//   - kubernetes: pods matching Selector in Namespace
//   - docker:     containers whose labels match Selector
//   - toxiproxy:  the proxy named in the fault params (Selector unused)
type Target struct {
	Kind      string            `yaml:"kind" json:"kind"`
	Namespace string            `yaml:"namespace,omitempty" json:"namespace,omitempty"`
	Selector  map[string]string `yaml:"selector,omitempty" json:"selector,omitempty"`
}

// Fault is a plugin name plus its parameters; the plugin validates Params.
type Fault struct {
	Type   string         `yaml:"type" json:"type"`
	Params map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

const (
	BlastCount   = "count"
	BlastPercent = "percent"
)

type BlastRadius struct {
	Mode                string `yaml:"mode" json:"mode"`
	Value               int    `yaml:"value" json:"value"`
	MinHealthyRemaining int    `yaml:"minHealthyRemaining" json:"minHealthyRemaining"`
	AllowFullOutage     bool   `yaml:"allowFullOutage,omitempty" json:"allowFullOutage,omitempty"`
}

// Load is extra traffic during the run, on top of what the services get anyway
// (design §15).
type Load struct {
	Type   string     `yaml:"type" json:"type"` // k6
	Params LoadParams `yaml:"params" json:"params"`
}

// Traffic patterns.
const (
	LoadTypeK6 = "k6"

	PatternSteady = "steady" // Rate all the time
	PatternRamp   = "ramp"   // grows from Rate to Peak while the fault is in place
	PatternSpike  = "spike"  // Rate, and Peak for PeakFor while the fault is in place
	PatternSteps  = "steps"  // no fault: from Rate to Peak in steps, until a check breaks (design §15.9)
)

// LoadParams says how much traffic goes where. Target is a name from the
// environment's list, never an address.
type LoadParams struct {
	Target  string   `yaml:"target" json:"target"`
	Pattern string   `yaml:"pattern" json:"pattern"`
	Rate    int      `yaml:"rate" json:"rate"` // requests per second
	Peak    int      `yaml:"peak,omitempty" json:"peak,omitempty"`
	PeakFor Duration `yaml:"peakFor,omitempty" json:"peakFor,omitempty"`
	// Only for steps.
	Step    int      `yaml:"step,omitempty" json:"step,omitempty"`       // requests per second added each time
	StepFor Duration `yaml:"stepFor,omitempty" json:"stepFor,omitempty"` // how long each step lasts
	Goal    int      `yaml:"goal,omitempty" json:"goal,omitempty"`       // the step that must hold, 0 = just measure
}

// StepCount is the number of steps from Rate to Peak, 0 if they don't add up.
func (p LoadParams) StepCount() int {
	if p.Rate < 1 || p.Step < 1 || p.Peak <= p.Rate || (p.Peak-p.Rate)%p.Step != 0 {
		return 0
	}
	return (p.Peak-p.Rate)/p.Step + 1
}

// SearchesLimit reports whether the experiment looks for the traffic a service
// can take. It is the only kind without a fault.
func (e *Experiment) SearchesLimit() bool {
	return e.Spec.Load != nil && e.Spec.Load.Params.Pattern == PatternSteps
}

// Extra traffic begins before the fault: it rises, has some time to arrive, and
// is held until the health checks see nothing else.
const (
	TrafficRise  = 10 * time.Second
	TrafficReach = 30 * time.Second
	TrafficHold  = 30 * time.Second
)

// Longest is how long a healthy run can take, from its first traffic to the end
// of its recovery.
func (e *Experiment) Longest() time.Duration {
	d := e.Spec.Duration.D() + e.Spec.Recovery.Within.D()
	if e.Spec.Load != nil && !e.SearchesLimit() {
		d += TrafficRise + TrafficReach + TrafficHold
	}
	return d
}

// FaultType is the name of the fault, "" if there is none.
func (e *Experiment) FaultType() string {
	if e.Spec.Fault == nil {
		return ""
	}
	return e.Spec.Fault.Type
}

// Highest is the most requests per second the traffic reaches.
func (p LoadParams) Highest() int { return max(p.Rate, p.Peak) }

func (p LoadParams) String() string {
	switch p.Pattern {
	case PatternRamp:
		return fmt.Sprintf("%d requests/s to %s, growing to %d during the fault", p.Rate, p.Target, p.Peak)
	case PatternSteps:
		return fmt.Sprintf("%d to %d requests/s to %s, %d more every %s", p.Rate, p.Peak, p.Target, p.Step, p.StepFor)
	case PatternSpike:
		return fmt.Sprintf("%d requests/s to %s, with %d for %s during the fault", p.Rate, p.Target, p.Peak, p.PeakFor)
	}
	return fmt.Sprintf("%d requests/s to %s", p.Rate, p.Target)
}

// Check is one steady-state hypothesis: Query must stay within [Min, Max].
type Check struct {
	Name  string   `yaml:"name" json:"name"`
	Query string   `yaml:"query" json:"query"`
	Min   *float64 `yaml:"min,omitempty" json:"min,omitempty"`
	Max   *float64 `yaml:"max,omitempty" json:"max,omitempty"`
	// For is how long the value must stay out of bounds before the hypothesis
	// counts as broken. 0 (default) = the first bad sample. Set it to tolerate a
	// short blip; it must be shorter than spec.duration to mean anything.
	For Duration `yaml:"for,omitempty" json:"for,omitempty"`
}

// Within reports whether v satisfies the check's bounds.
func (c Check) Within(v float64) bool {
	if c.Min != nil && v < *c.Min {
		return false
	}
	if c.Max != nil && v > *c.Max {
		return false
	}
	return true
}

// Bounds renders the limits for humans, e.g. "max 0.01".
func (c Check) Bounds() string {
	return bounds(c.Min, c.Max)
}

// AbortRule stops the run early when the referenced check stays outside
// its own (looser) bounds for the whole For duration.
type AbortRule struct {
	Ref string   `yaml:"ref" json:"ref"`
	Min *float64 `yaml:"min,omitempty" json:"min,omitempty"`
	Max *float64 `yaml:"max,omitempty" json:"max,omitempty"`
	For Duration `yaml:"for" json:"for"`
}

func (a AbortRule) Breached(v float64) bool {
	if a.Min != nil && v < *a.Min {
		return true
	}
	if a.Max != nil && v > *a.Max {
		return true
	}
	return false
}

func (a AbortRule) Bounds() string { return bounds(a.Min, a.Max) }

type Recovery struct {
	// Within is how long the system may take to return to steady state after rollback.
	Within Duration `yaml:"within" json:"within"`
}

type Observation struct {
	// Interval between metric samples while observing.
	Interval Duration `yaml:"interval" json:"interval"`
	// MaxGaps is how many consecutive failed / empty samples abort the run ("blind = abort").
	MaxGaps int `yaml:"maxGaps" json:"maxGaps"`
}

// Duration is a time.Duration that reads "5m", "30s" from YAML.
type Duration time.Duration

func (d Duration) D() time.Duration { return time.Duration(d) }

func (d Duration) String() string { return time.Duration(d).String() }

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return fmt.Errorf("line %d: duration must be a string like 30s or 5m", n.Line)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: invalid duration %q", n.Line, s)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

// MarshalText makes JSON use the same "1m30s" form as YAML. There is no JSON
// decoder on purpose: Parse reads JSON too (it is valid YAML), strictly.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

func bounds(min, max *float64) string {
	switch {
	case min != nil && max != nil:
		return fmt.Sprintf("%g..%g", *min, *max)
	case min != nil:
		return fmt.Sprintf("min %g", *min)
	case max != nil:
		return fmt.Sprintf("max %g", *max)
	}
	return "no bounds"
}
