package wiring_test

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
)

type deployment struct {
	image    string
	copies   int
	env      map[string]string
	optedIn  bool
	memLimit string
	labels   map[string]string
}

// clusterMesh reads examples/kubernetes/mesh as "namespace/name" → deployment.
func clusterMesh(t *testing.T) map[string]deployment {
	t.Helper()
	optedIn, out := map[string]bool{}, map[string]deployment{}
	files, err := filepath.Glob("../../examples/kubernetes/mesh/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatal("no manifests", err)
	}
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for d := yaml.NewDecoder(f); ; {
			var o struct {
				Kind     string
				Metadata struct {
					Name, Namespace string
					Labels          map[string]string
				}
				Spec struct {
					Replicas int
					Template struct {
						Metadata struct{ Labels map[string]string }
						Spec     struct {
							Containers []struct {
								Image     string
								Env       []struct{ Name, Value string }
								Resources struct{ Limits struct{ Memory string } }
							}
						}
					}
				}
			}
			if err := d.Decode(&o); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			switch o.Kind {
			case "Namespace":
				optedIn[o.Metadata.Name] = o.Metadata.Labels[plugins.OptInLabel] == "true"
			case "Deployment":
				c := o.Spec.Template.Spec.Containers[0]
				env := map[string]string{}
				for _, e := range c.Env {
					env[e.Name] = e.Value
				}
				out[o.Metadata.Namespace+"/"+o.Metadata.Name] = deployment{image: c.Image, copies: o.Spec.Replicas, env: env,
					memLimit: c.Resources.Limits.Memory, labels: o.Spec.Template.Metadata.Labels}
			}
		}
	}
	for k, d := range out {
		ns, _, _ := strings.Cut(k, "/")
		d.optedIn = optedIn[ns]
		out[k] = d
	}
	return out
}

var hostRe = regexp.MustCompile(`@([a-z-]+)(\.mesh)?:(\d+)`)

// The same 10 services run in Docker and in the local cluster. What is broken in
// one must mean the same in the other, so only the known differences may exist.
func TestClusterMeshMatchesTheDockerMesh(t *testing.T) {
	var docker struct {
		Services map[string]struct {
			Image       string
			Labels      map[string]string
			Environment map[string]string
			Deploy      struct{ Replicas int }
		}
	}
	read := func(name string, into any, decode func([]byte, any) error) {
		b, err := os.ReadFile("../../examples/mesh/" + name)
		if err == nil {
			err = decode(b, into)
		}
		if err != nil {
			t.Fatal(name, err)
		}
	}
	read("docker-compose.yml", &docker, yaml.Unmarshal)
	var proxies []struct{ Listen, Upstream string }
	read("toxiproxy.json", &proxies, json.Unmarshal)
	behind := map[string]string{} // Toxiproxy's port → the service behind it
	for _, p := range proxies {
		behind[p.Listen[strings.LastIndex(p.Listen, ":")+1:]] = p.Upstream
	}

	cluster := clusterMesh(t)
	delete(docker.Services, "toxiproxy") // the cluster has Chaos Mesh instead
	delete(docker.Services, "prometheus")
	if len(cluster) != len(docker.Services) || len(cluster) < 11 {
		t.Errorf("%d deployments in the cluster, %d services in Docker", len(cluster), len(docker.Services))
	}
	for name, want := range docker.Services {
		ns := "mesh"
		if want.Labels[plugins.OptInLabel] != "true" {
			ns = "mesh-edge"
		}
		got, ok := cluster[ns+"/"+name]
		if !ok {
			t.Errorf("%s is not in namespace %s", name, ns)
			continue
		}
		if got.optedIn != (ns == "mesh") {
			t.Errorf("%s: opted in = %v", name, got.optedIn)
		}
		if got.image != want.Image {
			t.Errorf("%s: image %s, in Docker %s", name, got.image, want.Image)
		}
		if got.memLimit == "" {
			t.Errorf("%s has no memory limit", name)
		}
		// chaosctl never hits the last healthy copy: a target needs two.
		copies := max(want.Deploy.Replicas, 1)
		if ns == "mesh" {
			copies = max(copies, 2)
		}
		if got.copies != copies {
			t.Errorf("%s: %d copies, want %d", name, got.copies, copies)
		}
		// Calls go to the service itself, not to its port of Toxiproxy.
		inDocker, inCluster := maps.Clone(want.Environment), maps.Clone(got.env)
		if d := inDocker["DOWNSTREAMS"]; d != "" {
			inDocker["DOWNSTREAMS"] = hostRe.ReplaceAllStringFunc(d, func(s string) string { return "@" + behind[s[strings.LastIndex(s, ":")+1:]] })
			inCluster["DOWNSTREAMS"] = hostRe.ReplaceAllString(inCluster["DOWNSTREAMS"], "@$1:$3")
		}
		if !maps.Equal(inDocker, inCluster) {
			t.Errorf("%s: settings %v, in Docker %v", name, inCluster, inDocker)
		}
	}

	// Testers can pick exactly the ones that may be hit.
	c, err := safety.LoadConfig("../../examples/server/chaosctl.cluster.yaml")
	if err != nil {
		t.Fatal(err)
	}
	listed := 0
	for _, s := range c.Environments["cluster"].Kubernetes.Services {
		if s.Namespace == "mesh" {
			listed++
			if d, ok := cluster["mesh/"+s.Name]; !ok || !maps.Equal(d.labels, s.Selector) {
				t.Errorf("kubernetes.services: %s doesn't select its pods", s.Name)
			}
		} else if _, ok := cluster[s.Namespace+"/"+s.Name]; ok {
			t.Errorf("kubernetes.services lists %s/%s", s.Namespace, s.Name)
		}
	}
	if listed != 9 {
		t.Errorf("testers can pick %d of the 9 services", listed)
	}
}
