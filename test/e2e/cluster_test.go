//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestCluster runs the Chaos Mesh faults (design §32.9) from the server through
// an agent to the local kind cluster. Every scenario measures the effect on the
// pods, because Chaos Mesh saying "injected" is no proof.
//
//	E2E_SUITE=cluster go test -tags e2e -timeout 60m -v ./test/e2e/
//
// The demo mesh must be stopped: together they made tests unreliable. Only the
// context kind-chaos is used, whatever the current one is.

const (
	kubeContext = "kind-chaos"
	kindNode    = "chaos-control-plane"
	chaosKinds  = "networkchaos.chaos-mesh.org,dnschaos.chaos-mesh.org,stresschaos.chaos-mesh.org"
)

func kubectl(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("kubectl", append([]string{"--context", kubeContext}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", args, err, b)
	}
	return string(b)
}

type kpod struct{ NS, App, Name, IP, UID string }

// namespaceOf: the small demo is in payments, the 10 services are in mesh.
func namespaceOf(app string) string {
	if stacks[app] != "" {
		return "mesh"
	}
	return "payments"
}

// clusterQuery asks the Prometheus inside the cluster, from the node: on Windows,
// WSL may listen on its published port too.
func clusterQuery(t *testing.T, q string) []sample {
	t.Helper()
	out, err := onNode("curl", "-sf", "-m", "5", "-G", "http://localhost:30090/api/v1/query", "--data-urlencode", "query="+q)
	if err != nil {
		return nil // it may be starting: whoever asks, waits
	}
	return vector(t, strings.NewReader(out))
}

// value is the only number a query gives; false if there is none (yet).
func value(t *testing.T, q string) (float64, bool) {
	t.Helper()
	s := clusterQuery(t, q)
	if len(s) != 1 || math.IsNaN(s[0].Value) {
		return 0, false
	}
	return s[0].Value, true
}

func podsOf(t *testing.T, app string) (out []kpod) {
	t.Helper()
	ns := namespaceOf(app)
	s := kubectl(t, "-n", ns, "get", "pods", "-l", "app="+app, "--field-selector", "status.phase=Running",
		"-o", `jsonpath={range .items[*]}{.metadata.name} {.status.podIP} {.metadata.uid} {.metadata.deletionTimestamp}{"\n"}{end}`)
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) == 3 { // a fourth field: it is going away
			out = append(out, kpod{ns, app, f[0], f[1], f[2]})
		}
	}
	return out
}

// objects lists the Chaos Mesh objects of every namespace as "kind/name".
func objects(t *testing.T) []string {
	t.Helper()
	return strings.Fields(kubectl(t, "get", chaosKinds, "-A", "-o", `jsonpath={range .items[*]}{.kind}/{.metadata.name}{" "}{end}`))
}

func noObjects(t *testing.T) {
	t.Helper()
	if o := objects(t); len(o) != 0 {
		t.Fatalf("Chaos Mesh objects left: %v", o)
	}
}

// onNode runs a program on the kind node, from where every pod can be reached.
func onNode(args ...string) (string, error) {
	b, err := exec.Command("docker", append([]string{"exec", kindNode}, args...)...).CombinedOutput()
	return string(b), err
}

// slowCalls counts how many of n calls took longer than limit, or failed.
func slowCalls(t *testing.T, p kpod, n int, limit float64) int {
	t.Helper()
	// X-Hops: the service answers by itself, without calling others.
	args := []string{"curl", "-s", "-H", "Connection: close", "-H", "X-Hops: 5", "-Z", "--parallel-max", "5", "-m", "3", "-w", `%{http_code} %{time_total}\n`}
	for range n {
		args = append(args, "-o", "/dev/null", "http://"+p.IP+":8080/work")
	}
	out, _ := onNode(args...) // curl fails when one call fails: that is what we count
	fast := 0
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[0] == "200" {
			if s, err := strconv.ParseFloat(f[1], 64); err == nil && s <= limit {
				fast++
			}
		}
	}
	return n - fast
}

var servedRe = regexp.MustCompile(`demo_http_requests_total\{[^}]*\} (\S+)`)

// served is how many requests these pods answered so far.
func served(t *testing.T, pods ...kpod) float64 {
	t.Helper()
	sum := 0.0
	for _, p := range pods {
		out, err := onNode("curl", "-s", "-m", "5", "http://"+p.IP+":8080/metrics")
		if err != nil {
			t.Fatalf("metrics of %s: %v", p.Name, err)
		}
		for _, m := range servedRe.FindAllStringSubmatch(out, -1) {
			v, _ := strconv.ParseFloat(m[1], 64)
			sum += v
		}
	}
	return sum
}

// perSecond measures the traffic that reaches these pods.
func perSecond(t *testing.T, pods ...kpod) float64 {
	t.Helper()
	from, start := served(t, pods...), time.Now()
	time.Sleep(5 * time.Second)
	return (served(t, pods...) - from) / time.Since(start).Seconds()
}

// usage is the processor time (seconds) and memory (bytes) of a pod's container.
func usage(t *testing.T, p kpod) (cpu, memory float64) {
	t.Helper()
	// By ID: after a restart, the node still lists the pod's old container too.
	id := kubectl(t, "-n", p.NS, "get", "pod", p.Name, "-o", "jsonpath={.status.containerStatuses[0].containerID}")
	out, err := onNode("crictl", "stats", "--id", strings.TrimPrefix(strings.TrimSpace(id), "containerd://"), "-o", "json")
	var x struct {
		Stats []struct {
			CPU    struct{ UsageCoreNanoSeconds struct{ Value string } }
			Memory struct{ WorkingSetBytes struct{ Value string } }
		}
	}
	if err == nil {
		err = json.Unmarshal([]byte(out), &x)
	}
	if err != nil || len(x.Stats) != 1 {
		t.Fatalf("crictl stats %s: %v\n%s", p.Name, err, out)
	}
	cpu, _ = strconv.ParseFloat(x.Stats[0].CPU.UsageCoreNanoSeconds.Value, 64)
	memory, _ = strconv.ParseFloat(x.Stats[0].Memory.WorkingSetBytes.Value, 64)
	return cpu / 1e9, memory
}

// busy is how many processor cores a pod uses.
func busy(t *testing.T, p kpod) float64 {
	t.Helper()
	from, _ := usage(t, p)
	start := time.Now()
	time.Sleep(8 * time.Second)
	to, _ := usage(t, p)
	return (to - from) / time.Since(start).Seconds()
}

func assertClusterInvariants(t *testing.T) {
	t.Helper()
	noObjects(t)
	waitUntil(t, 90*time.Second, "every payment-service pod is ready and fast", func() bool {
		pods := podsOf(t, "payment-service")
		for _, p := range pods {
			if slowCalls(t, p, 5, 0.15) != 0 {
				return false
			}
		}
		return len(pods) == 3
	})
	waitUntil(t, time.Minute, "traffic is back", func() bool { return perSecond(t, podsOf(t, "payment-service")...) > 15 })
	// A new pod starts empty, so the health checks need a full window of normal traffic.
	waitUntil(t, 90*time.Second, "Prometheus sees normal traffic", func() bool {
		v, ok := value(t, `sum(rate(demo_http_requests_total{service="payment-service"}[30s]))`)
		return ok && v > 15
	})
	waitUntil(t, 90*time.Second, "the 10 services work, without errors", func() bool {
		ready := strings.Fields(kubectl(t, "-n", "mesh", "get", "deploy", "-o", "jsonpath={.items[*].status.readyReplicas}"))
		errs, ok := value(t, gatewayError)
		return strings.Join(ready, "") == strings.Repeat("2", 9) && ok && errs < 0.01
	})
	if out, _ := onNode("pgrep", "-fa", "stress-ng|memStress"); strings.TrimSpace(out) != "" {
		t.Fatalf("INVARIANT BROKEN: stress processes left:\n%s", out)
	}
}

func clusterExp(name string) string {
	return filepath.Join(root, "examples", "kubernetes", "experiments", name)
}

// startCluster puts the demo services of this version into the local cluster.
func startCluster(t *testing.T) {
	t.Helper()
	if storageKind != "cluster" {
		t.Skip("E2E_SUITE=cluster runs this")
	}
	mesh, err := engine.List(context.Background(), map[string]string{"com.docker.compose.project": project})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range mesh {
		if c.State == "running" {
			t.Fatal("stop the demo mesh first: docker compose -f examples/mesh/docker-compose.yml stop")
		}
	}
	k8s := filepath.Join(root, "examples", "kubernetes")
	// Until 2026-12-23 Prometheus ran in payments, on the port it still has.
	kubectl(t, "-n", "payments", "delete", "deploy/prometheus", "svc/prometheus", "cm/prometheus", "--ignore-not-found")
	for _, f := range []string{"prometheus.yaml", "demo.yaml", "rbac.yaml", "mesh"} { // in this order: mesh needs the namespace of the first
		kubectl(t, "apply", "-f", filepath.Join(k8s, f))
	}
	for _, ns := range []string{"payments", "mesh-edge", "mesh"} {
		kubectl(t, "-n", ns, "rollout", "status", "deploy", "--timeout=180s") // not "wait": old pods count as available
	}
}

func TestCluster(t *testing.T) {
	startCluster(t)
	must(sh(root, "node", filepath.Join("scripts", "cluster-agent.mjs")))
	serverFiles = append(serverFiles, "docker-compose.cluster.yml")
	agentNames = []string{"cluster-agent"}
	startServer(t, "--scale", "cluster-agent=2", "web", "cluster-agent")
	assertClusterInvariants(t)

	apps := []string{"payment-service", "loadgen"}
	for s := range stacks {
		apps = append(apps, s)
	}
	// started runs an experiment until its fault is active, and says on which pod.
	started := func(t *testing.T, e *person, file string, change ...string) (run, kpod, []kpod) {
		t.Helper()
		r := e.until(e.start(e.experiment(clusterExp(file), change...)).RunID, "Observing")
		var hit kpod
		var others []kpod
		// The object names its pod.
		pod := strings.TrimSpace(kubectl(t, "get", "-A", chaosKinds, "-l", "chaos.company/run-id="+r.RunID, "-o", "jsonpath={.items[*].spec.selector.pods.*[*]}"))
		for _, app := range apps {
			pods := podsOf(t, app)
			if i := slices.IndexFunc(pods, func(p kpod) bool { return p.Name == pod }); i >= 0 {
				hit = pods[i] // before Delete, which moves the others up
				others = slices.Delete(pods, i, i+1)
				break
			}
		}
		if hit.Name == "" {
			t.Fatalf("exactly one pod must be hit, got %q", pod)
		}
		return r, hit, others
	}

	serverScenario(t, "C01 lost packets on one pod: slow there, not elsewhere → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "network-loss.yaml")
		if n := slowCalls(t, hit, 20, 0.15); n < 5 {
			t.Fatalf("only %d of 20 calls were slow with 40 %% loss", n)
		}
		if n := slowCalls(t, others[0], 20, 0.15); n != 0 {
			t.Fatalf("%d slow calls to a pod that was not chosen", n)
		}
		e.end(r.RunID, "Passed", 0, "")
		noObjects(t)
		if n := slowCalls(t, hit, 20, 0.15); n != 0 {
			t.Fatalf("%d slow calls after the run", n)
		}
	})

	serverScenario(t, "C02 slow network on one pod → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "network-delay.yaml")
		if n := slowCalls(t, hit, 10, 0.45); n != 10 {
			t.Fatalf("%d of 10 calls took 2 × 300 ms", n)
		}
		if n := slowCalls(t, others[0], 10, 0.15); n != 0 {
			t.Fatalf("%d slow calls to a pod that was not chosen", n)
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "C03 one pod cut off from loadgen, still reachable for others → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "network-partition.yaml")
		if v := perSecond(t, hit); v > 0.5 {
			t.Fatalf("still %.1f requests per second from loadgen", v)
		}
		if v := perSecond(t, others...); v < 5 {
			t.Fatalf("the other pods only get %.1f requests per second", v)
		}
		if n := slowCalls(t, hit, 5, 0.15); n != 0 {
			t.Fatalf("others must still reach the pod: %d of 5 calls failed", n)
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "C04 name lookup fails for one of two callers → its traffic stops, Failed by early stop", func(t *testing.T) {
		e := signIn(t, "emil")
		r, _, _ := started(t, e, "dns-error.yaml")
		if v := perSecond(t, podsOf(t, "payment-service")...); v < 7 || v > 13 {
			t.Fatalf("%.1f requests per second, want half of 20", v)
		}
		e.end(r.RunID, "Failed", 1, "abort rule")
		noObjects(t)
	})

	serverScenario(t, "C05 busy processor in one pod → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "cpu-stress.yaml")
		if v := busy(t, hit); v < 0.5 {
			t.Fatalf("%.2f cores used with one worker at 80 %%", v)
		}
		if v := busy(t, others[0]); v > 0.3 {
			t.Fatalf("%.2f cores used by a pod that was not chosen", v)
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "C06 memory used up in one pod, no process left behind → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "memory-stress.yaml")
		waitUntil(t, 25*time.Second, "80 MB more memory used", func() bool { _, m := usage(t, hit); return m > 80e6 })
		if _, m := usage(t, others[0]); m > 80e6 {
			t.Fatalf("%.0f MB used by a pod that was not chosen", m/1e6)
		}
		e.end(r.RunID, "Passed", 0, "")
		waitUntil(t, 30*time.Second, "the memory is free again", func() bool { _, m := usage(t, hit); return m < 60e6 })
	})

	serverScenario(t, "C07 far too much loss → Failed by early stop, rolled back", func(t *testing.T) {
		e := signIn(t, "emil")
		e.end(e.start(e.experiment(clusterExp("network-loss-heavy.yaml"))).RunID, "Failed", 1, "abort rule")
		noObjects(t)
	})

	serverScenario(t, "C08 dry run lists the pod and creates nothing", func(t *testing.T) {
		e := signIn(t, "emil")
		var x struct{ Document json.RawMessage }
		e.call("GET", "/api/experiments/"+e.experiment(clusterExp("network-loss.yaml")), "", &x)
		var r run
		if code := e.call("POST", "/api/experiments/dry-run", `{"document":`+string(x.Document)+`}`, &r); code != 202 {
			t.Fatalf("%d %s", code, r.Detail)
		}
		e.end(r.RunID, "DryRun", 0, "payments/payment-service-")
		noObjects(t)
	})

	serverScenario(t, "C09 abort → object gone, network normal", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, _ := started(t, e, "network-delay.yaml", "duration: 40s", "duration: 5m")
		e.call("POST", "/api/runs/"+r.RunID+"/abort", `{"reason":"enough"}`, nil)
		e.end(r.RunID, "Inconclusive", 2, "aborted by emil: enough")
		noObjects(t)
		if n := slowCalls(t, hit, 10, 0.15); n != 0 {
			t.Fatalf("%d slow calls after the abort", n)
		}
	})

	serverScenario(t, "C10 stop everything → object gone, network normal", func(t *testing.T) {
		e, a := signIn(t, "emil"), signIn(t, "anna")
		r, hit, _ := started(t, e, "network-delay.yaml", "duration: 40s", "duration: 5m")
		defer a.call("DELETE", "/api/killswitch", "", nil)
		e.call("POST", "/api/killswitch", `{"reason":"stop"}`, nil)
		e.end(r.RunID, "Inconclusive", 2, "kill switch pressed by emil")
		noObjects(t)
		if n := slowCalls(t, hit, 10, 0.15); n != 0 {
			t.Fatalf("%d slow calls after the kill switch", n)
		}
		if code := a.call("DELETE", "/api/killswitch", "", nil); code != 200 {
			t.Fatalf("reset = %d", code)
		}
	})

	serverScenario(t, "C11 agent killed mid-fault → the other agent removes it", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, _ := started(t, e, "network-delay.yaml", "duration: 40s", "duration: 5m")
		dockerCmd(t, "kill", r.Owner)
		defer dockerCmd(t, "start", r.Owner)
		if n := slowCalls(t, hit, 5, 0.45); n != 5 {
			t.Fatal("nobody undid it yet")
		}
		if got := e.end(r.RunID, "Inconclusive", 2, "rolled back by agent"); got.Owner == r.Owner {
			t.Fatal("the dead agent can't have recovered its own run")
		}
		noObjects(t)
	})

	serverScenario(t, "C12 no agent left → the fault has a time limit, and Chaos Mesh keeps it", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, _ := started(t, e, "network-delay.yaml", "duration: 40s", "duration: 5m")
		compose1(t, "kill", "cluster-agent")
		back := false
		defer func() {
			if !back {
				compose1(t, "start", "cluster-agent")
			}
		}()
		const key = `jsonpath={.items[0].spec.duration}`
		if d := kubectl(t, "-n", "payments", "get", "networkchaos.chaos-mesh.org", "-l", "chaos.company/run-id="+r.RunID, "-o", key); d != "15m0s" {
			t.Fatalf("time limit %q, want maxDuration + 5 minutes", d)
		}
		// The same object with a short limit, instead of 15 minutes of waiting.
		var list struct{ Items []map[string]any }
		must(json.Unmarshal([]byte(kubectl(t, "-n", "payments", "get", "networkchaos.chaos-mesh.org", "-l", "chaos.company/run-id="+r.RunID, "-o", "json")), &list))
		meta := list.Items[0]["metadata"].(map[string]any)
		name := meta["name"].(string)
		list.Items[0]["metadata"] = map[string]any{"name": name, "namespace": "payments", "labels": meta["labels"]}
		delete(list.Items[0], "status")
		list.Items[0]["spec"].(map[string]any)["duration"] = "20s"
		b, _ := json.Marshal(list.Items[0])
		kubectl(t, "-n", "payments", "delete", "networkchaos.chaos-mesh.org", name)
		c := exec.Command("kubectl", "--context", kubeContext, "create", "-f", "-")
		c.Stdin = strings.NewReader(string(b))
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		waitUntil(t, 15*time.Second, "the short copy is active", func() bool { return slowCalls(t, hit, 3, 0.45) == 3 })
		waitUntil(t, time.Minute, "Chaos Mesh ended it by itself", func() bool { return slowCalls(t, hit, 5, 0.15) == 0 })
		compose1(t, "start", "cluster-agent")
		back = true
		e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		noObjects(t)
	})

	serverScenario(t, "C13 pod replaced during the run → Inconclusive, not Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, _ := started(t, e, "network-delay.yaml", "duration: 40s", "duration: 5m")
		kubectl(t, "-n", "payments", "delete", "pod", hit.Name, "--wait=false")
		e.end(r.RunID, "Inconclusive", 2, hit.Name)
		noObjects(t)
	})

	serverScenario(t, "C25 a deploy during the run → ends at once, Inconclusive because of the deploy", func(t *testing.T) {
		e := signIn(t, "emil")
		r, _, _ := started(t, e, "network-delay.yaml", "duration: 40s", "duration: 5m")
		kubectl(t, "-n", "payments", "rollout", "restart", "deploy/payment-service")
		e.end(r.RunID, "Inconclusive", 2, "a deploy happened during the run (Deployment/payment-service is being rolled out)")
		noObjects(t)
		kubectl(t, "-n", "payments", "rollout", "status", "deploy/payment-service", "--timeout=180s")
	})

	// The agent loses its rights in the namespace before Chaos Mesh is done there.
	serverScenario(t, "C26 the namespace is deleted while the fault is active → Error, no fault and no lock left", func(t *testing.T) {
		const ns = "chaos-e2e-gone"
		clean := func() { kubectl(t, "delete", "namespace", ns, "--ignore-not-found", "--timeout=180s") }
		clean() // left over from an interrupted run
		t.Cleanup(clean)
		kubectl(t, "create", "namespace", ns)
		kubectl(t, "label", "namespace", ns, "chaos.company/enabled=true")
		kubectl(t, "annotate", "namespace", ns, "chaos-mesh.org/inject=enabled")
		kubectl(t, "-n", ns, "create", "rolebinding", "chaosctl-target", "--clusterrole=chaosctl-target", "--serviceaccount=payments:chaosctl")
		kubectl(t, "-n", ns, "create", "deployment", "payment-service", "--image=chaos-mesh/svc-go:latest", "--replicas=3")
		kubectl(t, "-n", ns, "patch", "deployment", "payment-service", "-p", `{"spec":{"template":{"spec":{"containers":[{"name":"svc-go","imagePullPolicy":"Never"}]}}}}`)
		kubectl(t, "-n", ns, "rollout", "status", "deploy/payment-service", "--timeout=60s")

		e := signIn(t, "emil")
		id := e.experiment(clusterExp("network-delay.yaml"), "namespace: payments", "namespace: "+ns, "duration: 40s", "duration: 5m")
		r := e.until(e.start(id).RunID, "Observing")
		if o := objects(t); len(o) != 1 {
			t.Fatalf("one fault must be active, got %v", o)
		}
		kubectl(t, "delete", "namespace", ns, "--wait=false")
		e.end(r.RunID, "Error", 3, "the target was deleted during the run: namespace "+ns+" was deleted")
		noObjects(t)
	})

	serverScenario(t, "C14 Chaos Mesh gone during the rollback → needs attention, retry cleans up", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, _ := started(t, e, "network-delay.yaml", "duration: 40s", "duration: 5m")
		scale := func(n string) {
			kubectl(t, "-n", "chaos-mesh", "scale", "deploy/chaos-controller-manager", "--replicas="+n)
			kubectl(t, "-n", "chaos-mesh", "rollout", "status", "deploy/chaos-controller-manager", "--timeout=120s")
		}
		scale("0")
		up := false
		defer func() {
			if !up {
				scale("1")
			}
		}()
		waitUntil(t, time.Minute, "the controller is gone", func() bool {
			return strings.TrimSpace(kubectl(t, "-n", "chaos-mesh", "get", "pods", "-l", "app.kubernetes.io/component=controller-manager", "-o", "name")) == ""
		})
		e.call("POST", "/api/runs/"+r.RunID+"/abort", `{"reason":"enough"}`, nil)
		e.end(r.RunID, "NeedsManualIntervention", 4, "")
		if got := e.get(r.RunID); !strings.Contains(strings.Join(got.ManualSteps, " "), "Do not remove the finalizer") {
			t.Fatalf("steps: %v", got.ManualSteps)
		}
		if n := slowCalls(t, hit, 5, 0.45); n != 5 {
			t.Fatal("the fault should still be there: that is why the run needs attention")
		}
		scale("1")
		up = true
		if code := e.call("POST", "/api/runs/"+r.RunID+"/retry-rollback", "", nil); code != 202 {
			t.Fatalf("retry = %d", code)
		}
		e.end(r.RunID, "Inconclusive", 2, "rolled back by agent")
		noObjects(t)
	})

	serverScenario(t, "C15 not opted in, not allowed here, no memory limit → refused, nothing created", func(t *testing.T) {
		e := signIn(t, "emil")
		e.end(e.start(e.experiment(clusterExp("network-loss.yaml"), "namespace: payments", "namespace: default")).RunID, "Rejected", 2, "TARGET_NOT_OPTED_IN")
		b, err := os.ReadFile(clusterExp("network-loss.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var p struct{ Code string }
		wrong := strings.Replace(string(b), "environment: cluster", "environment: mesh", 1)
		if code := e.call("POST", "/api/experiments", wrong, &p, "Content-Type", "application/yaml"); code != 403 || p.Code != "FAULT_NOT_ALLOWED" {
			t.Fatalf("Chaos Mesh fault in the Docker mesh: %d %+v", code, p)
		}
		kubectl(t, "-n", "payments", "create", "deployment", "no-limit", "--image=chaos-mesh/svc-go:latest")
		defer kubectl(t, "-n", "payments", "delete", "deployment", "no-limit")
		kubectl(t, "-n", "payments", "patch", "deployment", "no-limit", "-p", `{"spec":{"template":{"spec":{"containers":[{"name":"svc-go","imagePullPolicy":"Never"}]}}}}`)
		kubectl(t, "-n", "payments", "rollout", "status", "deploy/no-limit", "--timeout=60s")
		e.end(e.start(e.experiment(clusterExp("memory-stress.yaml"), "app: payment-service", "app: no-limit")).RunID, "Skipped", 2, "")
		noObjects(t)
	})

	serverScenario(t, "C16 packet loss from the browser", func(t *testing.T) {
		browserTests(t, "cluster.spec.ts")
		noObjects(t)
	})

	serverScenario(t, "C17 the 10 services in four technologies call each other; the gateway can't be hit", func(t *testing.T) {
		assertPolyglotMesh(t, clusterQuery)
		e := signIn(t, "emil")
		e.end(e.start(e.experiment(clusterExp("mesh-payments-delay.yaml"), "namespace: mesh", "namespace: mesh-edge", "app: payments", "app: gateway")).RunID,
			"Rejected", 2, "TARGET_NOT_OPTED_IN")
	})

	serverScenario(t, "C18 one slow payments copy → orders gets slow, shipping doesn't → Passed", func(t *testing.T) {
		const p99 = `histogram_quantile(0.99, sum by (le) (rate(demo_http_request_duration_seconds_bucket{service="%s"}[20s])))`
		slowest := func(service string) float64 { v, _ := value(t, strings.Replace(p99, "%s", service, 1)); return v }
		if v := slowest("orders"); v == 0 || v > 0.4 {
			t.Fatalf("slowest orders calls take %.2f s before the fault", v)
		}
		e := signIn(t, "emil")
		r, _, _ := started(t, e, "mesh-payments-delay.yaml")
		waitUntil(t, 35*time.Second, "orders is slow", func() bool { return slowest("orders") > 0.45 })
		if v := slowest("shipping"); v > 0.3 {
			t.Fatalf("shipping never calls payments, and takes %.2f s", v)
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "C19 Go: one pricing copy loses packets → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "mesh-pricing-loss.yaml")
		if n := slowCalls(t, hit, 60, 0.15); n < 4 {
			t.Fatalf("only %d of 60 calls were slow with 10 %% loss", n)
		}
		if n := slowCalls(t, others[0], 20, 0.15); n != 0 {
			t.Fatalf("%d slow calls to the copy that was not chosen", n)
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "C20 .NET: busy processor in one orders copy → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "mesh-orders-cpu.yaml")
		if v := busy(t, hit); v < 0.5 {
			t.Fatalf("%.2f cores used with one worker at 80 %%", v)
		}
		if v := busy(t, others[0]); v > 0.4 {
			t.Fatalf("%.2f cores used by the copy that was not chosen", v)
		}
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "C21 Java: memory used up in one inventory copy → Passed", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "mesh-inventory-memory.yaml")
		waitUntil(t, 25*time.Second, "80 MB more than the other copy", func() bool {
			_, m := usage(t, hit)
			_, normal := usage(t, others[0])
			return m > normal+80e6
		})
		e.end(r.RunID, "Passed", 0, "")
	})

	serverScenario(t, "C23 one slow payments copy while extra traffic arrives → counted by the gateway, Passed", func(t *testing.T) {
		const arriving = `sum(rate(demo_http_requests_total{service="gateway"}[10s]))`
		usual, _ := value(t, arriving)
		e := signIn(t, "emil")
		r, _, _ := started(t, e, "mesh-payments-delay.yaml", "  duration: ", "  load: { type: k6, params: { target: gateway, pattern: steady, rate: 60 } }\n  duration: ")
		waitUntil(t, 25*time.Second, "60 more requests per second arrive", func() bool { v, _ := value(t, arriving); return v > usual+50 && v < usual+70 })
		e.end(r.RunID, "Passed", 0, "")
		if tr := e.traffic(r.RunID); tr.Sent < 60*30 || tr.Dropped > tr.Sent/100 {
			t.Fatalf("report: %+v", tr)
		}
		waitUntil(t, 30*time.Second, "the extra traffic is gone", func() bool { v, _ := value(t, arriving); return v < usual+10 })
	})

	serverScenario(t, "C24 how much traffic the mesh in the cluster takes: stops at the step that breaks → Measured", func(t *testing.T) {
		const arriving = `sum(rate(demo_http_requests_total{service="gateway"}[10s]))`
		usual, _ := value(t, arriving)
		e := signIn(t, "emil")
		r := e.start(e.experiment(searchFile(t, "cluster", 40, 40, 80, 0)))
		e.end(r.RunID, "Measured", 0, "holds 40 extra requests/s, breaks at 80")
		if l := e.limit(r.RunID); l.Held != 40 || l.BrokeAt != 80 || l.Steps[0].Sent < 38 {
			t.Fatalf("%+v", l)
		}
		waitUntil(t, 30*time.Second, "the extra traffic is gone", func() bool { v, _ := value(t, arriving); return v < usual+10 })
	})

	serverScenario(t, "C22 Node.js: one catalog copy can't look up pricing → Failed by early stop", func(t *testing.T) {
		e := signIn(t, "emil")
		r, hit, others := started(t, e, "mesh-catalog-dns.yaml")
		failed := func(p kpod) float64 {
			v, _ := value(t, `sum(rate(demo_downstream_calls_total{downstream="pricing",outcome!="ok",pod="`+p.Name+`"}[10s]))`)
			return v
		}
		waitUntil(t, 20*time.Second, "its calls to pricing fail", func() bool { return failed(hit) > 0.5 })
		if v := failed(others[0]); v > 0 {
			t.Fatalf("%.1f failed calls per second from the copy that was not chosen", v)
		}
		e.end(r.RunID, "Failed", 1, "abort rule")
		noObjects(t)
	})
}
