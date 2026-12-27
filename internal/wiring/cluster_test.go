package wiring

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
)

const (
	staging = "11111111-1111-4111-8111-111111111111"
	perf    = "22222222-2222-4222-8222-222222222222"
)

// cluster is a Kubernetes API that only knows its own ID. It answers the first
// calls with an error.
type cluster struct {
	mu    sync.Mutex
	bad   int
	paths []string
}

func (c *cluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paths = append(c.paths, r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case len(c.paths) <= c.bad:
		w.WriteHeader(http.StatusInternalServerError)
	case r.URL.Path == "/api/v1/namespaces/kube-system":
		fmt.Fprintf(w, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"kube-system","uid":%q}}`, perf)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
	}
}

// environment is one whose only context leads to c.
func (c *cluster) environment(t *testing.T, clusterID string) safety.Environment {
	t.Helper()
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	f := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(f, []byte(`apiVersion: v1
kind: Config
clusters: [{ name: in-cluster, cluster: { server: "`+srv.URL+`" } }]
contexts: [{ name: in-cluster, context: { cluster: in-cluster, user: "" } }]
current-context: in-cluster
`), 0o600); err != nil {
		t.Fatal(err)
	}
	return safety.Environment{Kubernetes: safety.KubernetesConfig{Kubeconfig: f, Contexts: []string{"in-cluster"}, ClusterID: clusterID}}
}

var shop = experiment.Target{Kind: "kubernetes", Namespace: "shop", Selector: map[string]string{"app": "orders"}}

func injector(t *testing.T, env safety.Environment, fault string) plugins.Injector {
	t.Helper()
	inj, err := Registry(env, "in-cluster", 0).Get(fault)
	if err != nil {
		t.Fatal(err)
	}
	return inj
}

func TestNoFaultReachesAClusterOfAnotherEnvironment(t *testing.T) {
	for _, fault := range []string{"kubernetes.pod-kill", "chaosmesh.network-delay"} {
		c := &cluster{}
		inj := injector(t, c.environment(t, staging), fault)
		if _, err := inj.Resolve(context.Background(), shop, nil); err == nil || !strings.Contains(err.Error(), staging) || !strings.Contains(err.Error(), perf) {
			t.Errorf("%s: err = %v", fault, err)
		}
		// "Nothing left" from the wrong cluster would close a run whose fault is still active.
		if _, err := inj.Sweep(context.Background(), "r1"); err == nil && fault != "kubernetes.pod-kill" { // a killed pod leaves nothing to sweep
			t.Errorf("%s: the sweep says that nothing is left", fault)
		}
		for _, p := range c.paths {
			if p != "/api/v1/namespaces/kube-system" {
				t.Errorf("%s: asked the wrong cluster for %s", fault, p)
			}
		}
	}
}

func TestTheRightClusterIsUsedAlsoAfterItDidNotAnswer(t *testing.T) {
	c := &cluster{bad: 1}
	inj := injector(t, c.environment(t, perf), "kubernetes.pod-kill")
	if _, err := inj.Resolve(context.Background(), shop, nil); err == nil {
		t.Fatal("nobody knows yet which cluster this is")
	}
	if _, err := inj.Resolve(context.Background(), shop, nil); err != nil && strings.Contains(err.Error(), "its ID") {
		t.Fatalf("a second try must ask again: %v", err)
	}
	if last := c.paths[len(c.paths)-1]; last == "/api/v1/namespaces/kube-system" {
		t.Errorf("it never got further than %s", last)
	}
}

func TestWithoutAnIDTheNameOfTheContextDecidesAsBefore(t *testing.T) {
	c := &cluster{}
	_, _ = injector(t, c.environment(t, ""), "kubernetes.pod-kill").Resolve(context.Background(), shop, nil)
	if len(c.paths) == 0 || c.paths[0] == "/api/v1/namespaces/kube-system" {
		t.Errorf("asked for %v", c.paths)
	}
}

func TestClusterIDIsThatOfTheContext(t *testing.T) {
	env := (&cluster{}).environment(t, "")
	if id, err := ClusterID(context.Background(), env, "in-cluster"); err != nil || id != perf {
		t.Errorf("%q, %v", id, err)
	}
	if _, err := ClusterID(context.Background(), env, "prod"); err == nil {
		t.Error("a context that is not allowed must not even be asked")
	}
}
