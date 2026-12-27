package safety

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/docker"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/toxiproxy"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/file"
)

func cfg() *Config {
	return &Config{
		Environments: map[string]Environment{"local": {Prometheus: PrometheusConfig{URL: "http://p"}}},
		Guardrails: Guardrails{
			MaxDuration: experiment.Duration(10 * time.Minute), MaxBlastRadiusPercent: 50, MaxTargets: 3,
			AllowedFaults: []string{toxiproxy.FaultLatency, docker.FaultContainerStop},
		},
	}
}

func reg() *plugins.Registry {
	return plugins.NewRegistry(
		toxiproxy.New("http://t", nil)[0],
		docker.New(func() (docker.API, error) { return nil, context.Canceled }),
	)
}

func exp(mut func(*experiment.Spec)) *experiment.Experiment {
	e := &experiment.Experiment{Spec: experiment.Spec{
		Environment: "local",
		Target:      experiment.Target{Kind: "toxiproxy"},
		Fault:       &experiment.Fault{Type: toxiproxy.FaultLatency, Params: map[string]any{"proxy": "p", "latencyMs": 100}},
		Duration:    experiment.Duration(time.Minute),
	}}
	if mut != nil {
		mut(&e.Spec)
	}
	return e
}

func TestAdmit(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*experiment.Spec)
		code string
	}{
		{"ok", nil, ""},
		{"unknown env", func(s *experiment.Spec) { s.Environment = "prod" }, CodeEnvNotAllowed},
		{"fault not allowed", func(s *experiment.Spec) { s.Fault.Type = "kubernetes.pod-kill" }, CodeFaultNotAllowed},
		{"bad params", func(s *experiment.Spec) { s.Fault.Params = map[string]any{"proxy": "p"} }, CodeInvalidParams},
		{"wrong target kind", func(s *experiment.Spec) { s.Target.Kind = "docker" }, CodeInvalidParams},
		{"too long", func(s *experiment.Spec) { s.Duration = experiment.Duration(time.Hour) }, CodeGuardrailExceeded},
		{"blast radius on single-target fault", func(s *experiment.Spec) {
			s.BlastRadius = &experiment.BlastRadius{Mode: "percent", Value: 10}
		}, CodeInvalidParams},
		{"blast radius too big", func(s *experiment.Spec) {
			s.Target.Kind, s.Fault = "docker", &experiment.Fault{Type: docker.FaultContainerStop}
			s.BlastRadius = &experiment.BlastRadius{Mode: "percent", Value: 80}
		}, CodeGuardrailExceeded},
		{"too many targets", func(s *experiment.Spec) {
			s.Target.Kind, s.Fault = "docker", &experiment.Fault{Type: docker.FaultContainerStop}
			s.BlastRadius = &experiment.BlastRadius{Mode: "count", Value: 5}
		}, CodeGuardrailExceeded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Admit(cfg(), exp(c.mut), reg())
			if c.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			rej, ok := AsRejection(err)
			if !ok || rej.Code != c.code {
				t.Fatalf("got %v, want %s", err, c.code)
			}
		})
	}
}

func newStore(t *testing.T) storage.Store {
	st, err := file.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestLock(t *testing.T) {
	ctx, st := context.Background(), newStore(t)
	l1, err := AcquireLock(ctx, st, "local/toxiproxy//p", "r1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireLock(ctx, st, "local/toxiproxy//p", "r2", time.Hour); err == nil {
		t.Fatal("second lock on the same target must fail")
	} else if rej, ok := AsRejection(err); !ok || rej.Code != CodeTargetBusy {
		t.Fatalf("want TARGET_BUSY, got %v", err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatal(err)
	}
	l2, err := AcquireLock(ctx, st, "local/toxiproxy//p", "r3", time.Hour)
	if err != nil {
		t.Fatal("lock should be free after release")
	}
	_ = l2.Release(ctx)
	var none *Lock
	if err := none.Release(ctx); err != nil {
		t.Fatal("releasing a nil lock (dry run) must be a no-op")
	}
}

// Open point 2: an expired lock is taken over only when its run is gone or
// provably clean. A run that may have left a fault keeps the target locked.
func TestExpiredLockTakeoverRespectsHolderState(t *testing.T) {
	applied := []rollback.Item{{Seq: 0, Plugin: "p", Target: plugins.Target{ID: "x"}, State: rollback.ItemApplied}}
	rolledBack := []rollback.Item{{Seq: 0, Plugin: "p", Target: plugins.Target{ID: "x"}, State: rollback.ItemRolledBack}}
	cases := []struct {
		name     string
		holder   *rollback.Record // nil = no record at all
		takeOver bool
	}{
		{"no record (crashed before the first save)", nil, true},
		{"finished and passed", &rollback.Record{Final: true, ExitCode: 0, Items: rolledBack}, true},
		{"ended NeedsManualIntervention", &rollback.Record{Final: true, ExitCode: 4, Items: rolledBack}, false},
		{"items not rolled back", &rollback.Record{Final: true, ExitCode: 2, Items: applied}, false},
		{"still running (fresh heartbeat)", &rollback.Record{Final: false}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, st := context.Background(), newStore(t)
			if _, err := AcquireLock(ctx, st, "k", "holder", time.Nanosecond); err != nil {
				t.Fatal(err)
			}
			if c.holder != nil {
				c.holder.RunID, c.holder.CreatedAt = "holder", time.Now()
				if err := st.SaveRun(ctx, c.holder); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(5 * time.Millisecond)
			_, err := AcquireLock(ctx, st, "k", "next", time.Hour)
			if c.takeOver && err != nil {
				t.Fatalf("expired lock of a clean run not taken over: %v", err)
			}
			if !c.takeOver {
				if rej, ok := AsRejection(err); !ok || rej.Code != CodeTargetBusy {
					t.Fatalf("want TARGET_BUSY, got %v", err)
				}
			}
		})
	}
}

func TestTrafficNeedsAnAllowedTargetAndRate(t *testing.T) {
	load := func(target string, rate, peak int) func(*experiment.Spec) {
		return func(s *experiment.Spec) {
			s.Load = &experiment.Load{Type: "k6", Params: experiment.LoadParams{Target: target, Rate: rate, Peak: peak}}
		}
	}
	c := cfg()
	if _, err := Admit(c, exp(load("gateway", 1, 0)), reg()); err == nil || !strings.Contains(err.Error(), "not allowed in environment") {
		t.Fatalf("no load section means no traffic: %v", err)
	}
	c.Environments["local"] = Environment{Load: &TrafficConfig{StartLimit: 100, HardLimit: 500, Targets: []LoadTarget{{Name: "gateway", URL: "http://g/work"}}}}
	for _, tc := range []struct {
		target     string
		rate, peak int
		code       string
	}{{"gateway", 500, 0, ""}, {"gateway", 501, 0, CodeGuardrailExceeded}, {"gateway", 10, 501, CodeGuardrailExceeded}, {"http://prod/", 1, 0, CodeInvalidParams}} {
		_, err := Admit(c, exp(load(tc.target, tc.rate, tc.peak)), reg())
		rej, _ := AsRejection(err)
		if tc.code == "" && err != nil || tc.code != "" && (rej == nil || rej.Code != tc.code) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	set := 800
	if l := *c.Environments["local"].Load; l.Limit(nil) != 100 || l.Limit(&set) != 500 {
		t.Fatal("the start limit counts until one is set, and never more than the hard limit")
	}
	if err := AdmitTraffic(exp(nil), 0); err != nil {
		t.Fatal("no traffic is always fine:", err)
	}
}

func TestTrafficSettingsAreValidated(t *testing.T) {
	ok := []LoadTarget{{Name: "gateway", URL: "http://gateway:8080/work"}}
	for want, l := range map[string]TrafficConfig{
		"":                 {StartLimit: 0, HardLimit: 10, Targets: ok},
		"hardLimit":        {StartLimit: 0, Targets: ok},
		"startLimit":       {StartLimit: 11, HardLimit: 10, Targets: ok},
		"at least one":     {HardLimit: 10},
		"unique name":      {HardLimit: 10, Targets: append(ok, ok[0])},
		"targets[0].url":   {HardLimit: 10, Targets: []LoadTarget{{Name: "x", URL: "file:///etc/passwd"}}},
		"without a user n": {HardLimit: 10, Targets: []LoadTarget{{Name: "x", URL: "http://me:pw@host/"}}},
	} {
		c := cfg()
		c.Environments["local"] = Environment{Prometheus: PrometheusConfig{URL: "http://p"}, Load: &l}
		if err := c.validate(); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", want, err)
		}
	}
}

func TestAdmitKubeContext(t *testing.T) {
	env := Environment{Kubernetes: KubernetesConfig{Contexts: []string{"staging"}}}
	if err := AdmitKubeContext(env, "staging"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"prod", "", "staging-2"} {
		if rej, ok := AsRejection(AdmitKubeContext(env, c)); !ok || rej.Code != CodeEnvNotAllowed {
			t.Fatalf("context %q must be rejected", c)
		}
	}
}

func TestServerSettingsAreValidated(t *testing.T) {
	one := 1.0
	good := CheckTemplate{ID: "errors", Name: "Errors", Query: `x{service="$service"}`, Max: &one}
	env := func(c Checks, runs int) *Config {
		c0 := cfg()
		c0.Environments = map[string]Environment{"mesh": {Prometheus: PrometheusConfig{URL: "http://p"}, MaxConcurrentRuns: runs, Checks: c}}
		return c0
	}
	if err := env(Checks{Services: []string{"gate-way"}, Templates: []CheckTemplate{good}}, 0).validate(); err != nil {
		t.Fatal(err)
	}
	if n := (Environment{}).ConcurrentRuns(); n != 1 {
		t.Fatalf("default concurrency = %d, want 1", n)
	}
	noLimit, noService := good, good
	noLimit.Max, noService.Query = nil, "up"
	for want, c := range map[string]*Config{
		"maxConcurrentRuns": env(Checks{}, -1),
		"may only contain":  env(Checks{Services: []string{`x"} or up{a="`}}, 0), // would change the query
		"unique id":         env(Checks{Templates: []CheckTemplate{good, good}}, 0),
		"min or max":        env(Checks{Templates: []CheckTemplate{noLimit}}, 0),
		"must contain":      env(Checks{Templates: []CheckTemplate{noService}}, 0),
	} {
		if err := c.validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestExampleConfigsLoad(t *testing.T) {
	for _, f := range []string{"mesh/chaosctl.yaml", "server/chaosctl.yaml"} {
		if _, err := LoadConfig("../../examples/" + f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestAClusterIsNamedByTheIDOfItsNamespace(t *testing.T) {
	for id, ok := range map[string]bool{"": true, "0b9b1f2e-2c5e-4c0f-9c59-5a4d0c3e7f11": true, "staging": false, "0b9b1f2e-2c5e-4c0f-9c59-5a4d0c3e7f11 ": false} {
		e := Environment{Prometheus: PrometheusConfig{URL: "http://p"}, Kubernetes: KubernetesConfig{ClusterID: id}}
		if p := e.validate("perf"); (len(p) == 0) != ok {
			t.Errorf("%q: %v", id, p)
		}
	}
}

func TestEnvironmentCanOnlyNarrowTheAllowedFaults(t *testing.T) {
	c := cfg()
	e := c.Environments["local"]
	e.AllowedFaults = []string{docker.FaultContainerStop}
	c.Environments["local"] = e
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	_, err := Admit(c, exp(nil), reg())
	if r, ok := AsRejection(err); !ok || r.Code != CodeFaultNotAllowed || !strings.Contains(r.Message, "local") {
		t.Fatalf("latency is allowed globally, not here: %v", err)
	}
	if e.AllowedFaults = []string{}; len(c.FaultsIn(e)) != 0 {
		t.Fatal("an empty list means none, not all")
	}
	e.AllowedFaults = []string{"kubernetes.pod-kill"}
	c.Environments["local"] = e
	if err := c.validate(); err == nil {
		t.Fatal("an environment must not add a fault")
	}
}

func TestKubernetesServicesNeedNameNamespaceAndSelector(t *testing.T) {
	good := KubernetesService{Name: "pay", Namespace: "shop", Selector: map[string]string{"app": "pay"}}
	for name, x := range map[string]struct {
		services []KubernetesService
		ok       bool
	}{
		"good": {[]KubernetesService{good}, true}, "twice": {[]KubernetesService{good, good}, false},
		"no selector": {[]KubernetesService{{Name: "pay", Namespace: "shop"}}, false}, "no namespace": {[]KubernetesService{{Name: "pay", Selector: good.Selector}}, false},
	} {
		e := Environment{Prometheus: PrometheusConfig{URL: "http://p"}, Kubernetes: KubernetesConfig{Services: x.services}}
		if got := len(e.validate("x")) == 0; got != x.ok {
			t.Errorf("%s: valid = %v", name, got)
		}
	}
}

func TestASearchForTheLimitIsBoundByTheSameRules(t *testing.T) {
	search := func(target string, peak int, duration time.Duration) *experiment.Experiment {
		return exp(func(s *experiment.Spec) {
			s.Fault, s.BlastRadius, s.Target = nil, nil, experiment.Target{}
			s.Duration = experiment.Duration(duration)
			s.Load = &experiment.Load{Type: "k6", Params: experiment.LoadParams{Target: target, Pattern: experiment.PatternSteps, Rate: 100, Step: 100, Peak: peak}}
		})
	}
	c := cfg()
	if _, err := Admit(c, search("gateway", 200, time.Minute), reg()); err == nil || !strings.Contains(err.Error(), "not allowed in environment") {
		t.Fatalf("no load section means no traffic: %v", err)
	}
	c.Environments["local"] = Environment{Load: &TrafficConfig{StartLimit: 100, HardLimit: 500, Targets: []LoadTarget{{Name: "gateway", URL: "http://g/work"}}}}
	for name, tc := range map[string]struct {
		e    *experiment.Experiment
		code string
	}{
		"allowed":              {search("gateway", 500, time.Minute), ""},
		"above the hard limit": {search("gateway", 600, time.Minute), CodeGuardrailExceeded},
		"unknown target":       {search("http://prod/", 200, time.Minute), CodeInvalidParams},
		"too long":             {search("gateway", 200, c.Guardrails.MaxDuration.D()+time.Second), CodeGuardrailExceeded},
	} {
		inj, err := Admit(c, tc.e, reg())
		rej, _ := AsRejection(err)
		if inj != nil || tc.code == "" && err != nil || tc.code != "" && (rej == nil || rej.Code != tc.code) {
			t.Errorf("%s: %v %v", name, inj, err)
		}
	}
	if err := AdmitTraffic(search("gateway", 200, time.Minute), 199); err == nil {
		t.Error("the last step must stay below the limit in force")
	}
	if a, b := TargetKey(search("gateway", 200, time.Minute)), TargetKey(exp(nil)); a != "local/load/gateway" || a == b {
		t.Errorf("a search has a lock of its own: %q %q", a, b)
	}
}

func TestATeamsAddressInTheConfigIsRefusedWithoutShowingIt(t *testing.T) {
	for _, tc := range []struct {
		n    MSTeamsConfig
		want string
	}{
		{MSTeamsConfig{WebhookEnv: "CHAOS_MSTEAMS_WEBHOOK", Teams: map[string]string{"Shop": "SHOP_1"}}, ""},
		{MSTeamsConfig{}, "webhookEnv"},
		{MSTeamsConfig{WebhookEnv: "https://x.example/top-secret"}, "webhookEnv"},
		{MSTeamsConfig{WebhookEnv: "OK", Teams: map[string]string{"Shop": "https://x.example/top-secret"}}, "teams.Shop"},
	} {
		c := cfg()
		c.Notify.MSTeams = &tc.n
		err := c.validate()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret")) {
			t.Errorf("%+v: %v", tc.n, err)
		}
	}
}
