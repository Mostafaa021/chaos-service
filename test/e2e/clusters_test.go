//go:build e2e

package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// Two clusters (design §23): the whole tool in the first, only agents in the
// second, which is made for this test and thrown away. The agents come in through
// https, as in a real network. Part of TestDeployment.

const (
	perfName  = "chaos-e2e-2" // the second cluster
	perfNode  = perfName + "-control-plane"
	gatewayNS = "chaos-e2e-ingress"
	gateway   = "https://" + kindNode + ":30443" // both nodes are in the Docker network "kind"
)

// clusters is what the scenarios need to know about the two.
type clusters struct {
	kubeconfig string // of the second one. Never the user's file: kind would switch the current context
	first, id  string // their IDs
	values     string // the settings that both installations get
	token      string // of the environment perf
	cert, key  string // of the way in
}

func (c *clusters) kubectl(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("kubectl", append([]string{"--kubeconfig", c.kubeconfig}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("second cluster: kubectl %v: %v\n%s", args, err, b)
	}
	return string(b)
}

func (c *clusters) apply(t *testing.T, objects ...map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": objects})
	cmd := exec.Command("kubectl", "--kubeconfig", c.kubeconfig, "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(string(b))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("second cluster: apply: %v\n%s", err, out)
	}
}

// pods are the IDs of the payment-service pods that run in the second cluster.
func (c *clusters) pods(t *testing.T) (ids []string) {
	t.Helper()
	s := c.kubectl(t, "-n", "payments", "get", "pods", "-l", "app=payment-service", "-o",
		`jsonpath={range .items[*]}{.metadata.uid} {.status.containerStatuses[0].ready} {.metadata.deletionTimestamp}{"\n"}{end}`)
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[1] == "true" {
			ids = append(ids, f[0])
		}
	}
	slices.Sort(ids)
	return ids
}

func (c *clusters) agents(t *testing.T) []string {
	t.Helper()
	return strings.Fields(c.kubectl(t, "-n", deployNS, "get", "pods", "-l", "app.kubernetes.io/component=agent", "-o", "jsonpath={.items[*].metadata.name}"))
}

func (c *clusters) agentLog(t *testing.T) string {
	t.Helper()
	return c.kubectl(t, "-n", deployNS, "logs", "-l", "app.kubernetes.io/component=agent", "--tail", "200", "--prefix")
}

// healthy: every pod is there and Prometheus sees normal traffic.
func (c *clusters) healthy(t *testing.T) {
	t.Helper()
	waitUntil(t, 3*time.Minute, "the second cluster works normally", func() bool {
		out, err := exec.Command("docker", "exec", perfNode, "curl", "-sf", "-m", "5", "-G", "http://localhost:30090/api/v1/query",
			"--data-urlencode", `query=sum(rate(demo_http_requests_total{service="payment-service"}[30s]))`).Output()
		if err != nil {
			return false
		}
		s := vector(t, strings.NewReader(string(out)))
		return len(s) == 1 && s[0].Value > 15 && len(c.pods(t)) == 3
	})
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// startClusters makes the second cluster and the settings for both.
func startClusters(t *testing.T) *clusters {
	t.Helper()
	dir := t.TempDir()
	c := &clusters{kubeconfig: filepath.Join(dir, "kubeconfig"), values: filepath.Join(dir, "clusters.yaml"), token: newToken()}
	remove := func() {
		_ = exec.Command("kind", "delete", "cluster", "--name", perfName, "--kubeconfig", c.kubeconfig).Run()
		kubectl(t, "delete", "namespace", gatewayNS, "--ignore-not-found", "--timeout=120s")
	}
	remove() // left over from an interrupted run
	t.Cleanup(remove)

	// The same Kubernetes as the first cluster, whose image is already here.
	image := strings.TrimSpace(dockerCmd(t, "inspect", "-f", "{{.Config.Image}}", kindNode))
	must(sh(root, "kind", "create", "cluster", "--name", perfName, "--image", image, "--kubeconfig", c.kubeconfig, "--wait", "3m"))
	must(sh(root, "kind", "load", "docker-image", "--name", perfName, "chaos-service/chaosctl:latest", "chaos-mesh/svc-go:latest"))
	giveNode(t, kindNode, "nginxinc/nginx-unprivileged:stable-alpine")
	giveNode(t, perfNode, "prom/prometheus:v3.5.0")
	for _, f := range []string{"prometheus.yaml", "demo.yaml"} {
		c.kubectl(t, "apply", "-f", filepath.Join(root, "examples", "kubernetes", f))
	}
	uid := []string{"get", "namespace", "kube-system", "-o", "jsonpath={.metadata.uid}"} // as deploy/README.md says
	c.first, c.id = strings.TrimSpace(kubectl(t, uid...)), strings.TrimSpace(c.kubectl(t, uid...))
	if c.first == "" || c.id == "" || c.first == c.id {
		t.Fatalf("the clusters are %q and %q", c.first, c.id)
	}
	c.settings(t)
	c.certificate(t)
	c.kubectl(t, "create", "namespace", deployNS)
	c.apply(t, map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]string{"name": "company-ca", "namespace": deployNS},
		"data": map[string]string{"ca.crt": c.cert}})
	patch, _ := json.Marshal(map[string]any{"stringData": map[string]string{"CHAOS_AGENT_TOKEN_PERF": c.token}})
	kubectl(t, "-n", deployNS, "patch", "secret", "chaos", "-p", string(patch))
	return c
}

// giveNode loads a public image. "kind load" fails with these: it wants every
// platform, and Docker only has the one of this computer.
func giveNode(t *testing.T, node, image string) {
	t.Helper()
	from := exec.Command("docker", "save", "--platform", "linux/amd64", image)
	to := exec.Command("docker", "exec", "-i", node, "ctr", "-n", "k8s.io", "images", "import", "-")
	pipe, err := from.StdoutPipe()
	must(err)
	to.Stdin = pipe
	must(from.Start())
	if out, err := to.CombinedOutput(); err != nil {
		t.Fatalf("import %s: %v\n%s", image, err, out)
	}
	must(from.Wait())
}

// settings writes the file that both installations get: the environment perf, and
// which cluster each environment belongs to.
func (c *clusters) settings(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "examples", "kubernetes", "deploy", "values.yaml"))
	must(err)
	var v struct {
		Config struct{ Environments map[string]map[string]any }
	}
	must(yaml.Unmarshal(b, &v))
	perf := v.Config.Environments["cluster"]
	k := perf["kubernetes"].(map[string]any)
	k["clusterId"] = c.id
	k["services"] = []any{map[string]any{"name": "payment-service", "namespace": "payments", "selector": map[string]string{"app": "payment-service"}}}
	perf["agentTokenEnv"], perf["allowedFaults"] = "CHAOS_AGENT_TOKEN_PERF", []string{"kubernetes.pod-kill"}
	delete(perf, "load")
	b, err = yaml.Marshal(map[string]any{"config": map[string]any{"environments": map[string]any{
		"cluster": map[string]any{"kubernetes": map[string]any{"clusterId": c.first}}, "perf": perf}}})
	must(err)
	must(os.WriteFile(c.values, b, 0o600))
}

// certificate is from an authority that no computer knows, as in many companies.
func (c *clusters) certificate(t *testing.T) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	x := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "chaos e2e"}, DNSNames: []string{kindNode},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, x, x, &key.PublicKey, key)
	must(err)
	k, err := x509.MarshalECPrivateKey(key)
	must(err)
	c.cert = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	c.key = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: k}))
}

// installFirst brings the server the settings of both clusters.
func (c *clusters) installFirst(t *testing.T, open bool) {
	t.Helper()
	helm(t, "upgrade", "--install", "chaos", filepath.Join(root, "deploy", "helm", "chaos"), "--wait", "--timeout", "5m",
		"-f", filepath.Join(root, "examples", "kubernetes", "deploy", "values.yaml"), "-f", c.values,
		"--set", "publicUrl=,ingress.enabled=true,host="+deployHost+",images.tag=e2e-1,networkPolicy.ingressNamespace="+gatewayNS+fmt.Sprintf(",ingress.agents.enabled=%v", open))
	deployReady(t)
	c.gateway(t)
}

// installSecond installs only agents, with the given token.
func (c *clusters) installSecond(t *testing.T, token string) {
	t.Helper()
	if strings.Contains(c.kubectl(t, "-n", deployNS, "get", "deploy", "-o", "name"), "chaos-agent") {
		c.kubectl(t, "-n", deployNS, "scale", "deploy/chaos-agent", "--replicas=0")
		waitUntil(t, 2*time.Minute, "the agents before are gone", func() bool { return len(c.agents(t)) == 0 })
	}
	c.apply(t, map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]string{"name": "chaos", "namespace": deployNS},
		"stringData": map[string]string{"CHAOS_AGENT_TOKEN": token}})
	out, err := exec.Command("helm", "--kubeconfig", c.kubeconfig, "-n", deployNS, "upgrade", "--install", "chaos", filepath.Join(root, "deploy", "helm", "chaos"),
		"-f", filepath.Join(root, "examples", "kubernetes", "deploy", "values.yaml"), "-f", c.values,
		"--set", "images.tag=latest,agent.serverUrl="+gateway+",agent.caConfigMap=company-ca,agent.namespaces={payments}").CombinedOutput()
	if err != nil {
		t.Fatalf("install only agents: %v\n%s", err, out)
	}
}

// gateway stands in for the Ingress controller: it does what the Ingress objects of
// the chart say, and nothing else.
func (c *clusters) gateway(t *testing.T) {
	t.Helper()
	var in struct {
		Items []struct {
			Spec struct {
				Rules []struct {
					HTTP struct {
						Paths []struct {
							Path    string
							Backend struct{ Service struct{ Name string } }
						}
					}
				}
			}
		}
	}
	must(json.Unmarshal([]byte(kubectl(t, "-n", deployNS, "get", "ingress", "-o", "json")), &in))
	conf := "server {\n listen 8443 ssl;\n ssl_certificate /etc/nginx/conf.d/tls.crt;\n ssl_certificate_key /etc/nginx/conf.d/tls.key;\n client_max_body_size 32m;\n"
	for _, i := range in.Items {
		for _, p := range i.Spec.Rules[0].HTTP.Paths {
			port := strings.TrimSpace(kubectl(t, "-n", deployNS, "get", "service", p.Backend.Service.Name, "-o", "jsonpath={.spec.ports[0].port}"))
			conf += fmt.Sprintf(" location %s { proxy_pass http://%s.%s:%s; proxy_set_header Host $host; }\n", p.Path, p.Backend.Service.Name, deployNS, port)
		}
	}
	labels := map[string]string{"app": "gateway"}
	meta := map[string]string{"name": "gateway", "namespace": gatewayNS}
	b, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": []map[string]any{
		{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]string{"name": gatewayNS}},
		{"apiVersion": "v1", "kind": "ConfigMap", "metadata": meta, "data": map[string]string{"default.conf": conf + "}\n", "tls.crt": c.cert, "tls.key": c.key}},
		{"apiVersion": "v1", "kind": "Service", "metadata": meta, "spec": map[string]any{"type": "NodePort", "selector": labels,
			"ports": []map[string]any{{"port": 8443, "nodePort": 30443}}}},
		{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": meta, "spec": map[string]any{"replicas": 1,
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{"metadata": map[string]any{"labels": labels}, "spec": map[string]any{
				"volumes": []map[string]any{{"name": "conf", "configMap": map[string]string{"name": "gateway"}}},
				"containers": []map[string]any{{"name": "nginx", "image": "nginxinc/nginx-unprivileged:stable-alpine", "imagePullPolicy": "Never",
					"volumeMounts":   []map[string]any{{"name": "conf", "mountPath": "/etc/nginx/conf.d"}},
					"readinessProbe": map[string]any{"tcpSocket": map[string]int{"port": 8443}, "periodSeconds": 1}}}}}}}}})
	cmd := exec.Command("kubectl", "--context", kubeContext, "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(string(b))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gateway: %v\n%s", err, out)
	}
	kubectl(t, "-n", gatewayNS, "rollout", "restart", "deploy/gateway")
	kubectl(t, "-n", gatewayNS, "rollout", "status", "deploy/gateway", "--timeout=120s")
}

// ask sends a request from the second cluster to the way in.
func (c *clusters) ask(t *testing.T, path, token, body string) string {
	t.Helper()
	args := []string{"exec", perfNode, "curl", "-sk", "-m", "10", "-o", "/dev/null", "-w", "%{http_code}",
		"-H", "Authorization: Bearer " + token, "-H", "Content-Type: application/json"}
	if body != "" {
		args = append(args, "-d", body)
	}
	args = append(args, gateway+path)
	code := ""
	waitUntil(t, 30*time.Second, "the way in answers", func() bool { // just restarted: some seconds without an answer
		out, _ := exec.Command("docker", args...).Output()
		code = string(out)
		return code != "000"
	})
	return code
}

type environment struct {
	Name           string
	AgentConnected bool
	Agents         []agentShown
}

type agentShown struct {
	Name      string
	Connected bool
}

// environment is what the app shows about one.
func (p *person) environment(name string) environment {
	p.t.Helper()
	var all struct{ Environments []environment }
	if code := p.call("GET", "/api/environments", "", &all); code != http.StatusOK {
		p.t.Fatalf("environments: %d", code)
	}
	for _, e := range all.Environments {
		if e.Name == name {
			for i := range e.Agents { // "perf/POD"
				e.Agents[i].Name = strings.TrimPrefix(e.Agents[i].Name, name+"/")
			}
			return e
		}
	}
	p.t.Fatalf("no environment %s in %+v", name, all)
	return environment{}
}

// lost says how many of the pods before are gone.
func lost(before, after []string) (n int) {
	for _, id := range before {
		if !slices.Contains(after, id) {
			n++
		}
	}
	return n
}

func testClusters(t *testing.T) {
	var c *clusters // made by the first scenario that needs it
	parent := t
	twoClusters := func(name string, fn func(t *testing.T, e *person)) {
		deployScenario(t, name, func(t *testing.T) {
			if c == nil {
				c = startClusters(parent)
			}
			t.Cleanup(func() {
				if t.Failed() {
					t.Log(c.kubectl(t, "get", "pods", "-A"))
					t.Log(c.agentLog(t))
				}
			})
			c.installFirst(t, true)
			c.healthy(t)
			fn(t, signIn(t, "emil"))
			c.healthy(t)
		})
	}
	first := func(t *testing.T) (ids []string) {
		t.Helper()
		for _, p := range podsOf(t, "payment-service") {
			ids = append(ids, p.UID)
		}
		return ids
	}
	perfRun := func(e *person, change ...string) run {
		return e.start(e.experiment(clusterExp("payment-pod-kill.yaml"), append(change, "environment: cluster", "environment: perf")...))
	}
	connected := func(t *testing.T, e *person) {
		t.Helper()
		waitUntil(t, 2*time.Minute, "the agents of the second cluster are connected", func() bool {
			n := 0
			for _, a := range e.environment("perf").Agents {
				if a.Connected && slices.Contains(c.agents(t), a.Name) {
					n++
				}
			}
			return n == 2
		})
	}

	twoClusters("D09 a second cluster with agents only: one run in each at the same time, through https → both Passed, each lost one pod of its own", func(t *testing.T, e *person) {
		c.installFirst(t, false)
		if got := c.ask(t, "/agent/register", c.token, `{"name":"x","version":"1"}`); got != "404" {
			t.Errorf("before the way in is open: %s, want 404", got)
		}
		c.installFirst(t, true)
		for what, x := range map[string]struct{ path, token, body, want string }{
			"no token":                         {"/agent/register", "", `{"name":"x","version":"1"}`, "401"},
			"the right token, a wrong cluster": {"/agent/register", c.token, `{"name":"x","version":"1","cluster":"` + c.first + `"}`, "403"},
			"an agent that doesn't say where":  {"/agent/claim", c.token, `{"name":"x","kind":"run"}`, "403"},
			"the people's part, as an agent":   {"/api/environments", c.token, ``, "401"},
		} {
			if got := c.ask(t, x.path, x.token, x.body); got != x.want {
				t.Errorf("%s: %s, want %s", what, got, x.want)
			}
		}
		c.installSecond(t, c.token)
		connected(t, e)
		if left := c.kubectl(t, "-n", deployNS, "get", "deploy,svc,ingress", "-o", "name"); strings.TrimSpace(left) != "deployment.apps/chaos-agent" {
			t.Errorf("in the second cluster: %s", left)
		}
		one, two := first(t), c.pods(t)
		a, b := e.start(e.experiment(clusterExp("payment-pod-kill.yaml"))), perfRun(e)
		e.until(b.RunID, "Observing")
		if s := e.get(a.RunID); s.Status != "Observing" {
			t.Errorf("the run in the first cluster is %s: they must not wait for each other", s.Status)
		}
		a, b = e.end(a.RunID, "Passed", 0, ""), e.end(b.RunID, "Passed", 0, "")
		if x, y := lost(one, first(t)), lost(two, c.pods(t)); x != 1 || y != 1 {
			t.Errorf("pods lost: %d in the first cluster, %d in the second, want 1 and 1", x, y)
		}
		if !slices.Contains(deployPods(t, "agent"), a.Owner) || !slices.Contains(c.agents(t), b.Owner) {
			t.Errorf("done by %s and %s", a.Owner, b.Owner)
		}
	})

	twoClusters("D10 agents installed with the token of the other cluster → they stop and say why, nothing is touched; with the right token the waiting run goes on", func(t *testing.T, e *person) {
		secret := kubectl(t, "-n", deployNS, "get", "secret", "chaos", "-o", `go-template={{.data.CHAOS_AGENT_TOKEN | base64decode}}`)
		c.installSecond(t, strings.TrimSpace(secret))
		one, two := first(t), c.pods(t)
		waitUntil(t, 2*time.Minute, "the agents say why they stop", func() bool {
			l := c.agentLog(t)
			return strings.Contains(l, "runs in the cluster "+c.id) && strings.Contains(l, "belongs to the cluster "+c.first)
		})
		r := perfRun(e)
		wrong := c.agents(t)
		time.Sleep(30 * time.Second)
		shown := e.environment("cluster").Agents
		if !slices.ContainsFunc(shown, func(a agentShown) bool { return slices.Contains(deployPods(t, "agent"), a.Name) }) {
			t.Errorf("the first cluster's own agents are missing: %+v", shown)
		}
		for _, a := range shown {
			if slices.Contains(wrong, a.Name) {
				t.Errorf("the app shows %s as an agent of the first cluster", a.Name)
			}
		}
		if s := e.get(r.RunID); s.State != "Pending" {
			t.Errorf("a run of the second cluster is %s without an agent there", s.State)
		}
		if x, y := lost(one, first(t)), lost(two, c.pods(t)); x != 0 || y != 0 {
			t.Errorf("pods lost: %d and %d", x, y)
		}
		c.installSecond(t, c.token)
		e.end(r.RunID, "Passed", 0, "")
	})

	twoClusters("D11 the way between the clusters is cut during a run → the agent ends it by itself; way back → Inconclusive, the next run Passed", func(t *testing.T, e *person) {
		c.installSecond(t, c.token)
		connected(t, e)
		r := perfRun(e, "duration: 30s", "duration: 5m") // longer than the agent goes on alone
		e.until(r.RunID, "Observing")
		kubectl(t, "-n", gatewayNS, "scale", "deploy/gateway", "--replicas=0")
		waitUntil(t, 90*time.Second, "the agent stops the run by itself", func() bool { return strings.Contains(c.agentLog(t), "lost contact with the server") })
		waitUntil(t, 90*time.Second, "the app says that no agent is connected there", func() bool { return !e.environment("perf").AgentConnected })
		if !e.environment("cluster").AgentConnected {
			t.Error("the first cluster has nothing to do with it")
		}
		kubectl(t, "-n", gatewayNS, "scale", "deploy/gateway", "--replicas=1")
		e.end(r.RunID, "Inconclusive", 2, "")
		connected(t, e)
		c.healthy(t)
		e.end(perfRun(e).RunID, "Passed", 0, "")
	})
}
