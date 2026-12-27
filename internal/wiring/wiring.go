// Package wiring builds the fault injectors and the metric source of one
// environment. It is the one place that knows every adapter: the CLI and the
// agent both start here, and the runner only ever sees the interfaces.
package wiring

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"k8s.io/client-go/dynamic"
	k8s "k8s.io/client-go/kubernetes"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/chaosmesh"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/docker"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/kubernetes"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/toxiproxy"
	"github.com/Mostafaa021/chaos-service/internal/plugins/load/k6"
	"github.com/Mostafaa021/chaos-service/internal/plugins/metrics/prometheus"
	"github.com/Mostafaa021/chaos-service/internal/safety"
)

// Registry wires every injector for one environment. Clients connect
// lazily, so a toxiproxy experiment never needs a kubeconfig or Docker.
// maxRun is guardrails.maxDuration: faults that can end by themselves do so
// some time after it. With 0 they can be undone, but not injected.
func Registry(env safety.Environment, kubeContext string, maxRun time.Duration) *plugins.Registry {
	var (
		dockerOnce sync.Once
		dockerAPI  docker.API
		dockerErr  error
		kubeMu     sync.Mutex
		kubeClient k8s.Interface
		dynOnce    sync.Once
		dynClient  dynamic.Interface
		dynErr     error
	)
	dockerFn := func() (docker.API, error) {
		dockerOnce.Do(func() { dockerAPI, dockerErr = docker.NewEngine(env.Docker.Host) })
		return dockerAPI, dockerErr
	}
	kubeFn := func() (k8s.Interface, error) {
		kubeMu.Lock()
		defer kubeMu.Unlock()
		if kubeClient != nil {
			return kubeClient, nil
		}
		// A failure is not kept: a recovery asks again until the cluster answers.
		c, err := kubernetes.NewClient(env.Kubernetes.Kubeconfig, kubeContext, env.Kubernetes.Contexts)
		if err != nil {
			return nil, err
		}
		if err := inCluster(c, env.Kubernetes.ClusterID, kubeContext); err != nil {
			return nil, err
		}
		kubeClient = c
		return c, nil
	}
	chaosFn := func() (k8s.Interface, dynamic.Interface, error) {
		c, err := kubeFn()
		if err != nil {
			return nil, nil, err
		}
		dynOnce.Do(func() {
			rc, err := kubernetes.RestConfig(env.Kubernetes.Kubeconfig, kubeContext, env.Kubernetes.Contexts)
			if err != nil {
				dynErr = err
				return
			}
			dynClient, dynErr = dynamic.NewForConfig(rc)
		})
		return c, dynClient, dynErr
	}
	services := make([]chaosmesh.Service, 0, len(env.Kubernetes.Services))
	for _, s := range env.Kubernetes.Services {
		services = append(services, chaosmesh.Service(s))
	}
	return plugins.NewRegistry(slices.Concat(
		[]plugins.Injector{kubernetes.New(kubeFn), docker.New(dockerFn)},
		toxiproxy.New(env.Toxiproxy.URL, env.Toxiproxy.Proxies),
		chaosmesh.New(chaosFn, chaosmesh.Options{Services: services, MaxDuration: maxRun}),
	)...)
}

// inCluster refuses a cluster that the environment does not belong to. There, a
// fault would hit the wrong services, and an undo would find nothing to undo.
func inCluster(c k8s.Interface, want, kubeContext string) error {
	if want == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, err := kubernetes.ClusterID(ctx, c)
	if err == nil && got != want {
		err = fmt.Errorf("kube context %q is the cluster %s, but this environment belongs to the cluster %s (clusterId)", kubeContext, got, want)
	}
	return err
}

// ClusterID is the cluster that experiments of this environment would run in.
func ClusterID(ctx context.Context, env safety.Environment, kubeContext string) (string, error) {
	c, err := kubernetes.NewClient(env.Kubernetes.Kubeconfig, kubeContext, env.Kubernetes.Contexts)
	if err != nil {
		return "", err
	}
	return kubernetes.ClusterID(ctx, c)
}

// Load builds the traffic generator: the same one everywhere.
func Load() plugins.LoadGenerator { return k6.Generator{} }

// Metrics builds the metric source of one environment.
func Metrics(env safety.Environment) plugins.MetricSource {
	return prometheus.New(env.Prometheus.URL)
}
