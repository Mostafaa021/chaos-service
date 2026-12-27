//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins/metrics/prometheus"
)

// TestPods runs the basic pod scenarios on a cluster that is already there, such
// as the Kubernetes of Docker Desktop. It needs nothing but two images in it, and
// works in two namespaces of its own, which it deletes afterwards.
//
//	E2E_SUITE=pods go test -tags e2e -timeout 30m -v ./test/e2e/
//
// E2E_KUBE_CONTEXT names another cluster, for example kind-chaos. Only a cluster
// on this computer is accepted: the current context may be a shared one.

const (
	podsNS     = "chaos-e2e-pods"
	podsPromNS = podsNS + "-metrics" // not opted in, so no fault can blind the checks
	podsPort   = "19192"
	podsErrors = `(sum(rate(demo_http_requests_total{service="payment-service",code=~"5.."}[30s])) or vector(0)) / sum(rate(demo_http_requests_total{service="payment-service"}[30s]))`
)

var (
	podsContext = envOr("E2E_KUBE_CONTEXT", "docker-desktop")
	podsFile    string // a kubeconfig of its own: the scenarios change the current context
	podsProm    = prometheus.New("http://127.0.0.1:" + podsPort)
)

func podsKubectl(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("kubectl", append([]string{"--kubeconfig", podsFile, "--context", podsContext}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", args, err, b)
	}
	return string(b)
}

// podsApply applies a file of the repository with other names in it.
func podsApply(t *testing.T, file string, oldNew ...string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "apply.yaml")
	must(os.WriteFile(p, []byte(podsText(t, file, oldNew...)), 0o600))
	podsKubectl(t, "apply", "-f", p)
}

func podsText(t *testing.T, file string, oldNew ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "examples", "kubernetes", file))
	must(err)
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	for i := 0; i < len(oldNew); i += 2 {
		if !strings.Contains(s, oldNew[i]) {
			t.Fatalf("%s no longer contains %q", file, oldNew[i])
		}
		s = strings.ReplaceAll(s, oldNew[i], oldNew[i+1])
	}
	return s
}

// podsKill is the example that kills 1 of 3 pods, in the namespace of this suite.
func podsKill(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "payment-pod-kill.yaml")
	must(os.WriteFile(p, []byte(podsText(t, "experiments/payment-pod-kill.yaml", "namespace: payments", "namespace: "+podsNS)), 0o600))
	return p
}

// podsUIDs: which ready copies of payment-service exist.
func podsUIDs(t *testing.T) (ids []string) {
	t.Helper()
	s := podsKubectl(t, "-n", podsNS, "get", "pods", "-l", "app=payment-service", "-o",
		`jsonpath={range .items[*]}{.metadata.uid} {.status.conditions[?(@.type=="Ready")].status} {.metadata.deletionTimestamp}{"\n"}{end}`)
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[1] == "True" {
			ids = append(ids, f[0])
		}
	}
	slices.Sort(ids)
	return ids
}

// oneNewPod: exactly one of the three pods was replaced.
func oneNewPod(t *testing.T, before []string) {
	t.Helper()
	waitUntil(t, time.Minute, "three pods are ready", func() bool { return len(podsUIDs(t)) == 3 })
	after, stayed := podsUIDs(t), 0
	for _, id := range before {
		if slices.Contains(after, id) {
			stayed++
		}
	}
	if len(before) != 3 || stayed != 2 {
		t.Fatalf("%d pods stayed, want 2 of 3: before %v, after %v", stayed, before, after)
	}
}

type kubeconfig map[string]any

func (k kubeconfig) use(context string) {
	k["current-context"] = context
	b, err := json.Marshal(k) // JSON is YAML too
	must(err)
	must(os.WriteFile(podsFile, b, 0o600))
}

// podsKubeconfig copies the one cluster out of the user's file. "elsewhere" is a
// cluster that nobody allowed; it can't be reached, so whoever asks it fails.
func podsKubeconfig(t *testing.T) kubeconfig {
	t.Helper()
	if podsContext != "docker-desktop" && !strings.HasPrefix(podsContext, "kind-") {
		t.Fatalf("E2E_KUBE_CONTEXT=%s: this suite only runs on docker-desktop or a kind cluster", podsContext)
	}
	out, err := exec.Command("kubectl", "config", "view", "--raw", "--minify", "--flatten", "--context", podsContext, "-o", "json").Output()
	if err != nil {
		t.Fatalf("no cluster %q. In Docker Desktop: Settings → Kubernetes → Enable Kubernetes", podsContext)
	}
	var k kubeconfig
	must(json.Unmarshal(out, &k))
	cluster := k["clusters"].([]any)[0].(map[string]any)
	server, err := url.Parse(cluster["cluster"].(map[string]any)["server"].(string))
	must(err)
	if !slices.Contains([]string{"127.0.0.1", "localhost", "kubernetes.docker.internal"}, server.Hostname()) {
		t.Fatalf("the cluster %s is at %s, not on this computer", podsContext, server.Hostname())
	}
	user := k["users"].([]any)[0].(map[string]any)["name"]
	k["clusters"] = append(k["clusters"].([]any), map[string]any{"name": "elsewhere", "cluster": map[string]any{"server": "https://127.0.0.1:1"}})
	k["contexts"] = append(k["contexts"].([]any), map[string]any{"name": "elsewhere", "context": map[string]any{"cluster": "elsewhere", "user": user}})
	k.use(podsContext)
	return k
}

func startPods(t *testing.T) kubeconfig {
	t.Helper()
	dir := t.TempDir()
	podsFile = filepath.Join(dir, "kubeconfig")
	k := podsKubeconfig(t)
	remove := func() {
		podsKubectl(t, "delete", "namespace", podsNS, podsPromNS, "--ignore-not-found", "--timeout=120s")
		podsKubectl(t, "delete", "clusterrole,clusterrolebinding", podsPromNS, podsNS+"-read-namespaces", podsNS+"-target", "--ignore-not-found")
	}
	remove() // left over from an interrupted run
	t.Cleanup(func() {
		k.use(podsContext)
		remove()
	})

	podsApply(t, "prometheus.yaml", "[payments, mesh, mesh-edge]", "["+podsNS+"]", "mesh-edge", podsPromNS, "demo-prometheus", podsPromNS,
		"  type: NodePort\n", "", ", nodePort: 30090", "")
	podsApply(t, "demo.yaml", "name: payments", "name: "+podsNS, "namespace: payments", "namespace: "+podsNS)
	podsApply(t, "rbac.yaml", "namespace: payments", "namespace: "+podsNS, "chaosctl-read-namespaces", podsNS+"-read-namespaces", "chaosctl-target", podsNS+"-target")

	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	forward := filepath.Join(dir, "forward") // the scenarios change the other one
	b, err := os.ReadFile(podsFile)
	must(err)
	must(os.WriteFile(forward, b, 0o600))
	go func() { // it ends when its pod does, so again and again
		for ctx.Err() == nil {
			_ = exec.CommandContext(ctx, "kubectl", "--kubeconfig", forward, "--context", podsContext, "-n", podsPromNS, "port-forward", "service/prometheus", podsPort+":9090").Run()
			time.Sleep(time.Second)
		}
	}()

	cfgPath = filepath.Join(dir, "chaosctl.yaml")
	must(os.WriteFile(cfgPath, []byte(`environments:
  cluster:
    prometheus: { url: "http://127.0.0.1:`+podsPort+`" }
    kubernetes: { kubeconfig: '`+podsFile+`', contexts: [`+podsContext+`, chaosctl] }
guardrails: { maxDuration: 10m, maxBlastRadiusPercent: 50, maxTargets: 3, allowedFaults: [kubernetes.pod-kill] }
`), 0o600))
	return k
}

// assertPodsHealthy: three ready pods, and no error left in what the checks see.
func assertPodsHealthy(t *testing.T) {
	t.Helper()
	waitUntil(t, 3*time.Minute, "three ready pods that answer without errors", func() bool {
		v, err := podsProm.Query(context.Background(), podsErrors)
		return err == nil && v == 0 && len(podsUIDs(t)) == 3
	})
}

func TestPods(t *testing.T) {
	if storageKind != "pods" {
		t.Skip("set E2E_SUITE=pods")
	}
	k := startPods(t)
	waitUntil(t, 3*time.Minute, "Prometheus answers", func() bool {
		res, err := http.Get("http://127.0.0.1:" + podsPort + "/-/ready")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
	assertPodsHealthy(t)
	time.Sleep(30 * time.Second) // until the checks see a full 30s of traffic

	scenario(t, "P01 1 of 3 pods is killed → a new one with another name, Passed", func(t *testing.T) {
		before := podsUIDs(t)
		out, code := chaosctl(t, "run", podsKill(t))
		expect(t, out, code, 0, "Passed")
		oneNewPod(t, before)
	})

	scenario(t, "P02 the namespace is not opted in → Rejected, no pod is touched", func(t *testing.T) {
		t.Cleanup(func() { podsKubectl(t, "label", "namespace", podsNS, "chaos.company/enabled=true", "--overwrite") })
		podsKubectl(t, "label", "namespace", podsNS, "chaos.company/enabled-")
		before := podsUIDs(t)
		out, code := chaosctl(t, "run", podsKill(t))
		expect(t, out, code, 2, "TARGET_NOT_OPTED_IN")
		if after := podsUIDs(t); !slices.Equal(before, after) {
			t.Fatalf("the pods changed: before %v, after %v", before, after)
		}
	})

	scenario(t, "P03 the current context is another cluster → Rejected before it is asked; --kube-context chooses the right one", func(t *testing.T) {
		t.Cleanup(func() { k.use(podsContext) })
		k.use("elsewhere")
		out, code := chaosctl(t, "run", podsKill(t))
		expect(t, out, code, 2, "ENV_NOT_ALLOWED")
		out, code = chaosctl(t, "run", podsKill(t), "--dry-run", "--kube-context", podsContext)
		expect(t, out, code, 0, podsNS+"/payment-service-")
		k.use(podsContext)
		out, code = chaosctl(t, "run", podsKill(t), "--kube-context", "elsewhere") // the flag is checked too
		expect(t, out, code, 2, "ENV_NOT_ALLOWED")
	})

	scenario(t, "P04 chaosctl is killed after the pod → Kubernetes repairs it, the target stays locked; cleanup finds the cluster again", func(t *testing.T) {
		t.Cleanup(func() { k.use(podsContext) })
		before := podsUIDs(t)
		p := startChaosctl(t, "run", podsKill(t))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		p.kill(t)
		oneNewPod(t, before)
		out, code := chaosctl(t, "run", podsKill(t))
		expect(t, out, code, 2, "TARGET_BUSY")

		k.use("elsewhere") // somebody switched meanwhile: the record knows better
		out, code = chaosctl(t, "cleanup", "--all", "--force")
		expect(t, out, code, 0, "clean")
		out, code = chaosctl(t, "cleanup", "--all", "--force")
		expect(t, out, code, 0, "nothing to clean up")
	})

	scenario(t, "P05 with the account of rbac.yaml, which may do nothing else → Passed, JUnit and JSON", func(t *testing.T) {
		token := strings.TrimSpace(podsKubectl(t, "-n", podsNS, "create", "token", "chaosctl", "--duration=1h"))
		cluster := k["clusters"].([]any)[0].(map[string]any)["name"]
		k["users"] = append(k["users"].([]any), map[string]any{"name": "chaosctl", "user": map[string]any{"token": token}})
		k["contexts"] = append(k["contexts"].([]any), map[string]any{"name": "chaosctl", "context": map[string]any{"cluster": cluster, "user": "chaosctl"}})
		k.use(podsContext)
		for _, c := range []struct{ may, ns, want string }{
			{"create pods --subresource=eviction", podsNS, "yes"},
			{"create pods --subresource=eviction", podsPromNS, "no"},
			{"delete pods", podsNS, "no"},
			{"get secrets", podsNS, "no"},
		} {
			// "no" ends with exit code 1.
			b, _ := exec.Command("kubectl", append([]string{"--kubeconfig", podsFile, "--context", "chaosctl", "-n", c.ns, "auth", "can-i"}, strings.Fields(c.may)...)...).Output()
			if got := strings.TrimSpace(string(b)); got != c.want {
				t.Fatalf("may it %s in %s? %q, want %q", c.may, c.ns, got, c.want)
			}
		}
		before, junit := podsUIDs(t), filepath.Join(t.TempDir(), "junit.xml")
		out, code := chaosctl(t, "run", podsKill(t), "--kube-context", "chaosctl", "--junit", junit)
		expect(t, out, code, 0, "Passed")
		oneNewPod(t, before)
		if b, err := os.ReadFile(junit); err != nil || !strings.Contains(string(b), "<testsuite") || strings.Contains(string(b), "<failure") {
			t.Fatalf("JUnit: %v\n%s", err, b)
		}
		reports, _ := filepath.Glob(filepath.Join(stateDir, "reports", "*.json"))
		if len(reports) != 1 {
			t.Fatalf("%d JSON reports, want 1", len(reports))
		}
		b, err := os.ReadFile(reports[0])
		must(err)
		var r struct{ Status string }
		if json.Unmarshal(b, &r) != nil || r.Status != "Passed" {
			t.Fatalf("the JSON report says %q\n%s", r.Status, b)
		}
		if strings.Contains(out+fmt.Sprint(string(b)), token) {
			t.Fatal("the token is in the output or in the report")
		}
	})
}
