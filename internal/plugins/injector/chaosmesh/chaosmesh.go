// Package chaosmesh applies network, DNS and stress faults to pods through
// Chaos Mesh (design §32.9). chaosctl picks the pods; Chaos Mesh only applies
// the fault and undoes it.
//
// One object per pod, named and labelled with the run ID, so rollback needs no
// undo data. Each carries a time limit: the fault ends even if nobody is left
// to delete it.
package chaosmesh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	k8s "k8s.io/client-go/kubernetes"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/kubernetes"
)

const (
	FaultNetworkLoss      = "chaosmesh.network-loss"
	FaultNetworkDelay     = "chaosmesh.network-delay"
	FaultNetworkPartition = "chaosmesh.network-partition"
	FaultDNSError         = "chaosmesh.dns-error"
	FaultCPUStress        = "chaosmesh.cpu-stress"
	FaultMemoryStress     = "chaosmesh.memory-stress"
)

// ttlMargin is added to the longest allowed run: enough for a normal rollback,
// so the time limit only matters when that never comes.
const ttlMargin = 5 * time.Minute

const poll = 250 * time.Millisecond

// Service is a name for a set of pods, from the environment's list.
type Service struct {
	Name, Namespace string
	Selector        map[string]string
}

// Clients connects to the cluster on first use.
type Clients func() (k8s.Interface, dynamic.Interface, error)

// Options are the parts of the config these faults need.
type Options struct {
	Services []Service
	// MaxDuration is the longest run allowed. Without it nothing is injected,
	// because the fault would have no time limit.
	MaxDuration time.Duration
}

// Fault is one of the faults above; they differ only in what they ask of
// Chaos Mesh.
type Fault struct {
	kind
	clients Clients
	o       Options
	goneIn  time.Duration // how long one attempt waits for an object to go

	mu   sync.Mutex
	seen map[string]bool // namespaces the run worked in, for Sweep
}

// kind describes one fault.
type kind struct {
	name, resource, object, description string
	params                              []plugins.ParamDoc
	// inContainer: the fault lives in the container, not in the pod's network,
	// so a restarted container is free of it.
	inContainer bool
	// spec validates the params and returns what the object asks for.
	spec func(f *Fault, params map[string]any) (map[string]any, error)
}

// New returns every fault of this package.
func New(clients Clients, o Options) []plugins.Injector {
	var out []plugins.Injector
	for _, k := range kinds {
		out = append(out, &Fault{kind: k, clients: clients, o: o, goneIn: 15 * time.Second, seen: map[string]bool{}})
	}
	return out
}

func (f *Fault) Info() plugins.Info {
	return plugins.Info{Name: f.name, TargetKind: "kubernetes", Description: f.description, UsesBlastRadius: true, Params: f.params}
}

func (f *Fault) ValidateParams(p map[string]any) error {
	if _, err := f.spec(f, p); err != nil {
		return fmt.Errorf("%s params: %w", f.name, err)
	}
	return nil
}

func (f *Fault) service(name string) (Service, error) {
	i := slices.IndexFunc(f.o.Services, func(s Service) bool { return s.Name == name })
	if i < 0 {
		have := make([]string, 0, len(f.o.Services))
		for _, s := range f.o.Services {
			have = append(have, s.Name)
		}
		return Service{}, fmt.Errorf("otherService %q is not in the environment's kubernetes.services (have: %s)", name, strings.Join(have, ", "))
	}
	return f.o.Services[i], nil
}

func (f *Fault) Resolve(ctx context.Context, t experiment.Target, params map[string]any) ([]plugins.Target, error) {
	c, _, err := f.clients()
	if err != nil {
		return nil, err
	}
	f.met(t.Namespace)
	ts, pods, err := kubernetes.ResolvePods(ctx, c, t)
	if err != nil {
		return nil, err
	}
	refuse, err := f.refusePartition(ctx, c, t, params)
	if err != nil {
		return nil, err
	}
	for i := range ts {
		if !ts[i].Eligible() {
			continue
		}
		ts[i].Meta["restarts"] = strconv.Itoa(restarts(&pods[i]))
		if refuse != "" {
			ts[i].OptedIn, ts[i].Reason = false, refuse
		} else if why := memoryTooTight(f.name, &pods[i], params); why != "" {
			ts[i].Ready, ts[i].Reason = false, why
		}
	}
	return ts, nil
}

func (f *Fault) WatchChanges(ctx context.Context, t experiment.Target, selected []plugins.Target) (func(context.Context) (plugins.Changes, error), error) {
	c, _, err := f.clients()
	if err != nil {
		return nil, err
	}
	return kubernetes.WatchChanges(ctx, c, t, selected)
}

// refusePartition: a partition also changes the network of the other service,
// so its owner must have opted in too.
func (f *Fault) refusePartition(ctx context.Context, c k8s.Interface, t experiment.Target, params map[string]any) (string, error) {
	if f.name != FaultNetworkPartition {
		return "", nil
	}
	name, _ := params["otherService"].(string)
	other, err := f.service(name)
	if err != nil {
		return "", err
	}
	if other.Namespace == t.Namespace && labels.Equals(other.Selector, t.Selector) {
		return "", fmt.Errorf("otherService %q is the target itself", name)
	}
	ns, err := c.CoreV1().Namespaces().Get(ctx, other.Namespace, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("get namespace %s: %w", other.Namespace, err)
	}
	if ns.Labels[plugins.OptInLabel] != "true" {
		return "namespace " + other.Namespace + " of " + name + " not labelled " + plugins.OptInLabel + "=true", nil
	}
	return "", nil
}

// memoryTooTight: without a limit the stress could use up the node's memory;
// with one that is too small it would only get the container killed. Chaos Mesh
// stresses the first container.
func memoryTooTight(fault string, p *corev1.Pod, params map[string]any) string {
	if fault != FaultMemoryStress || len(p.Spec.Containers) == 0 {
		return ""
	}
	v, err := decode[memoryParams](params)
	if err != nil {
		return err.Error()
	}
	limit := p.Spec.Containers[0].Resources.Limits.Memory().Value()
	switch {
	case limit == 0:
		return "container " + p.Spec.Containers[0].Name + " has no memory limit: the stress could take down the node"
	case int64(v.SizeMB)*1e6 >= limit:
		return fmt.Sprintf("container %s may use %d MB: %d MB more would only get it killed", p.Spec.Containers[0].Name, limit/1e6, v.SizeMB)
	}
	return ""
}

func restarts(p *corev1.Pod) int {
	n := 0
	for _, c := range p.Status.ContainerStatuses {
		n += int(c.RestartCount)
	}
	return n
}

func (f *Fault) gvr() schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "chaos-mesh.org", Version: "v1alpha1", Resource: f.resource}
}

// objectName is the same for every attempt of a run on a target.
func objectName(runID string, t plugins.Target) string {
	h := sha256.Sum256([]byte(t.ID))
	return "chaos-" + strings.ToLower(runID) + "-" + hex.EncodeToString(h[:4])
}

func (f *Fault) met(ns string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen[ns] = true
}

func (f *Fault) Inject(ctx context.Context, runID string, t plugins.Target, params map[string]any) (plugins.Undo, error) {
	if f.o.MaxDuration <= 0 {
		return nil, fmt.Errorf("%s needs guardrails.maxDuration: the fault would have no time limit", f.name)
	}
	spec, err := f.spec(f, params)
	if err != nil {
		return nil, err
	}
	c, d, err := f.clients()
	if err != nil {
		return nil, err
	}
	ns, pod := t.Meta["namespace"], t.Meta["pod"]
	f.met(ns)
	// Chaos Mesh finds the pod by name: make sure it is still the one chosen.
	if why, err := changed(ctx, c, t, false); err != nil {
		return nil, err
	} else if why != "" {
		return nil, errors.New(why)
	}
	spec["mode"] = "all"
	spec["selector"] = map[string]any{"namespaces": []any{ns}, "pods": map[string]any{ns: []any{pod}}}
	spec["duration"] = (f.o.MaxDuration + ttlMargin).String()
	name := objectName(runID, t)
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "chaos-mesh.org/v1alpha1", "kind": f.object,
		"metadata": map[string]any{"name": name, "namespace": ns, "labels": map[string]any{plugins.RunIDLabel: runID}},
		"spec":     spec,
	}}
	api := d.Resource(f.gvr()).Namespace(ns)
	if _, err := api.Create(ctx, o, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create %s %s/%s: %w", f.object, ns, name, err)
	}
	undo := plugins.Undo{"namespace": ns, "object": name}
	var got *unstructured.Unstructured // the last answer: the reason must not be "deadline exceeded"
	for {
		now, err := api.Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			got = now
			if condition(got, "AllInjected") {
				return undo, nil
			}
		}
		select {
		case <-ctx.Done():
			why := "no answer from its controller"
			if got == nil {
				why = err.Error()
			} else if m := lastMessage(got); m != "" {
				why = m
			} else if !condition(got, "Selected") {
				why = "it selected no pod: does namespace " + ns + " have the annotation chaos-mesh.org/inject=enabled?"
			}
			return undo, fmt.Errorf("Chaos Mesh did not apply %s to %s in time: %s", f.name, t.Name, why)
		case <-time.After(poll):
		}
	}
}

func condition(o *unstructured.Unstructured, typ string) bool {
	cs, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, c := range cs {
		if m, ok := c.(map[string]any); ok && m["type"] == typ {
			return m["status"] == "True"
		}
	}
	return false
}

// lastMessage is the newest error Chaos Mesh wrote for the pod.
func lastMessage(o *unstructured.Unstructured) string {
	msg := ""
	rs, _, _ := unstructured.NestedSlice(o.Object, "status", "experiment", "containerRecords")
	for _, r := range rs {
		m, _ := r.(map[string]any)
		evs, _, _ := unstructured.NestedSlice(m, "events")
		for _, e := range evs {
			if em, ok := e.(map[string]any); ok {
				if s, _ := em["message"].(string); s != "" {
					msg = s
				}
			}
		}
	}
	return msg
}

// changed says why the target is no longer the pod that was chosen ("" = it is).
func changed(ctx context.Context, c k8s.Interface, t plugins.Target, container bool) (string, error) {
	p, err := c.CoreV1().Pods(t.Meta["namespace"]).Get(ctx, t.Meta["pod"], metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return "pod " + t.Name + " is gone", nil
	case err != nil:
		return "", plugins.Unavailable(err)
	case string(p.UID) != t.Meta["uid"]:
		return "pod " + t.Name + " was replaced", nil
	case container && strconv.Itoa(restarts(p)) != t.Meta["restarts"]:
		return "a container of pod " + t.Name + " was restarted", nil
	}
	return "", nil
}

// CheckActive also looks at the pod: Chaos Mesh goes on reporting a fault as
// injected after its pod was replaced.
func (f *Fault) CheckActive(ctx context.Context, runID string, t plugins.Target, _ plugins.Undo) error {
	c, d, err := f.clients()
	if err != nil {
		return plugins.Unavailable(err)
	}
	name := objectName(runID, t)
	o, err := d.Resource(f.gvr()).Namespace(t.Meta["namespace"]).Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Errorf("%w: %s %s was deleted by someone else", plugins.ErrFaultLost, f.object, name)
	case err != nil:
		return plugins.Unavailable(err)
	case o.GetDeletionTimestamp() != nil || !condition(o, "AllInjected"):
		return fmt.Errorf("%w: Chaos Mesh no longer applies %s %s", plugins.ErrFaultLost, f.object, name)
	}
	why, err := changed(ctx, c, t, f.inContainer)
	if err != nil {
		return err
	}
	if why != "" {
		return fmt.Errorf("%w: %s", plugins.ErrFaultLost, why)
	}
	return nil
}

// Locate tells Sweep where the run worked, also when it has nothing to roll back.
func (f *Fault) Locate(t experiment.Target) {
	if t.Namespace != "" {
		f.met(t.Namespace)
	}
}

func (f *Fault) Rollback(ctx context.Context, runID string, t plugins.Target, _ plugins.Undo) error {
	c, d, err := f.clients()
	if err != nil {
		return err
	}
	f.met(t.Meta["namespace"])
	return f.remove(ctx, c, d, t.Meta["namespace"], objectName(runID, t))
}

// remove deletes an object and waits until it is gone. Chaos Mesh holds it back
// with a finalizer until the fault is undone, so gone means undone. If somebody
// deletes the namespace, the object goes with it, and only then the namespace.
func (f *Fault) remove(ctx context.Context, c k8s.Interface, d dynamic.Interface, ns, name string) error {
	ctx, cancel := context.WithTimeout(ctx, f.goneIn)
	defer cancel()
	api := d.Resource(f.gvr()).Namespace(ns)
	if err := api.Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		if leaving, _ := kubernetes.NamespaceLeaving(ctx, c, ns); !apierrors.IsForbidden(err) || !leaving {
			return fmt.Errorf("delete %s %s/%s: %w", f.object, ns, name, err)
		}
	}
	var last *unstructured.Unstructured
	for {
		o, err := api.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) || f.wentWithNamespace(ctx, c, ns, err) {
			return nil
		}
		if err == nil {
			last = o
		}
		select {
		case <-ctx.Done():
			why := "is the Chaos Mesh controller running?"
			if last == nil {
				why = err.Error()
			} else if m := lastMessage(last); m != "" {
				why = m
			}
			return fmt.Errorf("Chaos Mesh has not undone %s %s/%s yet: %s", f.object, ns, name, why)
		case <-time.After(poll):
		}
	}
}

// wentWithNamespace: "forbidden", because there is no such namespace any more.
func (f *Fault) wentWithNamespace(ctx context.Context, c k8s.Interface, ns string, err error) bool {
	if !apierrors.IsForbidden(err) {
		return false
	}
	_, gone := kubernetes.NamespaceLeaving(ctx, c, ns)
	return gone
}

func (f *Fault) Verify(ctx context.Context, runID string, t plugins.Target, _ plugins.Undo) error {
	c, d, err := f.clients()
	if err != nil {
		return plugins.Unavailable(err)
	}
	name := objectName(runID, t)
	_, err = d.Resource(f.gvr()).Namespace(t.Meta["namespace"]).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		return fmt.Errorf("%w: %s %s still exists", plugins.ErrStillFaulty, f.object, name)
	}
	if f.wentWithNamespace(ctx, c, t.Meta["namespace"], err) {
		return nil // nothing is left that could be faulty
	}
	if !apierrors.IsNotFound(err) {
		return plugins.Unavailable(err)
	}
	return kubernetes.VerifyReady(ctx, c, t)
}

// Sweep looks where the run worked. When nobody knows (its record is lost), it
// searches the whole cluster. Most agents may not: then it removes what it finds
// in the namespaces of the listed services, and still reports an error, because
// the fault may be somewhere else.
func (f *Fault) Sweep(ctx context.Context, runID string) ([]string, error) {
	c, d, err := f.clients()
	if err != nil {
		return nil, err
	}
	if worked := f.worked(); len(worked) > 0 {
		return f.sweep(ctx, c, d, runID, worked)
	}
	removed, err := f.sweep(ctx, c, d, runID, []string{metav1.NamespaceAll})
	if !apierrors.IsForbidden(err) {
		return removed, err
	}
	var listed []string
	for _, s := range f.o.Services {
		listed = append(listed, s.Namespace)
	}
	slices.Sort(listed)
	listed = slices.Compact(listed)
	removed, err = f.sweep(ctx, c, d, runID, listed)
	return removed, errors.Join(err, fmt.Errorf("nobody knows in which namespace run %s worked, and this account may not search the whole cluster (looked in: %s). Look with: kubectl get %s -A -l %s=%s",
		runID, strings.Join(listed, ", "), f.resource, plugins.RunIDLabel, runID))
}

// sweep goes on after a namespace it can't read, so one can't hide another.
func (f *Fault) sweep(ctx context.Context, c k8s.Interface, d dynamic.Interface, runID string, namespaces []string) (removed []string, err error) {
	for _, ns := range namespaces {
		list, lerr := d.Resource(f.gvr()).Namespace(ns).List(ctx, metav1.ListOptions{LabelSelector: labels.Set{plugins.RunIDLabel: runID}.String()})
		if lerr != nil {
			if ns == metav1.NamespaceAll {
				return nil, lerr
			}
			if f.wentWithNamespace(ctx, c, ns, lerr) {
				continue
			}
			err = errors.Join(err, fmt.Errorf("list %s in %s: %w", f.object, ns, lerr))
			continue
		}
		for _, o := range list.Items {
			if rerr := f.remove(ctx, c, d, o.GetNamespace(), o.GetName()); rerr != nil {
				err = errors.Join(err, rerr)
				continue
			}
			removed = append(removed, f.object+" "+o.GetNamespace()+"/"+o.GetName())
		}
	}
	return removed, err
}

func (f *Fault) worked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.seen))
}

func (f *Fault) ManualSteps(runID string, t plugins.Target, _ plugins.Undo) string {
	ns, name := t.Meta["namespace"], objectName(runID, t)
	return fmt.Sprintf("kubectl -n %s delete %s %s   # if it stays: get Chaos Mesh running again (its controller undoes the fault). Do not remove the finalizer. Last resort, frees this pod by replacing it: kubectl -n %s delete pod %s",
		ns, f.resource, name, ns, t.Meta["pod"])
}
