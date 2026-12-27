package safety

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

func ownedEnv() (Environment, []storage.Owner) {
	env := Environment{
		Toxiproxy: ToxiproxyConfig{Proxies: []string{"orders", "payments", "users"}},
		Checks:    Checks{Services: []string{"gateway", "orders"}},
		Load:      &TrafficConfig{Targets: []LoadTarget{{Name: "gateway"}}},
		Kubernetes: KubernetesConfig{Services: []KubernetesService{
			{Name: "orders", Namespace: "shop", Selector: map[string]string{"app": "orders"}},
			{Name: "users", Namespace: "shop", Selector: map[string]string{"app": "users"}}}},
	}
	return env, []storage.Owner{
		{Environment: "mesh", Service: "orders", Team: "Shop"}, {Environment: "mesh", Service: "payments", Team: "Money"},
		{Environment: "mesh", Service: "gateway", Team: "Platform"}, {Environment: "mesh", Service: "retired", Team: "Shop"},
		{Environment: "other", Service: "users", Team: "Money"},
	}
}

func TestServiceNamesAreListedOnce(t *testing.T) {
	env, _ := ownedEnv()
	if got := env.ServiceNames(); !slices.Equal(got, []string{"gateway", "orders", "payments", "users"}) {
		t.Fatal(got)
	}
}

// Whoever writes the selector by hand must reach the same owner as someone who
// picks the service from the list.
func TestApproversAreTheOwnersOfEverythingTheRunTouches(t *testing.T) {
	const svc = "com.docker.compose.service"
	kube := func(ns string, sel map[string]string, params map[string]any) experiment.Spec {
		return experiment.Spec{Target: experiment.Target{Kind: "kubernetes", Namespace: ns, Selector: sel}, Fault: &experiment.Fault{Params: params}}
	}
	docker := func(sel map[string]string) experiment.Spec {
		return experiment.Spec{Target: experiment.Target{Kind: "docker", Selector: sel}, Fault: &experiment.Fault{}}
	}
	proxy := func(name string) experiment.Spec {
		return experiment.Spec{Target: experiment.Target{Kind: "toxiproxy"}, Fault: &experiment.Fault{Params: map[string]any{"proxy": name}}}
	}
	traffic := func(s experiment.Spec) experiment.Spec {
		s.Load = &experiment.Load{Params: experiment.LoadParams{Target: "gateway"}}
		return s
	}
	for _, tc := range []struct {
		name  string
		spec  experiment.Spec
		team  string
		admin bool
		want  []string
	}{
		{"another team's proxy", proxy("orders"), "Money", false, []string{"Shop"}},
		{"no team at all", proxy("orders"), "", false, []string{"Shop"}},
		{"an administrator asks the owner too", proxy("orders"), "", true, []string{"Shop"}},
		{"the own service", proxy("orders"), "shop", false, nil},
		{"a service without owner", proxy("users"), "", false, nil},
		{"a proxy nobody knows", proxy("db"), "Shop", false, []string{""}},
		{"a proxy nobody knows, by an administrator", proxy("db"), "", true, nil},
		{"left the settings, still owned", proxy("retired"), "", false, []string{"Shop"}},
		{"container by service", docker(map[string]string{svc: "payments", "x": "y"}), "Shop", false, []string{"Money"}},
		{"container by another label", docker(map[string]string{"com.docker.compose.project": "mesh"}), "Shop", false, []string{""}},
		{"pods of a service", kube("shop", map[string]string{"app": "orders"}, nil), "", false, []string{"Shop"}},
		{"some pods of a service", kube("shop", map[string]string{"app": "orders", "version": "2"}, nil), "", false, []string{"Shop"}},
		{"pods of several services", kube("shop", map[string]string{"part-of": "shop"}, nil), "", false, []string{""}},
		{"same label, other namespace", kube("dev", map[string]string{"app": "orders"}, nil), "", false, []string{""}},
		{"both ends of a broken connection", kube("shop", map[string]string{"app": "users"}, map[string]any{"otherService": "orders"}), "", false, []string{"Shop"}},
		{"where the traffic goes", traffic(proxy("orders")), "", false, []string{"Platform", "Shop"}},
		{"only traffic", traffic(experiment.Spec{}), "", false, []string{"Platform"}},
		{"one team asked once", traffic(proxy("orders")), "Platform", false, []string{"Shop"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, owners := ownedEnv()
			tc.spec.Environment = "mesh"
			exp := &experiment.Experiment{Spec: tc.spec}
			if got := Approvers(env, exp, owners, tc.team, tc.admin); !slices.Equal(got, tc.want) {
				t.Fatalf("%q, want %q", got, tc.want)
			}
			tc.spec.Environment = "free" // nobody owns anything there: nobody is asked
			if got := Approvers(env, &experiment.Experiment{Spec: tc.spec}, owners, tc.team, tc.admin); len(got) != 0 {
				t.Fatalf("%q in an environment without owners", got)
			}
		})
	}
}

// The names in the example settings must be the ones that the example
// experiments reach, or an owner set in the app would protect nothing.
func TestTheExamplesReachServicesThatCanHaveAnOwner(t *testing.T) {
	files, err := filepath.Glob("../../examples/experiments/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, settings := range []string{"../../examples/server/chaosctl.yaml", "../../examples/server/chaosctl.cluster.yaml"} {
		cfg, err := LoadConfig(settings)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			exp, err := experiment.LoadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			env, ok := cfg.Env(exp.Spec.Environment)
			if !ok {
				continue
			}
			seen++
			for _, svc := range servicesOf(env, exp) {
				if !slices.Contains(env.ServiceNames(), svc) {
					t.Errorf("%s in %s reaches %q, which can't have an owner", filepath.Base(f), settings, svc)
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("no example was checked")
	}
}
