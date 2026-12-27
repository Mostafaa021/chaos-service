package wiring_test

import (
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

// The web app builds its form from the documented options and limits. A value it
// offers but the fault refuses would be a form nobody can submit.
func TestDocumentedParamsAreAccepted(t *testing.T) {
	required := map[string]any{"proxy": "payments", "latencyMs": 60000, "lossPercent": 10, "sizeMB": 10, "rateKBps": 100, "pieceBytes": 65536, "otherService": "payments"}
	env := safety.Environment{Kubernetes: safety.KubernetesConfig{Services: []safety.KubernetesService{{Name: "payments", Namespace: "p", Selector: map[string]string{"app": "p"}}}}}
	for _, inj := range wiring.Registry(env, "", 0).All() {
		info := inj.Info()
		base := map[string]any{}
		for _, p := range info.Params {
			if p.Required {
				base[p.Name] = required[p.Name]
			}
		}
		check := func(name string, v any, want bool) {
			t.Helper()
			params := map[string]any{}
			for k, b := range base {
				params[k] = b
			}
			params[name] = v
			if err := inj.ValidateParams(params); (err == nil) != want {
				t.Errorf("%s %s=%v accepted = %v, want %v (%v)", info.Name, name, v, err == nil, want, err)
			}
		}
		for _, p := range info.Params {
			for _, o := range p.Options {
				check(p.Name, o, true)
			}
			if len(p.Options) > 0 {
				check(p.Name, "something else", false)
				if p.Default != "" && !slices.Contains(p.Options, p.Default) {
					t.Errorf("%s %s: default %q is not an option", info.Name, p.Name, p.Default)
				}
			}
			number := func(v float64) any {
				if p.Type == "int" {
					return int(v)
				}
				return v
			}
			if p.Min != nil {
				// toxicity 0 affects nobody and is refused: its lower limit is open.
				check(p.Name, number(*p.Min), p.Name != "toxicity")
				check(p.Name, number(*p.Min-1), false)
			}
			if p.Max != nil {
				check(p.Name, number(*p.Max), true)
				check(p.Name, number(*p.Max+1), false)
			}
			if p.Default != "" && p.Type != "string" {
				d, err := strconv.ParseFloat(p.Default, 64)
				if err != nil {
					t.Errorf("%s %s: default %q is not a number", info.Name, p.Name, p.Default)
					continue
				}
				check(p.Name, number(d), true)
			}
		}
	}
}

// The two example stacks must not drift apart, and must only allow faults that exist.
func TestExampleConfigs(t *testing.T) {
	load := func(file string) *safety.Config {
		c, err := safety.LoadConfig("../../examples/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range c.EnvNames() {
			env, _ := c.Env(name)
			for _, f := range c.FaultsIn(env) {
				if _, err := wiring.Registry(env, "", 0).Get(f); err != nil {
					t.Errorf("%s: %s: %v", file, name, err)
				}
			}
		}
		return c
	}
	plain, both := load("server/chaosctl.yaml"), load("server/chaosctl.cluster.yaml")
	if !reflect.DeepEqual(plain.Environments["mesh"], both.Environments["mesh"]) {
		t.Error("the mesh environment differs between chaosctl.yaml and chaosctl.cluster.yaml")
	}
	cli := load("kubernetes/chaosctl.yaml").Environments["cluster"]
	if !reflect.DeepEqual(cli.Kubernetes.Services, both.Environments["cluster"].Kubernetes.Services) {
		t.Error("the services of the cluster differ between the command line's config and the server's")
	}
}

// Without a name the app shows the technical one: "toxiproxy.reset-peer".
func TestEveryFaultHasANameInTheApp(t *testing.T) {
	words, err := os.ReadFile("../../web/src/app/core/words.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, inj := range wiring.Registry(safety.Environment{}, "", 0).All() {
		if name := inj.Info().Name; !strings.Contains(string(words), "  '"+name+"': '") {
			t.Errorf("%s has no name in web/src/app/core/words.ts", name)
		}
	}
}

// Nobody notices a missing end time until the only agent is gone. So every new
// fault either has one, or somebody writes here why it doesn't need it.
func TestEveryFaultEndsWithoutItsAgent(t *testing.T) {
	endsByItself := func(fault string) bool {
		return fault == "kubernetes.pod-kill" || // the pod is replaced
			strings.HasPrefix(fault, "chaosmesh.") // its object has a duration
	}
	for _, inj := range wiring.Registry(safety.Environment{}, "", 0).All() {
		name := inj.Info().Name
		if _, ok := inj.(plugins.Expirer); ok == endsByItself(name) {
			t.Errorf("%s: has an end time = %v, ends by itself = %v", name, ok, endsByItself(name))
		}
	}
}

// The watchdog asks one fault per platform. A new fault with code of its own
// would never be cleaned up, and nobody would notice.
func TestOneFaultCleansUpForItsPlatform(t *testing.T) {
	byPlatform := map[string]plugins.Injector{}
	for _, inj := range wiring.Registry(safety.Environment{}, "", 0).All() {
		if _, ok := inj.(plugins.Expirer); !ok {
			continue
		}
		kind := inj.Info().TargetKind
		if other := byPlatform[kind]; other != nil && reflect.TypeOf(other) != reflect.TypeOf(inj) {
			t.Errorf("%s and %s are both on %s, but only one of them is asked: does its SweepExpired find the faults of both?", other.Info().Name, inj.Info().Name, kind)
		}
		byPlatform[kind] = inj
	}
	if len(byPlatform) != 2 {
		t.Errorf("platforms with an end time: %v", byPlatform)
	}
}

// A fault on pods that doesn't look would blame the service for a deploy.
func TestEveryFaultOnPodsNoticesADeploy(t *testing.T) {
	for _, inj := range wiring.Registry(safety.Environment{}, "", 0).All() {
		if _, ok := inj.(plugins.ChangeWatcher); inj.Info().TargetKind == "kubernetes" && !ok {
			t.Errorf("%s has no WatchChanges", inj.Info().Name)
		}
	}
}
