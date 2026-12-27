package safety

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"gopkg.in/yaml.v3"
)

// Rules is what an administrator made stricter in the app for one environment
// (design §7.3). A field left out means: as in the config file.
type Rules struct {
	MaxDuration           experiment.Duration `yaml:"maxDuration" json:"maxDuration,omitempty"`
	MaxBlastRadiusPercent int                 `yaml:"maxBlastRadiusPercent" json:"maxBlastRadiusPercent,omitempty"`
	MaxTargets            int                 `yaml:"maxTargets" json:"maxTargets,omitempty"`
	// BlockedFaults are faults the file allows and the administrator switched off.
	BlockedFaults []string `yaml:"blockedFaults" json:"blockedFaults,omitempty"`
	// Windows only counts while the file sets none.
	Windows *WindowsConfig `yaml:"windows" json:"windows,omitempty"`
}

// StoredRules are the rules of an environment, and who set them. Version 0 means
// nobody did.
type StoredRules struct {
	Rules     Rules     `json:"rules"`
	Version   int       `json:"version"`
	UpdatedBy string    `json:"updatedBy"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ParseRules reads rules as JSON. A field it doesn't know is an error: ignoring
// it could mean ignoring a limit. So is a limit of 0, which would count as left
// out although whoever wrote it probably meant "none".
func ParseRules(b []byte) (r Rules, err error) {
	dec := yaml.NewDecoder(bytes.NewReader(b)) // JSON is YAML, and Duration reads only that
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return r, err
	}
	var written map[string]any
	if err := yaml.Unmarshal(b, &written); err != nil {
		return r, err
	}
	for name, zero := range map[string]bool{"maxDuration": r.MaxDuration == 0, "maxBlastRadiusPercent": r.MaxBlastRadiusPercent == 0, "maxTargets": r.MaxTargets == 0} {
		if _, ok := written[name]; ok && zero {
			return r, fmt.Errorf("%s can't be 0: leave it out for the limit of the settings file", name)
		}
	}
	return r, nil
}

// CheckRules refuses rules that are looser than the config file, and puts the
// rest in order.
func (c *Config) CheckRules(environment string, r Rules) (Rules, error) {
	env, _ := c.Env(environment)
	g := c.Guardrails
	var p []string
	add := func(f string, a ...any) { p = append(p, fmt.Sprintf(f, a...)) }
	if r.MaxDuration < 0 || r.MaxDuration > g.MaxDuration {
		add("the longest run can be at most %s", g.MaxDuration)
	}
	if r.MaxBlastRadiusPercent < 0 || r.MaxBlastRadiusPercent > g.MaxBlastRadiusPercent {
		add("the largest share of a service can be at most %d%%", g.MaxBlastRadiusPercent)
	}
	if r.MaxTargets < 0 || r.MaxTargets > g.MaxTargets {
		add("the most targets at once can be at most %d", g.MaxTargets)
	}
	r.BlockedFaults = slices.Compact(slices.Sorted(slices.Values(r.BlockedFaults)))
	for _, f := range r.BlockedFaults {
		if !slices.Contains(c.FaultsIn(env), f) {
			add("the settings file doesn't allow the fault %q here, so it can't be switched off", f)
		}
	}
	if r.Windows != nil {
		if env.Windows != nil {
			add("the settings file sets the opening hours, so they can't be changed here")
		} else {
			r.Windows.validate(add)
		}
	}
	if len(p) > 0 {
		return r, reject(CodeInvalidParams, "%s", strings.Join(p, "; "))
	}
	return r, nil
}

// With returns the config for runs in one environment: of every limit the
// stricter one, the file's or that of r. The file may have changed since r was
// set.
func (c *Config) With(environment string, r Rules) *Config {
	env, ok := c.Env(environment)
	if !ok {
		return c
	}
	out := *c
	g := &out.Guardrails
	if r.MaxDuration > 0 {
		g.MaxDuration = min(g.MaxDuration, r.MaxDuration)
	}
	if r.MaxBlastRadiusPercent > 0 {
		g.MaxBlastRadiusPercent = min(g.MaxBlastRadiusPercent, r.MaxBlastRadiusPercent)
	}
	if r.MaxTargets > 0 {
		g.MaxTargets = min(g.MaxTargets, r.MaxTargets)
	}
	faults := []string{} // never nil, which would mean all
	for _, f := range c.FaultsIn(env) {
		if !slices.Contains(r.BlockedFaults, f) {
			faults = append(faults, f)
		}
	}
	env.AllowedFaults = faults
	if env.Windows == nil {
		env.Windows = r.Windows
	}
	out.Environments = maps.Clone(c.Environments)
	out.Environments[environment] = env
	return &out
}

// LoadRules returns the rules set in the app, by environment. A store without a
// control half has none.
func LoadRules(ctx context.Context, st storage.Store) (map[string]StoredRules, error) {
	out := map[string]StoredRules{}
	cs, ok := storage.Control(st)
	if !ok {
		return out, nil
	}
	all, err := cs.Rules(ctx)
	if err != nil {
		return nil, fmt.Errorf("safety rules: %w", err)
	}
	for _, s := range all {
		r, err := ParseRules(s.Rules)
		if err != nil {
			return nil, fmt.Errorf("safety rules of %s: %w", s.Environment, err)
		}
		out[s.Environment] = StoredRules{Rules: r, Version: s.Version, UpdatedBy: s.UpdatedBy, UpdatedAt: s.UpdatedAt}
	}
	return out, nil
}

// InForce returns the config for runs in one environment, with the rules that
// are set in the app right now.
func InForce(ctx context.Context, st storage.Store, cfg *Config, environment string) (*Config, error) {
	all, err := LoadRules(ctx, st)
	if err != nil {
		return nil, err
	}
	return cfg.With(environment, all[environment].Rules), nil
}

// Changes says for the audit log what is different from before.
func (r Rules) Changes(before Rules) string {
	const file = "settings file"
	var out []string
	add := func(what, old, now string) {
		if old != now {
			out = append(out, what+": "+old+" -> "+now)
		}
	}
	number := func(n int, unit string) string {
		if n == 0 {
			return file
		}
		return fmt.Sprintf("%d%s", n, unit)
	}
	length := func(d experiment.Duration) string {
		if d == 0 {
			return file
		}
		return d.String()
	}
	list := func(xs []string) string {
		if len(xs) == 0 {
			return "none"
		}
		return strings.Join(xs, ", ")
	}
	add("longest run", length(before.MaxDuration), length(r.MaxDuration))
	add("largest share of a service", number(before.MaxBlastRadiusPercent, "%"), number(r.MaxBlastRadiusPercent, "%"))
	add("most targets", number(before.MaxTargets, ""), number(r.MaxTargets, ""))
	add("faults switched off", list(before.BlockedFaults), list(r.BlockedFaults))
	add("opening hours", before.Windows.String(), r.Windows.String())
	return strings.Join(out, "; ")
}

// String is short and exact, for a log.
func (w *WindowsConfig) String() string {
	if w == nil {
		return "settings file"
	}
	out := make([]string, len(w.Open))
	for i, o := range w.Open {
		out[i] = strings.Join(o.Days, ",") + " " + o.From + "-" + o.To
	}
	return strings.Join(out, " and ") + " (" + w.Timezone + ")"
}

// JSON is r as the store keeps it.
func (r Rules) JSON() json.RawMessage {
	b, _ := json.Marshal(r) // numbers, strings and lists only
	return b
}
