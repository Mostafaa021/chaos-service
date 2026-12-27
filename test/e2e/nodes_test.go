//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestNodes runs chaosctl against a cluster with several nodes, which is made for
// this test and thrown away: a pod that belongs to its node, a node that fails
// during a run, what else others change meanwhile, and disruption budgets.
//
//	E2E_SUITE=nodes go test -tags e2e -timeout 30m -v ./test/e2e/
//
// It needs neither the demo mesh nor the cluster kind-chaos.

const (
	nodesName = "chaos-e2e-nodes"
	nodesMain = nodesName + "-control-plane" // measures and sends traffic, no fault gets here
	nodesProm = "19191"                      // not 19090: that belongs to kind-chaos
)

var nodesKubeconfig string // never the user's file: kind would switch the current context

func nodesKubectl(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("kubectl", append([]string{"--kubeconfig", nodesKubeconfig}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", args, err, b)
	}
	return string(b)
}

// placed lists the ready pods of an app as node → UID.
func placed(t *testing.T, app string) map[string]string {
	t.Helper()
	out := map[string]string{}
	s := nodesKubectl(t, "-n", "payments", "get", "pods", "-l", "app="+app, "-o",
		`jsonpath={range .items[*]}{.spec.nodeName} {.metadata.uid} {.status.conditions[?(@.type=="Ready")].status} {.metadata.deletionTimestamp}{"\n"}{end}`)
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) == 3 && f[2] == "True" {
			out[f[0]] = f[1]
		}
	}
	return out
}

// anywhereReady: how many copies of the app "anywhere" are ready, and how many exist.
func anywhereReady(t *testing.T) string {
	t.Helper()
	return nodesKubectl(t, "-n", "payments", "get", "deploy", "anywhere", "-o", "jsonpath={.status.readyReplicas} {.status.replicas}")
}

// budget protects the app "anywhere" until the scenario ends, and waits until
// Kubernetes has counted: so many of its four pods may go.
func budget(t *testing.T, minAvailable, allowed int) {
	t.Helper()
	t.Cleanup(func() { nodesKubectl(t, "-n", "payments", "delete", "pdb", "anywhere") })
	nodesKubectl(t, "-n", "payments", "create", "pdb", "anywhere", "--selector=app=anywhere", fmt.Sprintf("--min-available=%d", minAvailable))
	want := fmt.Sprintf("4 %d", allowed)
	waitUntil(t, time.Minute, "the budget has counted the pods", func() bool {
		return nodesKubectl(t, "-n", "payments", "get", "pdb", "anywhere", "-o", "jsonpath={.status.currentHealthy} {.status.disruptionsAllowed}") == want
	})
}

// anywhereUIDs: which copies of the app "anywhere" exist.
func anywhereUIDs(t *testing.T) string {
	t.Helper()
	return nodesKubectl(t, "-n", "payments", "get", "pods", "-l", "app=anywhere", "--sort-by=.metadata.uid", "-o", "jsonpath={.items[*].metadata.uid}")
}

// nodesExp writes an experiment that kills one copy of an app. The check only
// wants answers, so that a failure can only come from the recovery.
func nodesExp(t *testing.T, app string, duration, within time.Duration) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), app+".yaml")
	must(os.WriteFile(p, []byte(fmt.Sprintf(`apiVersion: chaos/v1
kind: Experiment
metadata: { name: nodes-%[1]s, team: payments }
spec:
  environment: nodes
  target: { kind: kubernetes, namespace: payments, selector: { app: %[1]s } }
  fault: { type: kubernetes.pod-kill, params: { gracePeriodSeconds: 0 } }
  blastRadius: { mode: count, value: 1, minHealthyRemaining: 1 }
  duration: %[2]s
  steadyState:
    - { name: still-answers, query: 'sum(rate(demo_http_requests_total{service="%[1]s",code="200"}[30s]))', min: 0.5 }
  recovery: { within: %[3]s }
`, app, duration, within)), 0o600))
	return p
}

func startNodes(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	nodesKubeconfig = filepath.Join(dir, "kubeconfig")
	remove := func() {
		_ = exec.Command("kind", "delete", "cluster", "--name", nodesName, "--kubeconfig", nodesKubeconfig).Run()
	}
	remove() // left over from an interrupted run
	t.Cleanup(remove)

	// The Kubernetes that is already on this computer: the image of kind-chaos.
	image := strings.TrimSpace(dockerCmd(t, "inspect", "-f", "{{.Config.Image}}", kindNode))
	kind := filepath.Join(dir, "kind.yaml")
	must(os.WriteFile(kind, []byte(`kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings: [{ containerPort: 30090, hostPort: `+nodesProm+`, protocol: TCP }]
  - role: worker
  - role: worker
`), 0o600))
	must(sh(root, "kind", "create", "cluster", "--name", nodesName, "--image", image, "--config", kind, "--kubeconfig", nodesKubeconfig, "--wait", "3m"))
	must(sh(root, "kind", "load", "docker-image", "--name", nodesName, "chaos-mesh/svc-go:latest"))
	giveNode(t, nodesMain, "prom/prometheus:v3.5.0")

	nodesKubectl(t, "apply", "-f", filepath.Join(root, "examples", "kubernetes", "prometheus.yaml"))
	nodesKubectl(t, "apply", "-f", filepath.Join(root, "test", "e2e", "testdata", "nodes.yaml"))
	nodesKubectl(t, "-n", "mesh-edge", "patch", "deploy", "prometheus", "-p", // away from the nodes that fail
		`{"spec":{"template":{"spec":{"nodeName":"`+nodesMain+`"}}}}`)

	cfgPath = filepath.Join(dir, "chaosctl.yaml")
	must(os.WriteFile(cfgPath, []byte(`environments:
  nodes:
    prometheus: { url: "http://127.0.0.1:`+nodesProm+`" }
    kubernetes: { kubeconfig: '`+nodesKubeconfig+`', contexts: [kind-`+nodesName+`] }
guardrails: { maxDuration: 10m, maxBlastRadiusPercent: 50, maxTargets: 3, allowedFaults: [kubernetes.pod-kill] }
`), 0o600))
}

// assertNodesHealthy: both nodes work, two apps have a copy on each of them, and
// the third has its four somewhere.
func assertNodesHealthy(t *testing.T) {
	t.Helper()
	waitUntil(t, 4*time.Minute, "every copy of the three apps is ready", func() bool {
		return len(placed(t, "node-agent")) == 2 && len(placed(t, "one-per-node")) == 2 && anywhereReady(t) == "4 4"
	})
}

func TestNodes(t *testing.T) {
	if storageKind != "nodes" {
		t.Skip("set E2E_SUITE=nodes")
	}
	startNodes(t)
	assertNodesHealthy(t)
	time.Sleep(30 * time.Second) // until the checks see a full 30s of traffic

	scenario(t, "N01 a pod of a DaemonSet is killed → a new one on the same node → Passed", func(t *testing.T) {
		before := placed(t, "node-agent")
		out, code := chaosctl(t, "run", nodesExp(t, "node-agent", 20*time.Second, time.Minute))
		expect(t, out, code, 0, "Passed")
		after, changed := placed(t, "node-agent"), 0
		for node, uid := range before {
			if after[node] == "" {
				t.Fatalf("no pod on %s: before %v, after %v", node, before, after)
			}
			if after[node] != uid {
				changed++
			}
		}
		if changed != 1 {
			t.Fatalf("%d pods are new, want 1: before %v, after %v", changed, before, after)
		}
	})

	scenario(t, "N02 a node fails during the run, its pod has no other place → Failed after recovery.within", func(t *testing.T) {
		node := nodesName + "-worker2"
		t.Cleanup(func() { dockerCmd(t, "start", node) }) // before the check of scenario
		p := startChaosctl(t, "run", nodesExp(t, "one-per-node", 90*time.Second, 30*time.Second))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		waitUntil(t, time.Minute, "the killed pod is replaced", func() bool { return len(placed(t, "one-per-node")) == 2 })
		dockerCmd(t, "stop", "-t", "5", node)
		out, code := p.wait(t, 5*time.Minute)
		expect(t, out, code, 1, "Failed")
		if !strings.Contains(out, "did not recover within 30s") || !strings.Contains(out, "1/2 pods ready for app=one-per-node") {
			t.Fatalf("the reason must be the pod that is missing:\n%s", out)
		}
		if s := nodesKubectl(t, "-n", "payments", "get", "pods", "-l", "app=one-per-node", "-o", "jsonpath={.items[*].status.phase}"); !strings.Contains(s, "Pending") {
			t.Fatalf("the replacement should wait for a node, got: %s", s)
		}
	})

	scenario(t, "N03 a node is emptied during the run, its pods move → Passed, and the report tells it", func(t *testing.T) {
		p := startChaosctl(t, "run", nodesExp(t, "anywhere", 40*time.Second, time.Minute))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		waitUntil(t, time.Minute, "the killed pod is replaced", func() bool { return anywhereReady(t) == "4 4" })
		time.Sleep(5 * time.Second) // so that the run has seen the new pod
		count := map[string]int{}
		node := ""
		for _, n := range strings.Fields(nodesKubectl(t, "-n", "payments", "get", "pods", "-l", "app=anywhere", "-o", "jsonpath={.items[*].spec.nodeName}")) {
			if count[n]++; count[n] > count[node] {
				node = n
			}
		}
		t.Cleanup(func() { nodesKubectl(t, "uncordon", node) })
		nodesKubectl(t, "drain", node, "--pod-selector", "app=anywhere", "--timeout=60s")
		out, code := p.wait(t, 5*time.Minute)
		expect(t, out, code, 0, "Passed")
		if n := strings.Count(out, "was evicted (EvictionByEvictionAPI)\n") / 2; n != count[node] { // live, and in the summary
			t.Fatalf("%d of %d evictions in the report:\n%s", n, count[node], out)
		}
	})

	scenario(t, "N06 a disruption budget needs all four pods → Skipped, no pod is touched", func(t *testing.T) {
		budget(t, 4, 0)
		before := anywhereUIDs(t)
		for _, args := range [][]string{{"run", "--dry-run"}, {"run"}} {
			out, code := chaosctl(t, append(args, nodesExp(t, "anywhere", 20*time.Second, time.Minute))...)
			expect(t, out, code, 2, "Skipped")
			if !strings.Contains(out, "protected by the disruption budget anywhere: it needs 4 healthy pods, and there are 4") {
				t.Fatalf("the reason must be the budget:\n%s", out)
			}
		}
		if after := anywhereUIDs(t); after != before {
			t.Fatalf("the pods changed: before %s, after %s", before, after)
		}
	})

	scenario(t, "N07 a disruption budget lets one pod go, the run wants two → Kubernetes refuses the second, Inconclusive", func(t *testing.T) {
		budget(t, 3, 1)
		p := nodesExp(t, "anywhere", 20*time.Second, time.Minute)
		b, err := os.ReadFile(p)
		must(err)
		must(os.WriteFile(p, []byte(strings.Replace(string(b), "mode: count, value: 1", "mode: count, value: 2", 1)), 0o600))
		before := strings.Fields(anywhereUIDs(t))
		out, code := chaosctl(t, "run", p)
		expect(t, out, code, 2, "Inconclusive")
		if !strings.Contains(out, "only 1 of 2 targets could be hit") || !strings.Contains(out, "The disruption budget anywhere needs 3 healthy pods") {
			t.Fatalf("the reason must be the budget:\n%s", out)
		}
		if _, hit, _ := strings.Cut(out, "targets    : "); strings.Count(strings.Split(hit, "\n")[0], "payments/") != 1 {
			t.Fatalf("the report must name the one pod that was hit:\n%s", out)
		}
		after, gone := anywhereUIDs(t), 0
		for _, uid := range before {
			if !strings.Contains(after, uid) {
				gone++
			}
		}
		if gone != 1 {
			t.Fatalf("%d pods went, want 1: before %v, after %s", gone, before, after)
		}
	})

	scenario(t, "N04 a new version is rolled out during the run → ends at once, Inconclusive because of the deploy", func(t *testing.T) {
		p := startChaosctl(t, "run", nodesExp(t, "anywhere", 5*time.Minute, time.Minute))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		nodesKubectl(t, "-n", "payments", "set", "env", "deploy/anywhere", "VERSION=2")
		out, code := p.wait(t, 3*time.Minute) // less than the 5 minutes it was to last
		expect(t, out, code, 2, "Inconclusive")
		if !strings.Contains(out, "a deploy happened during the run (Deployment/anywhere is being rolled out)") {
			t.Fatalf("the reason must be the deploy:\n%s", out)
		}
	})

	scenario(t, "N05 the namespace is deleted during the run → Error, target gone", func(t *testing.T) {
		t.Cleanup(func() { // before the check of scenario
			nodesKubectl(t, "wait", "--for=delete", "namespace/payments", "--timeout=120s")
			nodesKubectl(t, "apply", "-f", filepath.Join(root, "test", "e2e", "testdata", "nodes.yaml"))
		})
		p := startChaosctl(t, "run", nodesExp(t, "anywhere", 5*time.Minute, time.Minute))
		p.waitFor(t, "▶ Observing", 2*time.Minute)
		nodesKubectl(t, "delete", "namespace", "payments", "--wait=false")
		out, code := p.wait(t, 3*time.Minute)
		expect(t, out, code, 3, "Error")
		if !strings.Contains(out, "the target was deleted during the run: namespace payments was deleted") {
			t.Fatalf("the reason must be the missing target:\n%s", out)
		}
	})
}
