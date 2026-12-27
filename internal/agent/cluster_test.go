package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/agent"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

const (
	staging = "11111111-1111-4111-8111-111111111111"
	perf    = "22222222-2222-4222-8222-222222222222"
)

// belongsTo says which cluster the environment of these tests belongs to, in the
// server's settings and in those of the agent.
func (w *world) belongsTo(server, agent string) {
	with := func(id string) *safety.Config {
		c := *w.cfg
		c.Environments = map[string]safety.Environment{}
		for name, e := range w.cfg.Environments {
			e.Kubernetes.ClusterID = id
			c.Environments[name] = e
		}
		return &c
	}
	w.svc.Config, w.cfg = with(server), with(agent)
}

func TestAnAgentWorksInTheClusterOfItsEnvironment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.belongsTo(staging, "")
	var asked atomic.Int32
	w.cluster = func() (string, error) {
		if asked.Add(1) < 3 {
			return "", errors.New("the cluster does not answer yet")
		}
		return staging, nil
	}
	w.agent("a1")
	w.want(w.finished(w.start("1s").RunID), runner.StatusPassed, "")
	if a, _ := w.store.ListAgents(context.Background()); len(a) != 1 {
		t.Errorf("agents shown to people: %+v", a)
	}
}

func TestAnAgentInTheWrongClusterStopsAndTouchesNothing(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct{ server, agent string }{
		"the server's settings know it": {staging, ""},
		"its own settings know it":      {"", staging},
		"both do":                       {staging, staging},
		"they don't agree":              {perf, staging},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.belongsTo(x.server, x.agent)
			w.cluster = func() (string, error) { return perf, nil }
			j := w.start("1s")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := w.newAgent("a1").Run(ctx)
			if err == nil || !strings.Contains(err.Error(), "runs in the cluster "+perf) || !strings.Contains(err.Error(), "belongs to the cluster "+staging) {
				t.Fatalf("err = %v", err)
			}
			if got, _ := w.store.GetJob(context.Background(), j.RunID); got.State != storage.JobPending {
				t.Errorf("the run is %s", got.State)
			}
			// A server that doesn't know the cluster can't know better.
			if a, _ := w.store.ListAgents(context.Background()); len(a) != 0 && x.server != "" {
				t.Errorf("people would think that an agent is there: %+v", a)
			}
			if _, injected := w.p.count(); injected != 0 {
				t.Error("it broke something in the wrong cluster")
			}
		})
	}
}

// during puts a server in front that doesn't know about clusters yet, as in the
// first moments of an update. After done, the agent talks to the real one.
func (w *world) during(a *agent.Agent) (done func()) {
	var over atomic.Bool
	real, _ := url.Parse(w.srv.URL)
	proxy := httputil.NewSingleHostReverseProxy(real)
	old := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/register" && !over.Load() {
			set := w.svc.Settings("mesh")
			set.Cluster = ""
			_ = json.NewEncoder(rw).Encode(set)
			return
		}
		proxy.ServeHTTP(rw, r)
	}))
	w.t.Cleanup(old.Close)
	a.Server = old.URL
	return func() { over.Store(true) }
}

func TestAnAgentThatMetTheOldServerFirstGetsWorkAfterTheUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.belongsTo(staging, "")
	w.cluster = func() (string, error) { return staging, nil }
	a := w.newAgent("a1")
	done := w.during(a)
	ctx, cancel := context.WithCancel(context.Background())
	end := make(chan error)
	go func() { end <- a.Run(ctx) }()
	id := w.start("1s").RunID
	time.Sleep(200 * time.Millisecond)
	if s := w.job(id).State; s != storage.JobPending {
		t.Fatalf("the run is %s: nobody has said yet where the agent runs", s)
	}
	done()
	w.want(w.finished(id), runner.StatusPassed, "")
	cancel()
	if err := <-end; err != nil {
		t.Error(err)
	}
}

func TestAnAgentStopsWhenAnUpdateShowsThatItIsInTheWrongCluster(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.belongsTo(staging, "")
	w.cluster = func() (string, error) { return perf, nil }
	a := w.newAgent("a1")
	done := w.during(a)
	end := make(chan error, 1)
	go func() { end <- a.Run(context.Background()) }()
	time.Sleep(100 * time.Millisecond)
	done()
	select {
	case err := <-end:
		if err == nil || !strings.Contains(err.Error(), "belongs to the cluster "+staging) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it goes on")
	}
}

// An agent of an older version doesn't check by itself.
func TestTheServerGivesWorkOnlyToTheRightCluster(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.belongsTo(staging, "")
	w.start("1s")
	for body, want := range map[string]int{
		`{"name":"old","version":"1"}`:                            200, // it learns that it has to say where it runs
		`{"name":"wrong","version":"1","cluster":"` + perf + `"}`: 403,
	} {
		if got := w.post(token, "/agent/register", []byte(body)); got != want {
			t.Errorf("register %s = %d, want %d", body, got, want)
		}
	}
	if a, _ := w.store.ListAgents(context.Background()); len(a) != 0 {
		t.Errorf("connected: %+v", a)
	}
	for _, body := range []string{`{"name":"old","kind":"run"}`, `{"name":"wrong","kind":"run","cluster":"` + perf + `"}`} {
		if got := w.post(token, "/agent/claim", []byte(body)); got != 403 {
			t.Errorf("claim %s = %d, want 403", body, got)
		}
	}
	if got := w.post(token, "/agent/claim", []byte(`{"name":"right","kind":"run","cluster":"`+staging+`"}`)); got != 200 {
		t.Errorf("claim from the right cluster = %d", got)
	}
}
