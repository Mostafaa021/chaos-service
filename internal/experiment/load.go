package experiment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"gopkg.in/yaml.v3"
)

// Defaults applied when the experiment leaves a field empty.
const (
	DefaultObservationInterval = 5 * time.Second
	DefaultMaxGaps             = 3
	DefaultRecoveryWithin      = 2 * time.Minute
	DefaultPeakFor             = 30 * time.Second
	DefaultStepFor             = time.Minute

	// SettleFor is the first part of a step, which doesn't count: the ready-made
	// checks look back this far, so they still see the step before.
	SettleFor  = 30 * time.Second
	minStepFor = SettleFor + 10*time.Second
	maxStepFor = time.Hour
	maxSteps   = 20

	// MaxObservationInterval bounds the gap between two heartbeats of a run
	// (one per observation tick, and one per recovery poll). It must stay well
	// under rollback.StaleAfter, or a live run looks dead: a retry or
	// `cleanup` would roll back its fault mid-run and run it twice.
	MaxObservationInterval = 30 * time.Second

	// maxNameLength is what a shared store has room for (UTF-16 units).
	maxNameLength = 256
)

// LoadFile reads, decodes, defaults and validates an experiment file.
func LoadFile(path string) (*Experiment, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse decodes an experiment strictly: unknown fields are errors, so a typo
// like "maxx:" can never silently disable a threshold.
func Parse(b []byte) (*Experiment, error) {
	dec := yaml.NewDecoder(bytes.NewReader(jsonAsYAML(b)))
	dec.KnownFields(true)
	var e Experiment
	if err := dec.Decode(&e); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("experiment file is empty")
		}
		return nil, fmt.Errorf("decode experiment: %w", err)
	}
	sum := sha256.Sum256(b)
	e.Version = hex.EncodeToString(sum[:])[:12]
	e.applyDefaults()
	if err := e.Validate(); err != nil {
		return nil, err
	}
	return &e, nil
}

var jsonString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// jsonAsYAML rewrites the strings of a JSON document so that the YAML parser
// takes them. YAML reads all of JSON except a few string forms: "\/", characters
// written as two \u escapes (how many JSON libraries send emoji) and raw
// control characters such as DEL. Anything that is not JSON is left alone.
func jsonAsYAML(b []byte) []byte {
	if !json.Valid(b) {
		return b
	}
	return jsonString.ReplaceAllFunc(b, func(lit []byte) []byte {
		var s string
		if json.Unmarshal(lit, &s) != nil {
			return lit
		}
		return []byte(strconv.QuoteToASCII(s)) // its escapes all exist in YAML
	})
}

func (e *Experiment) applyDefaults() {
	s := &e.Spec
	if s.Observation.Interval == 0 {
		s.Observation.Interval = Duration(DefaultObservationInterval)
	}
	if s.Observation.MaxGaps == 0 {
		s.Observation.MaxGaps = DefaultMaxGaps
	}
	if s.Recovery.Within == 0 {
		s.Recovery.Within = Duration(DefaultRecoveryWithin)
	}
	if s.BlastRadius != nil && s.BlastRadius.Mode == "" {
		s.BlastRadius.Mode = BlastPercent
	}
	if s.Load != nil && s.Load.Params.Pattern == PatternSpike && s.Load.Params.PeakFor == 0 {
		s.Load.Params.PeakFor = Duration(DefaultPeakFor)
	}
	if e.SearchesLimit() {
		p := &s.Load.Params
		if p.StepFor == 0 {
			p.StepFor = Duration(DefaultStepFor)
		}
		if s.Duration == 0 {
			s.Duration = p.stepsTake()
		}
	}
}

// stepsTake is the length of all steps, 0 if they are not valid.
func (p LoadParams) stepsTake() Duration {
	n := p.StepCount()
	if n > maxSteps || p.StepFor.D() < minStepFor || p.StepFor.D() > maxStepFor {
		return 0
	}
	return Duration(n) * p.StepFor
}

// validate checks the traffic. Whether the target exists and the rate is
// allowed is decided at admission.
func (l *Load) validate(duration Duration, add func(string, ...any)) {
	p := l.Params
	if l.Type != LoadTypeK6 {
		add("spec.load.type must be %s", LoadTypeK6)
	}
	if p.Target == "" {
		add("spec.load.params.target is required")
	}
	if p.Rate < 1 {
		add("spec.load.params.rate must be at least 1 request per second")
	}
	switch p.Pattern {
	case PatternSteady:
		if p.Peak != 0 {
			add("spec.load.params.peak is only for the patterns ramp and spike")
		}
	case PatternSteps:
		p.validateSteps(add)
	case PatternRamp, PatternSpike:
		if p.Peak <= p.Rate {
			add("spec.load.params.peak must be higher than rate")
		}
	default:
		add("spec.load.params.pattern must be steady, ramp, spike or steps")
	}
	if p.Pattern != PatternSteps && (p.Step != 0 || p.StepFor != 0 || p.Goal != 0) {
		add("spec.load.params.step, stepFor and goal are only for the pattern steps")
	}
	switch {
	case p.Pattern != PatternSpike:
		if p.PeakFor != 0 {
			add("spec.load.params.peakFor is only for the pattern spike")
		}
	case p.PeakFor.D() < time.Second:
		add("spec.load.params.peakFor must be at least 1s")
	case duration > 0 && p.PeakFor > duration/3*2: // it starts after a third
		add("spec.load.params.peakFor (%s) must be at most two thirds of spec.duration (%s), or the spike would outlast the fault", p.PeakFor, duration)
	}
}

func (p LoadParams) validateSteps(add func(string, ...any)) {
	if p.Step < 1 {
		add("spec.load.params.step must be at least 1 request per second")
	}
	if p.Peak <= p.Rate {
		add("spec.load.params.peak must be higher than rate")
	}
	n := p.StepCount()
	switch {
	case n == 0 && p.Rate >= 1 && p.Step >= 1 && p.Peak > p.Rate:
		add("spec.load.params.peak (%d) must be one of the steps: rate (%d) plus a multiple of step (%d)", p.Peak, p.Rate, p.Step)
	case n > maxSteps:
		add("spec.load.params: %d steps are too many, at most %d", n, maxSteps)
	}
	if p.StepFor.D() < minStepFor || p.StepFor.D() > maxStepFor {
		add("spec.load.params.stepFor must be between %s and %s: the first %s of a step don't count", minStepFor, maxStepFor, SettleFor)
	}
	if p.Goal != 0 && n > 0 && (p.Goal < p.Rate || p.Goal > p.Peak || (p.Goal-p.Rate)%p.Step != 0) {
		add("spec.load.params.goal (%d) must be one of the steps: %d, %d, up to %d", p.Goal, p.Rate, p.Rate+p.Step, p.Peak)
	}
}

// ValidationError lists every problem found, so the user fixes them in one go.
type ValidationError struct{ Problems []string }

func (v *ValidationError) Error() string {
	return "invalid experiment:\n  - " + strings.Join(v.Problems, "\n  - ")
}

// Validate checks structure only. Plugin params, guardrails and opt-in are
// checked at admission (internal/safety).
func (e *Experiment) Validate() error {
	var p []string
	add := func(format string, a ...any) { p = append(p, fmt.Sprintf(format, a...)) }

	if e.APIVersion != APIVersion {
		add("apiVersion must be %q", APIVersion)
	}
	if e.Kind != Kind {
		add("kind must be %q", Kind)
	}
	if e.Metadata.Name == "" {
		add("metadata.name is required")
	}
	if len(utf16.Encode([]rune(e.Metadata.Name))) > maxNameLength {
		add("metadata.name must have at most %d characters", maxNameLength)
	}
	if len(utf16.Encode([]rune(e.Metadata.Team))) > maxNameLength {
		add("metadata.team must have at most %d characters", maxNameLength)
	}
	finite := func(where string, limits ...*float64) {
		for _, l := range limits {
			if l != nil && (math.IsInf(*l, 0) || math.IsNaN(*l)) {
				add("%s: min and max must be finite numbers, leave out a limit you don't need", where)
			}
		}
	}
	s := e.Spec
	if s.Environment == "" {
		add("spec.environment is required")
	}
	search := e.SearchesLimit()
	// within is how long a check has to break, and an abort rule to fire.
	within, abortWithin, what := s.Duration, s.Duration, "spec.duration"
	if search {
		p := s.Load.Params
		within, abortWithin, what = p.StepFor-Duration(SettleFor), p.StepFor, "the part of a step that counts"
		if s.Fault != nil {
			add("spec.fault is not possible with the pattern steps: it looks for the limit without a fault")
		}
		if s.Target.Kind != "" || s.Target.Namespace != "" || len(s.Target.Selector) > 0 || s.BlastRadius != nil {
			add("spec.target and spec.blastRadius belong to a fault, leave them out with the pattern steps")
		}
		if take := p.stepsTake(); take > 0 && s.Duration != take {
			add("spec.duration is calculated with the pattern steps (%s here), leave it out", take)
		}
		if within > 0 && s.Observation.Interval > within/2 {
			add("spec.observation.interval (%s) must be at most half of what counts of a step (%s)", s.Observation.Interval, within)
		}
	}
	switch s.Target.Kind {
	case "kubernetes":
		if s.Target.Namespace == "" {
			add("spec.target.namespace is required for kubernetes targets")
		}
		if len(s.Target.Selector) == 0 {
			add("spec.target.selector is required for kubernetes targets")
		}
	case "docker":
		if len(s.Target.Selector) == 0 {
			add("spec.target.selector (container labels) is required for docker targets")
		}
	case "toxiproxy":
	case "":
		if search {
			break
		}
		add("spec.target.kind is required (kubernetes, docker or toxiproxy)")
	default:
		add("spec.target.kind %q is not supported (kubernetes, docker or toxiproxy)", s.Target.Kind)
	}
	if s.Fault == nil {
		if !search {
			add("spec.fault is required (only the traffic pattern steps works without one)")
		}
	} else if s.Fault.Type == "" {
		add("spec.fault.type is required")
	}
	if s.Load != nil {
		s.Load.validate(s.Duration, add)
	}
	if s.Duration <= 0 && !search {
		add("spec.duration must be greater than 0")
	}
	if br := s.BlastRadius; br != nil {
		switch br.Mode {
		case BlastCount:
			if br.Value < 1 {
				add("spec.blastRadius.value must be >= 1 in count mode")
			}
		case BlastPercent:
			if br.Value < 1 || br.Value > 100 {
				add("spec.blastRadius.value must be 1..100 in percent mode")
			}
		default:
			add("spec.blastRadius.mode must be count or percent")
		}
		if br.MinHealthyRemaining < 0 {
			add("spec.blastRadius.minHealthyRemaining must be >= 0")
		}
	}
	if len(s.SteadyState) == 0 {
		add("spec.steadyState needs at least one check — without it the result means nothing")
	}
	names := map[string]bool{}
	for i, c := range s.SteadyState {
		if c.Name == "" {
			add("spec.steadyState[%d].name is required", i)
		}
		if names[c.Name] {
			add("spec.steadyState name %q is duplicated", c.Name)
		}
		names[c.Name] = true
		if strings.TrimSpace(c.Query) == "" {
			add("spec.steadyState[%d].query is required", i)
		}
		if c.Min == nil && c.Max == nil {
			add("spec.steadyState[%d] (%s) needs min or max", i, c.Name)
		}
		finite(fmt.Sprintf("spec.steadyState[%d]", i), c.Min, c.Max)
		if c.For < 0 {
			add("spec.steadyState[%d].for must be >= 0", i)
		} else if c.For > 0 && within > 0 && c.For >= within {
			add("spec.steadyState[%d].for (%s) must be shorter than %s (%s), or the check could never fail", i, c.For, what, within)
		}
	}
	for i, a := range s.AbortWhen {
		if !names[a.Ref] {
			add("spec.abortWhen[%d].ref %q does not match any steadyState name", i, a.Ref)
		}
		if a.Min == nil && a.Max == nil {
			add("spec.abortWhen[%d] needs min or max", i)
		}
		finite(fmt.Sprintf("spec.abortWhen[%d]", i), a.Min, a.Max)
		if a.For < 0 {
			add("spec.abortWhen[%d].for must be >= 0", i)
		} else if a.For > 0 && abortWithin > 0 && a.For >= abortWithin {
			add("spec.abortWhen[%d].for (%s) must be shorter than %s (%s), or the rule could never fire", i, a.For, map[bool]string{false: "spec.duration", true: "a step"}[search], abortWithin)
		}
	}
	if s.Recovery.Within < 0 {
		add("spec.recovery.within must be >= 0 (0 = the default, %s)", DefaultRecoveryWithin)
	}
	if s.Observation.Interval.D() < time.Second {
		add("spec.observation.interval must be at least 1s")
	} else if s.Observation.Interval.D() > MaxObservationInterval {
		add("spec.observation.interval must be at most %s (it is also the heartbeat: a longer gap makes a live run look dead)", MaxObservationInterval)
	}
	if s.Observation.MaxGaps < 1 {
		add("spec.observation.maxGaps must be >= 1")
	}
	if len(p) > 0 {
		return &ValidationError{Problems: p}
	}
	return nil
}
