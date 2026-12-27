// Package plugins defines the contracts every fault injector and metric source
// implements (design §19) and a registry to look them up by name.
//
// The contract that keeps the tool safe:
//   - Rollback is idempotent and works from the Target + run ID alone (Undo may
//     be nil when a crash happened between "intent" and "applied").
//   - Everything an injector creates is tagged with the run ID, so Sweep can
//     find leftovers even if the rollback record is lost.
package plugins

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"gopkg.in/yaml.v3"
)

// Label put on (or required on) everything the tool touches.
const (
	OptInLabel = "chaos.company/enabled"
	RunIDLabel = "chaos.company/run-id"
)

// Target is one concrete thing a fault can hit: a pod, a container, a proxy.
type Target struct {
	Kind    string            `json:"kind"`             // kubernetes | docker | toxiproxy
	ID      string            `json:"id"`               // stable reference used for rollback
	Name    string            `json:"name"`             // for humans
	Ready   bool              `json:"ready"`            // healthy right now
	OptedIn bool              `json:"optedIn"`          // owner allowed chaos on it
	Reason  string            `json:"reason,omitempty"` // why it is not eligible
	Meta    map[string]string `json:"meta,omitempty"`   // snapshot data the plugin needs later
}

// Eligible reports whether the target may be chosen.
func (t Target) Eligible() bool { return t.Ready && t.OptedIn }

// Undo is what an injector needs to reverse one injection.
type Undo map[string]string

// ParamDoc documents one fault parameter for `chaosctl plugins` and the web app,
// which builds its form from it. ValidateParams stays the only judge of a value.
type ParamDoc struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required"`
	Default     string `json:"default,omitempty"`
	Description string `json:"description"`
	// What the form offers: a fixed list, or the limits of a number.
	Options []string `json:"options,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
}

// Limit is a Min or Max of a ParamDoc.
func Limit(v float64) *float64 { return &v }

// Info describes an injector.
type Info struct {
	Name        string `json:"name"`       // e.g. toxiproxy.latency
	TargetKind  string `json:"targetKind"` // kubernetes | docker | toxiproxy
	Description string `json:"description"`
	// UsesBlastRadius is false for faults with a single target (a proxy);
	// those limit impact with their own params (e.g. toxicity).
	UsesBlastRadius bool       `json:"usesBlastRadius"`
	Params          []ParamDoc `json:"params"`
}

// ErrStillFaulty from Verify means the fault is still active after rollback:
// the run must end in NeedsManualIntervention. Any other Verify error means
// "not recovered yet".
var ErrStillFaulty = errors.New("fault still active")

// ErrPlatformUnavailable from Verify or CheckActive means the platform (the
// Kubernetes API, the Docker daemon, Toxiproxy) could not be reached, so the
// state is unknown. During verification that makes recovery unmeasured
// (Inconclusive), not "not recovered" (Failed).
var ErrPlatformUnavailable = errors.New("platform unreachable")

// ErrFaultLost from CheckActive means the fault is no longer in place although
// the tool did not roll it back (a Toxiproxy restart, someone restarting a
// stopped container). Whatever was observed after that is not evidence.
var ErrFaultLost = errors.New("fault no longer active")

// ErrRefused from Inject means the platform protects this target, so nothing was
// changed there: a disruption budget in Kubernetes. It is no error of the tool.
var ErrRefused = errors.New("refused")

// ActiveChecker is optional. Injectors whose fault can vanish on its own
// implement it; the runner calls it every observation tick for every applied
// injection. A fault that is instant (pod kill) has nothing to check.
type ActiveChecker interface {
	CheckActive(ctx context.Context, runID string, t Target, undo Undo) error
}

// ChangeWatcher is optional: an injector that can tell what else changes at the
// target during a run, such as a deploy (design §16).
type ChangeWatcher interface {
	// WatchChanges remembers how the target is now. The returned function compares
	// it with that. selected are the targets of the run: what happens to them is
	// the run's own doing.
	WatchChanges(ctx context.Context, target experiment.Target, selected []Target) (func(context.Context) (Changes, error), error)
}

// Changes is what happened to the target since the last look.
type Changes struct {
	Deploy string   // a new version is rolled out: what is measured now is not evidence
	Gone   string   // the target was deleted: there is nothing left to test
	Notes  []string // each told once: it may disturb the measurements, but the run goes on
}

// Unavailable wraps err as ErrPlatformUnavailable (nil stays nil).
func Unavailable(err error) error {
	if err == nil || errors.Is(err, ErrPlatformUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrPlatformUnavailable, err)
}

// Injector is a fault plugin.
type Injector interface {
	Info() Info
	// ValidateParams checks the fault params before anything is touched.
	ValidateParams(params map[string]any) error
	// Resolve returns every candidate target, eligible or not (Ready/OptedIn/Reason
	// filled in). The runner applies the blast radius.
	Resolve(ctx context.Context, target experiment.Target, params map[string]any) ([]Target, error)
	// Inject applies the fault to one target and returns what is needed to undo it.
	Inject(ctx context.Context, runID string, t Target, params map[string]any) (Undo, error)
	// Rollback reverses one injection. Must be idempotent; undo may be nil.
	Rollback(ctx context.Context, runID string, t Target, undo Undo) error
	// Verify checks once whether the target is back to its original state.
	Verify(ctx context.Context, runID string, t Target, undo Undo) error
	// Sweep removes anything still tagged with runID and returns what it removed.
	Sweep(ctx context.Context, runID string) ([]string, error)
	// ManualSteps tells a human how to undo the fault by hand if rollback fails.
	ManualSteps(runID string, t Target, undo Undo) string
}

// Locator is optional: an injector that can only sweep where it knows the run
// worked. The executor calls Locate with the run's target before Sweep, since a
// run without items to roll back tells it nothing.
type Locator interface {
	Locate(target experiment.Target)
}

// Expirer is optional: an injector whose fault would stay if everything that
// knows about the run were gone. The fault carries its end time, so that the
// watchdog can remove it without a record (design §13).
type Expirer interface {
	// ExpireAt sets the end time of the injections that follow.
	ExpireAt(t time.Time)
	// SweepExpired removes the faults of all runs whose end time has passed, of
	// every kind on its platform: the watchdog asks only one plugin for each. A
	// fault that can't be removed doesn't keep the others: err joins the
	// failures. undated are faults without an end time; they are left alone.
	SweepExpired(ctx context.Context, now time.Time) (removed, undated []Leftover, err error)
}

// Leftover is a fault found on a target without asking for its run.
type Leftover struct {
	RunID string
	What  string    // for humans: "container inventory-1"
	Until time.Time // its end time; zero = it has none
}

// Metric source errors. The runner treats each one differently (design §9).
var (
	ErrMetricsUnavailable = errors.New("metrics backend unreachable")
	ErrNoData             = errors.New("query returned no data")
	ErrNotANumber         = errors.New("query returned NaN or Inf")
	ErrBadQuery           = errors.New("query rejected by metrics backend")
)

// MetricSource evaluates one steady-state query to a single number.
type MetricSource interface {
	Query(ctx context.Context, expr string) (float64, error)
}

// Registry finds injectors by fault type.
type Registry struct{ injectors map[string]Injector }

func NewRegistry(injectors ...Injector) *Registry {
	r := &Registry{injectors: map[string]Injector{}}
	for _, i := range injectors {
		r.injectors[i.Info().Name] = i
	}
	return r
}

func (r *Registry) Get(name string) (Injector, error) {
	i, ok := r.injectors[name]
	if !ok {
		return nil, fmt.Errorf("unknown fault type %q (available: %s)", name, strings.Join(r.Names(), ", "))
	}
	return i, nil
}

func (r *Registry) Names() []string {
	n := make([]string, 0, len(r.injectors))
	for k := range r.injectors {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

func (r *Registry) All() []Injector {
	out := make([]Injector, 0, len(r.injectors))
	for _, n := range r.Names() {
		out = append(out, r.injectors[n])
	}
	return out
}

// DecodeParams turns the free-form params map into a typed struct, rejecting
// unknown keys so typos fail loudly.
func DecodeParams(params map[string]any, out any) error {
	if params == nil {
		params = map[string]any{}
	}
	b, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("params: %w", err)
	}
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("params: %w", err)
	}
	return nil
}

// ---- traffic ----

// LoadStage moves the traffic evenly from the rate before it to Rate.
type LoadStage struct {
	Rate int // requests per second
	For  time.Duration
}

// LoadPlan is one stream of GET requests. The stages start at 0 requests per
// second, and when they are over the stream ends by itself, even if nobody is
// left to stop it.
type LoadPlan struct {
	URL    string
	Stages []LoadStage
	Paused bool // get ready, but send nothing before Resume
}

// Highest is the most requests per second the plan reaches.
func (p LoadPlan) Highest() (n int) {
	for _, s := range p.Stages {
		n = max(n, s.Rate)
	}
	return n
}

// LoadStats counts since the start of a stream.
type LoadStats struct {
	Sent    int64 // requests that were answered or failed
	Failed  int64
	Dropped int64   // requests that were due, but the generator had no capacity to send
	TotalMs float64 // response times of all requests, added up
}

// LoadGenerator sends traffic (design §15).
type LoadGenerator interface {
	// Start returns once the generator works.
	Start(ctx context.Context, p LoadPlan) (LoadStream, error)
}

// ErrLoadEnded from Stats means the generator is gone although nobody stopped it.
var ErrLoadEnded = errors.New("the traffic generator stopped by itself")

type LoadStream interface {
	Resume(ctx context.Context) error
	Stats(ctx context.Context) (LoadStats, error)
	// Stop sends no new request from now on. Requests that wait for an answer may
	// still get it: cutting them off would look like errors of the service. The
	// channel is closed when the generator is gone. Safe to call twice and from
	// any goroutine.
	Stop() <-chan struct{}
}
