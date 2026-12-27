package wiring_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/kubernetes"
	"github.com/Mostafaa021/chaos-service/internal/safety"
)

const (
	chart         = "../../deploy/helm/chaos"
	exampleValues = "../../examples/kubernetes/deploy/values.yaml"
)

type (
	rule       struct{ APIGroups, Resources, Verbs []string }
	kubeObject struct {
		Kind     string
		Metadata struct{ Name, Namespace string }
		Data     map[string]string
		Rules    []rule
		Spec     struct {
			Replicas int
			Template struct {
				Metadata struct{ Annotations map[string]string }
				Spec     podSpec
			}
			TLS []struct {
				Hosts      []string
				SecretName string `yaml:"secretName"`
			}
			// Of an Ingress object: what it passes on, and to whom.
			Rules []struct {
				HTTP struct {
					Paths []struct {
						Path    string
						Backend struct{ Service struct{ Name string } }
					}
				}
			}
			// Of a NetworkPolicy: who may connect.
			Ingress []struct{ From []map[string]any }
		}
	}
	podSpec struct {
		SecurityContext struct {
			RunAsNonRoot bool `yaml:"runAsNonRoot"`
		} `yaml:"securityContext"`
		Automount  *bool  `yaml:"automountServiceAccountToken"`
		Account    string `yaml:"serviceAccountName"`
		Grace      int    `yaml:"terminationGracePeriodSeconds"`
		Containers []struct {
			Image           string
			SecurityContext struct {
				AllowPrivilegeEscalation *bool `yaml:"allowPrivilegeEscalation"`
				ReadOnlyRootFilesystem   bool  `yaml:"readOnlyRootFilesystem"`
				Capabilities             struct{ Drop []string }
			} `yaml:"securityContext"`
			Lifecycle struct {
				PreStop struct{ Exec struct{ Command []string } } `yaml:"preStop"`
			}
			EnvFrom []any `yaml:"envFrom"`
			Env     []struct {
				Name, Value string
				ValueFrom   struct {
					SecretKeyRef struct{ Name, Key string } `yaml:"secretKeyRef"`
				} `yaml:"valueFrom"`
			}
			Resources struct{ Limits struct{ Memory string } }
		}
	}
)

func decodeAll(t *testing.T, r io.Reader) (out []kubeObject) {
	t.Helper()
	for d := yaml.NewDecoder(r); ; {
		var o kubeObject
		if err := d.Decode(&o); errors.Is(err, io.EOF) {
			return out
		} else if err != nil {
			t.Fatal(err)
		}
		if o.Kind != "" {
			out = append(out, o)
		}
	}
}

// helm renders the chart as "helm install chaos -n chaos" would. CI has Helm; on
// a computer without it the test is skipped.
func helm(t *testing.T, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI must have helm: ", err)
		}
		t.Skip("helm is not installed")
	}
	// Go reuses a test's old result unless a file that the test itself read has
	// changed. It can't see what Helm reads.
	if err := filepath.WalkDir(chart, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			_, err = os.ReadFile(p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(exampleValues); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("helm", append([]string{"template", "chaos", chart, "-n", "chaos", "--kube-version", "1.34.0"}, args...)...)
	var stderr strings.Builder
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		return "", errors.New(stderr.String())
	}
	return string(out), nil
}

func render(t *testing.T, args ...string) map[string]kubeObject {
	t.Helper()
	s, err := helm(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]kubeObject{}
	for _, o := range decodeAll(t, strings.NewReader(s)) {
		out[strings.TrimPrefix(o.Metadata.Namespace+"/", "/")+o.Kind+"/"+o.Metadata.Name] = o
	}
	return out
}

// What the chart writes must be what the program reads.
func TestChartSettingsLoadAndPointToThePodsOwnAccount(t *testing.T) {
	data := render(t, "-f", exampleValues)["ConfigMap/chaos-config"].Data
	dir := t.TempDir()
	for name, s := range data {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := safety.LoadConfig(filepath.Join(dir, "chaosctl.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	env := cfg.Environments["cluster"]
	if env.Kubernetes.Kubeconfig != "/etc/chaos/kubeconfig" {
		t.Errorf("kubeconfig %q is not the file that the pod mounts", env.Kubernetes.Kubeconfig)
	}
	ctx, err := kubernetes.ResolveContext(filepath.Join(dir, "kubeconfig"), "")
	if err != nil || !slices.Contains(env.Kubernetes.Contexts, ctx) {
		t.Errorf("context %q, allowed %v, err %v", ctx, env.Kubernetes.Contexts, err)
	}
}

// Testers see the same services, faults and checks in the cluster, whether the
// tool runs in Docker or in the cluster too. Only addresses may differ.
func TestChartExampleMatchesTheDockerSetup(t *testing.T) {
	compose, err := safety.LoadConfig("../../examples/server/chaosctl.cluster.yaml")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "chaosctl.yaml")
	if err := os.WriteFile(f, []byte(render(t, "-f", exampleValues)["ConfigMap/chaos-config"].Data["chaosctl.yaml"]), 0o600); err != nil {
		t.Fatal(err)
	}
	pods, err := safety.LoadConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	want, got := compose.Environments["cluster"], pods.Environments["cluster"]
	got.Prometheus, got.AgentTokenEnv = want.Prometheus, want.AgentTokenEnv
	got.Kubernetes.Kubeconfig, got.Kubernetes.Contexts = want.Kubernetes.Kubeconfig, want.Kubernetes.Contexts
	for i := range got.Load.Targets {
		got.Load.Targets[i].URL = want.Load.Targets[i].URL
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("in the cluster %+v\nin Docker %+v", got, want)
	}
	pods.Guardrails.AllowedFaults = compose.Guardrails.AllowedFaults // Docker has two more kinds of fault
	if !reflect.DeepEqual(pods.Guardrails, compose.Guardrails) {
		t.Errorf("limits in the cluster %+v\nin Docker %+v", pods.Guardrails, compose.Guardrails)
	}
}

func TestChartPodsHaveNoRightsTheyDontNeed(t *testing.T) {
	objects := render(t, "-f", exampleValues)
	for _, name := range []string{"web", "server", "agent"} {
		p := objects["Deployment/chaos-"+name].Spec.Template.Spec
		if len(p.Containers) != 1 {
			t.Fatalf("%s: %d containers", name, len(p.Containers))
		}
		c := p.Containers[0]
		if s := c.SecurityContext; !p.SecurityContext.RunAsNonRoot || s.AllowPrivilegeEscalation == nil || *s.AllowPrivilegeEscalation ||
			!s.ReadOnlyRootFilesystem || !slices.Equal(s.Capabilities.Drop, []string{"ALL"}) {
			t.Errorf("%s runs with more than it needs: %+v", name, s)
		}
		if p.Automount == nil || *p.Automount != (name == "agent") {
			t.Errorf("%s: only the agent has an account of the cluster", name)
		}
		if (len(c.EnvFrom) != 0) != (name == "server") {
			t.Errorf("%s: only the server gets the whole Secret", name)
		}
		var secrets []string
		for _, e := range c.Env {
			if k := e.ValueFrom.SecretKeyRef.Key; k != "" {
				secrets = append(secrets, k)
			}
		}
		if want := map[string][]string{"agent": {"CHAOS_AGENT_TOKEN"}}[name]; !slices.Equal(secrets, want) {
			t.Errorf("%s gets %v of the Secret, want %v", name, secrets, want)
		}
		if c.Resources.Limits.Memory == "" {
			t.Errorf("%s has no memory limit", name)
		}
	}
	if g := objects["Deployment/chaos-agent"].Spec.Template.Spec.Grace; g < 300 {
		t.Errorf("the agent has %d seconds to undo its fault", g)
	}
	for k, o := range objects {
		if o.Kind == "Secret" {
			t.Errorf("%s: a Secret of the chart would end up in Helm's history", k)
		}
	}
}

// The chart and the manifest for a computer outside the cluster give the agent
// the same rights, in the listed namespaces only.
func TestChartAgentRightsMatchTheManifest(t *testing.T) {
	f, err := os.Open("../../examples/kubernetes/rbac.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	manifest := map[string][]rule{}
	for _, o := range decodeAll(t, f) {
		manifest[o.Metadata.Name] = append(manifest[o.Metadata.Name], o.Rules...)
	}
	got := map[string][]rule{}
	for k, o := range render(t, "-f", exampleValues) {
		if len(o.Rules) != 0 {
			got[k] = o.Rules
		}
	}
	want := map[string][]rule{
		"ClusterRole/chaos-chaos-agent-read-namespaces": manifest["chaosctl-read-namespaces"],
		"mesh/Role/chaos-chaos-agent":                   manifest["chaosctl-target"],
		"payments/Role/chaos-chaos-agent":               manifest["chaosctl-target"],
	}
	if len(manifest["chaosctl-target"]) != 5 || !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestChartWithAHostIsHTTPSOnly(t *testing.T) {
	o := render(t, "-f", exampleValues, "--set", "publicUrl=,host=chaos.example.com,ingress.enabled=true,ingress.tlsSecret=cert")
	tls := o["Ingress/chaos"].Spec.TLS
	if len(tls) != 1 || !slices.Equal(tls[0].Hosts, []string{"chaos.example.com"}) || tls[0].SecretName != "cert" {
		t.Errorf("tls: %+v", tls)
	}
	for _, e := range o["Deployment/chaos-server"].Spec.Template.Spec.Containers[0].Env {
		if e.Name == "CHAOS_PUBLIC_URL" && e.Value != "https://chaos.example.com" {
			t.Errorf("public address %q", e.Value)
		}
	}
}

// The end-to-end test measures it: without this, an update gives some people an error.
func TestChartPodsAnswerTheLastRequestsBeforeTheyStop(t *testing.T) {
	o := render(t, "-f", exampleValues)
	for _, name := range []string{"web", "server"} {
		if c := o["Deployment/chaos-"+name].Spec.Template.Spec.Containers[0].Lifecycle.PreStop.Exec.Command; !slices.Equal(c, []string{"sleep", "5"}) {
			t.Errorf("%s stops at once: %v", name, c)
		}
	}
}

// Without a restart, the pods would go on with the old settings.
func TestChartRestartsThePodsWhenASettingChanges(t *testing.T) {
	sum := func(name string, args ...string) string {
		return render(t, append([]string{"-f", exampleValues}, args...)...)["Deployment/chaos-"+name].Spec.Template.Metadata.Annotations["checksum/config"]
	}
	for _, name := range []string{"server", "agent"} {
		if a, b := sum(name), sum(name, "--set", "config.guardrails.maxTargets=1"); a == "" || a == b {
			t.Errorf("%s: %q, after a change %q", name, a, b)
		}
	}
}

const perfID = "0b9b1f2e-2c5e-4c0f-9c59-5a4d0c3e7f11"

func TestChartInstallsOnlyAgentsInAFurtherCluster(t *testing.T) {
	whole := render(t, "-f", exampleValues)
	got := render(t, "-f", exampleValues, "--set", "agent.serverUrl=https://chaos.example.com,agent.caConfigMap=company-ca,config.environments.cluster.kubernetes.clusterId="+perfID)
	for k, o := range got {
		if o.Kind == "Service" || o.Kind == "Ingress" || o.Kind == "Deployment" && k != "Deployment/chaos-agent" || o.Kind == "NetworkPolicy" && k != "NetworkPolicy/chaos-agent" {
			t.Errorf("%s is not needed next to agents", k)
		}
		if !reflect.DeepEqual(o.Rules, whole[k].Rules) {
			t.Errorf("%s: other rights than in the first cluster: %+v", k, o.Rules)
		}
	}
	if _, ok := got["NetworkPolicy/chaos-agent"]; !ok {
		t.Error("nobody may connect to an agent, here too")
	}
	env := map[string]string{}
	for _, e := range got["Deployment/chaos-agent"].Spec.Template.Spec.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["CHAOS_SERVER_URL"] != "https://chaos.example.com" || env["SSL_CERT_DIR"] == "" {
		t.Errorf("the agent gets %v", env)
	}
}

func TestChartWayInForAgentsIsClosedUntilItIsOpened(t *testing.T) {
	const host = "publicUrl=,host=chaos.example.com,ingress.enabled=true,networkPolicy.ingressNamespace=ingress"
	look := func(args ...string) (paths []string, clients int) {
		o := render(t, append([]string{"-f", exampleValues}, args...)...)
		for _, x := range o {
			if x.Kind == "Ingress" {
				for _, p := range x.Spec.Rules[0].HTTP.Paths {
					paths = append(paths, x.Metadata.Name+" "+p.Path+" "+p.Backend.Service.Name)
				}
			}
		}
		slices.Sort(paths)
		return paths, len(o["NetworkPolicy/chaos-server"].Spec.Ingress[0].From)
	}
	paths, clients := look("--set", host)
	if !slices.Equal(paths, []string{"chaos / chaos-web"}) || clients != 2 {
		t.Errorf("closed: %q, %d kinds of clients reach the server", paths, clients)
	}
	paths, clients = look("--set", host+",ingress.agents.enabled=true")
	if !slices.Equal(paths, []string{"chaos / chaos-web", "chaos-agents /agent/ chaos-server"}) || clients != 3 {
		t.Errorf("open: %q, %d kinds of clients reach the server", paths, clients)
	}
}

func TestChartRefusesAnIncompleteSetup(t *testing.T) {
	for want, args := range map[string][]string{
		"set host":                        {"--set", "publicUrl=,ingress.enabled=true"},
		"set images.tag":                  {"--set", "images.tag="},
		"set config.environments":         {"--set", "config.environments=null"},
		"publicUrl is only for a try":     {"--set", "host=a.example.com,ingress.enabled=true"},
		"must not contain the namespace ": {"--set", "agent.namespaces={mesh,chaos}"},
		"set secret":                      {"--set", "secret="},
		// Several clusters: without these, a fault could hit the wrong one, or the token travel in the open.
		"set config.environments.perf.kubernetes.clusterId":    {"--set", "config.environments.perf.kubernetes.kubeconfig=x,config.environments.cluster.kubernetes.clusterId=" + perfID},
		"set config.environments.cluster.kubernetes.clusterId": {"--set", "agent.serverUrl=https://chaos.example.com"},
		"must begin with https://":                             {"--set", "agent.serverUrl=http://chaos.example.com"},
		"set networkPolicy.ingressNamespace":                   {"--set", "publicUrl=,host=a.example.com,ingress.enabled=true,ingress.agents.enabled=true"},
	} {
		if _, err := helm(t, append([]string{"-f", exampleValues}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
}
