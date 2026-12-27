// Package safety holds the local configuration (environments + guardrails,
// design §22) and the admission checks a run must pass before anything is
// touched (design §7). Phase 1 runs them in the CLI; Phase 2 moves them behind
// the API with the same rules.
package safety

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"gopkg.in/yaml.v3"
)

// Config is the content of chaosctl.yaml.
type Config struct {
	Environments map[string]Environment `yaml:"environments"`
	Guardrails   Guardrails             `yaml:"guardrails"`
	// Storage selects where run records, reports and locks live (default: files
	// in --state-dir). See internal/storage.
	Storage storage.Config `yaml:"storage"`
	// Notify says where messages to people go. Left out: nowhere.
	Notify NotifyConfig `yaml:"notify,omitempty"`
}

// NotifyConfig lists the ways to reach people (design §21.1).
type NotifyConfig struct {
	MSTeams *MSTeamsConfig `yaml:"msteams,omitempty"`
}

// MSTeamsConfig names the environment variables that hold the addresses of
// Microsoft Teams channels. The addresses are secrets.
type MSTeamsConfig struct {
	WebhookEnv string `yaml:"webhookEnv"` // the common channel
	// Teams with a channel of their own: name of the team in the app → variable.
	Teams map[string]string `yaml:"teams,omitempty"`
}

var envVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (m MSTeamsConfig) validate() (p []string) {
	// Never repeat the value: someone may have put the address itself here.
	const rule = "must be the name of an environment variable, not the address itself"
	if !envVarName.MatchString(m.WebhookEnv) {
		p = append(p, "notify.msteams.webhookEnv "+rule)
	}
	for team, name := range m.Teams {
		if !envVarName.MatchString(name) {
			p = append(p, fmt.Sprintf("notify.msteams.teams.%s %s", team, rule))
		}
	}
	return p
}

// Environment is where experiments run and which backends they use.
type Environment struct {
	Prometheus PrometheusConfig `yaml:"prometheus"`
	Toxiproxy  ToxiproxyConfig  `yaml:"toxiproxy"`
	Kubernetes KubernetesConfig `yaml:"kubernetes"`
	Docker     DockerConfig     `yaml:"docker"`
	// AllowedFaults narrows guardrails.allowedFaults for this environment
	// (left out: all of them; []: none). It can't add a fault.
	AllowedFaults []string `yaml:"allowedFaults,omitempty"`
	// Load allows extra traffic here. Left out: none.
	Load *TrafficConfig `yaml:"load,omitempty"`
	// Windows says when experiments may run here. Left out: at any hour.
	Windows *WindowsConfig `yaml:"windows,omitempty"`

	// The rest is only used by the chaos server (`chaosctl serve`).

	// AgentTokenEnv names the environment variable holding the token of this
	// environment's agents. Without it no agent can connect.
	AgentTokenEnv string `yaml:"agentTokenEnv,omitempty"`
	// MaxConcurrentRuns is how many experiments may run at once (default 1).
	// Runs that share metrics spoil each other's verdict.
	MaxConcurrentRuns int    `yaml:"maxConcurrentRuns,omitempty"`
	Checks            Checks `yaml:"checks,omitempty"`
}

// TrafficConfig says where extra traffic may go, and how much (design §15.6).
type TrafficConfig struct {
	// StartLimit is the most requests per second an experiment may ask for
	// until an administrator sets another limit in the app.
	StartLimit int `yaml:"startLimit"`
	// HardLimit is the most the app accepts as a limit. The agent checks it in
	// its own file, so not even the server can go past it.
	HardLimit int          `yaml:"hardLimit"`
	Targets   []LoadTarget `yaml:"targets"`
}

// LoadTarget is an address testers know by name only.
type LoadTarget struct {
	Name string `yaml:"name"`
	URL  string `yaml:"url"`
}

// Limit is the limit in force, given what an administrator set (nil = nothing).
func (l TrafficConfig) Limit(set *int) int {
	if set == nil {
		return l.StartLimit
	}
	return min(*set, l.HardLimit) // the hard limit may have been lowered since
}

// URL returns the address of a target.
func (l TrafficConfig) URL(name string) (string, bool) {
	i := slices.IndexFunc(l.Targets, func(t LoadTarget) bool { return t.Name == name })
	if i < 0 {
		return "", false
	}
	return l.Targets[i].URL, true
}

// Names lists the targets.
func (l TrafficConfig) Names() []string {
	out := make([]string, len(l.Targets))
	for i, t := range l.Targets {
		out[i] = t.Name
	}
	return out
}

func (l TrafficConfig) validate(add func(string, ...any)) {
	if l.HardLimit < 1 {
		add("load.hardLimit must be >= 1")
	}
	if l.StartLimit < 0 || l.StartLimit > l.HardLimit {
		add("load.startLimit must be 0..hardLimit")
	}
	if len(l.Targets) == 0 {
		add("load.targets must list at least one address (leave load out for no extra traffic)")
	}
	for i, t := range l.Targets {
		if !serviceName.MatchString(t.Name) || slices.ContainsFunc(l.Targets[:i], func(o LoadTarget) bool { return o.Name == t.Name }) {
			add("load.targets[%d] needs a unique name of letters, digits, _, . and -", i)
		}
		if u, err := url.Parse(t.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil {
			add("load.targets[%d].url must be http(s)://host[:port]/path, without a user name", i)
		}
	}
}

// ConcurrentRuns is MaxConcurrentRuns with its default applied.
func (e Environment) ConcurrentRuns() int { return max(e.MaxConcurrentRuns, 1) }

// Checks are ready-made health checks, so a tester picks one from a list
// instead of writing a query.
type Checks struct {
	Services  []string        `yaml:"services"`
	Templates []CheckTemplate `yaml:"templates"`
}

// ServicePlaceholder is replaced by the chosen service in a template's query.
const ServicePlaceholder = "$service"

type CheckTemplate struct {
	ID          string              `yaml:"id" json:"id"`
	Name        string              `yaml:"name" json:"name"`
	Description string              `yaml:"description" json:"description"`
	Unit        string              `yaml:"unit" json:"unit"` // ratio | seconds | perSecond
	Query       string              `yaml:"query" json:"query"`
	Min         *float64            `yaml:"min,omitempty" json:"min,omitempty"`
	Max         *float64            `yaml:"max,omitempty" json:"max,omitempty"`
	For         experiment.Duration `yaml:"for,omitempty" json:"for,omitempty"`
}

// QueryFor fills in the service.
func (t CheckTemplate) QueryFor(service string) string {
	return strings.ReplaceAll(t.Query, ServicePlaceholder, service)
}

// clusterID is what Kubernetes gives a namespace. Checked, because a mistake here
// would keep every agent out.
var clusterID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// serviceName keeps a service name from changing the meaning of a query.
var serviceName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (e Environment) validate(name string) (p []string) {
	add := func(f string, a ...any) { p = append(p, "environments."+name+"."+fmt.Sprintf(f, a...)) }
	if e.Prometheus.URL == "" {
		add("prometheus.url is required")
	}
	if e.MaxConcurrentRuns < 0 {
		add("maxConcurrentRuns must be >= 1")
	}
	if e.Load != nil {
		e.Load.validate(add)
	}
	if e.Windows != nil {
		e.Windows.validate(add)
	}
	if id := e.Kubernetes.ClusterID; id != "" && !clusterID.MatchString(id) {
		add("kubernetes.clusterId %q is not the ID of a namespace: kubectl get namespace kube-system -o jsonpath={.metadata.uid}", id)
	}
	for i, s := range e.Kubernetes.Services {
		if !serviceName.MatchString(s.Name) || s.Namespace == "" || len(s.Selector) == 0 {
			add("kubernetes.services[%d] needs a name, a namespace and a selector", i)
		}
		if slices.ContainsFunc(e.Kubernetes.Services[:i], func(o KubernetesService) bool { return o.Name == s.Name }) {
			add("kubernetes.services: %q is listed twice", s.Name)
		}
	}
	for _, s := range e.Checks.Services {
		if !serviceName.MatchString(s) {
			add("checks.services: %q may only contain letters, digits, _, . and -", s)
		}
	}
	seen := map[string]bool{}
	for i, t := range e.Checks.Templates {
		if t.ID == "" || t.Name == "" || seen[t.ID] {
			add("checks.templates[%d] needs a unique id and a name", i)
		}
		seen[t.ID] = true
		if !strings.Contains(t.Query, ServicePlaceholder) {
			add("checks.templates[%d].query must contain %s", i, ServicePlaceholder)
		}
		if t.Min == nil && t.Max == nil {
			add("checks.templates[%d] needs min or max", i)
		}
	}
	return p
}

type PrometheusConfig struct {
	URL string `yaml:"url"`
}

type ToxiproxyConfig struct {
	URL string `yaml:"url"`
	// Proxies that owners opted in. A proxy not listed here is never touched.
	Proxies []string `yaml:"proxies"`
}

type KubernetesConfig struct {
	Kubeconfig string `yaml:"kubeconfig,omitempty"`
	// Contexts chaosctl may use. Anything else (e.g. prod) is refused.
	Contexts []string `yaml:"contexts"`
	// ClusterID is the one cluster this environment belongs to: the ID of its
	// namespace kube-system. Names can't tell clusters apart: inside a pod every
	// one is called the same (design §23).
	ClusterID string `yaml:"clusterId,omitempty"`
	// Services testers pick from a list. Being listed is no permission: the
	// namespace label chaos.company/enabled still decides.
	Services []KubernetesService `yaml:"services,omitempty"`
}

// KubernetesService is a name for a set of pods.
type KubernetesService struct {
	Name      string            `yaml:"name" json:"name"` // also its DNS name
	Namespace string            `yaml:"namespace" json:"namespace"`
	Selector  map[string]string `yaml:"selector" json:"selector"`
}

type DockerConfig struct {
	// Host overrides DOCKER_HOST, e.g. unix:///var/run/docker.sock.
	Host string `yaml:"host,omitempty"`
}

// Guardrails are global limits (admin layer). Experiments may only be stricter.
type Guardrails struct {
	MaxDuration           experiment.Duration `yaml:"maxDuration"`
	MaxBlastRadiusPercent int                 `yaml:"maxBlastRadiusPercent"`
	MaxTargets            int                 `yaml:"maxTargets"`
	AllowedFaults         []string            `yaml:"allowedFaults"`
}

// LoadConfig reads chaosctl.yaml strictly.
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w (create one from examples/mesh/chaosctl.yaml)", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) validate() error {
	var p []string
	if len(c.Environments) == 0 {
		p = append(p, "at least one environment is required")
	}
	for name, e := range c.Environments {
		p = append(p, e.validate(name)...)
	}
	if c.Notify.MSTeams != nil {
		p = append(p, c.Notify.MSTeams.validate()...)
	}
	g := c.Guardrails
	if g.MaxDuration <= 0 {
		p = append(p, "guardrails.maxDuration is required")
	}
	if g.MaxBlastRadiusPercent < 1 || g.MaxBlastRadiusPercent > 100 {
		p = append(p, "guardrails.maxBlastRadiusPercent must be 1..100")
	}
	if g.MaxTargets < 1 {
		p = append(p, "guardrails.maxTargets must be >= 1")
	}
	for name, e := range c.Environments {
		for _, f := range e.AllowedFaults {
			if !slices.Contains(g.AllowedFaults, f) {
				p = append(p, fmt.Sprintf("environments.%s.allowedFaults: %q is not in guardrails.allowedFaults", name, f))
			}
		}
	}
	if len(g.AllowedFaults) == 0 {
		p = append(p, "guardrails.allowedFaults must list at least one fault")
	}
	if len(p) > 0 {
		return fmt.Errorf("%s", strings.Join(p, "; "))
	}
	return nil
}

// FaultsIn lists the faults allowed in an environment.
func (c *Config) FaultsIn(e Environment) []string {
	if e.AllowedFaults == nil {
		return c.Guardrails.AllowedFaults
	}
	var out []string
	for _, f := range c.Guardrails.AllowedFaults {
		if slices.Contains(e.AllowedFaults, f) {
			out = append(out, f)
		}
	}
	return out
}

// Env returns the named environment.
func (c *Config) Env(name string) (Environment, bool) {
	e, ok := c.Environments[name]
	return e, ok
}

// EnvNames lists the configured environments, sorted.
func (c *Config) EnvNames() []string { return envNames(c) }
