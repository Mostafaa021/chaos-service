package kubernetes

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	k8s "k8s.io/client-go/kubernetes"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// changes compares the pods of a target, and the workloads behind them, with how
// they were when the run looked first (design §16).
type changes struct {
	c         k8s.Interface
	ns, sel   string
	ours      map[types.UID]bool // what happens to these is the run's own doing
	names     map[string]bool    // every workload that was there, readable or not
	workloads map[string]*workload
	pods      map[types.UID]seenPod // the ones that only others remove
	spare     int                   // pods that may go because the workload was scaled down
}

type seenPod struct{ name, workload string }

// WatchChanges remembers how the target is now. Every fault on pods uses it.
func WatchChanges(ctx context.Context, c k8s.Interface, t experiment.Target, selected []plugins.Target) (func(context.Context) (plugins.Changes, error), error) {
	w := &changes{c: c, ns: t.Namespace, sel: selectorString(t.Selector),
		ours: map[types.UID]bool{}, names: map[string]bool{}, workloads: map[string]*workload{}, pods: map[types.UID]seenPod{}}
	for _, s := range selected {
		w.ours[types.UID(s.Meta["uid"])] = true
	}
	pods, err := w.list(ctx)
	if err != nil {
		return nil, err
	}
	cache := map[string]string{}
	for i := range pods {
		p := &pods[i]
		name := workloadOf(ctx, c, w.ns, p, cache)
		if name != "" && !w.names[name] {
			w.names[name] = true
			// Without the right to read it, a deploy can't be noticed.
			if now, err := readWorkload(ctx, c, w.ns, name); err == nil {
				w.workloads[name] = &now
			}
		}
		if !w.ours[p.UID] && leaving(p) == "" {
			w.pods[p.UID] = seenPod{p.Name, name}
		}
	}
	return w.look, nil
}

func (w *changes) list(ctx context.Context) ([]corev1.Pod, error) {
	pods, err := w.c.CoreV1().Pods(w.ns).List(ctx, metav1.ListOptions{LabelSelector: w.sel})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	return pods.Items, nil
}

const removed = "was removed by somebody else"

// leaving says why a pod is on its way out ("" = it is not).
func leaving(p *corev1.Pod) string {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.DisruptionTarget && c.Status == corev1.ConditionTrue {
			return "was evicted (" + c.Reason + ")"
		}
	}
	switch {
	case p.Status.Phase == corev1.PodFailed && p.Status.Reason != "":
		return "failed (" + p.Status.Reason + ")" // "Evicted" by its node, which keeps the pod in the list
	case p.DeletionTimestamp != nil:
		return removed
	}
	return ""
}

// NamespaceLeaving reports whether a namespace is being deleted, and whether it is
// gone already. The rights in it go first, so in both cases "forbidden" says
// nothing about what is left there.
func NamespaceLeaving(ctx context.Context, c k8s.Interface, ns string) (leaving, gone bool) {
	n, err := c.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	gone = apierrors.IsNotFound(err)
	return gone || err == nil && n.DeletionTimestamp != nil, gone
}

func (w *changes) look(ctx context.Context) (out plugins.Changes, err error) {
	if leaving, _ := NamespaceLeaving(ctx, w.c, w.ns); leaving {
		out.Gone = "namespace " + w.ns + " was deleted"
		return out, nil
	}

	names := make([]string, 0, len(w.workloads))
	for name := range w.workloads {
		names = append(names, name)
	}
	sort.Strings(names)
	var deleted []string
	for _, name := range names {
		was := w.workloads[name]
		now, err := readWorkload(ctx, w.c, w.ns, name)
		if apierrors.IsNotFound(err) {
			deleted = append(deleted, name)
			continue
		}
		if err != nil {
			return out, fmt.Errorf("get %s: %w", name, err)
		}
		if now.uid != was.uid { // the same version again, but every pod is new
			out.Deploy = name + " was deleted and created again"
			return out, nil
		}
		if !equality.Semantic.DeepEqual(now.template, was.template) {
			out.Deploy = name + " is being rolled out"
			return out, nil
		}
		if now.replicas != was.replicas {
			out.Notes = append(out.Notes, fmt.Sprintf("the desired replicas of %s went from %d to %d", name, was.replicas, now.replicas))
			w.spare += max(was.replicas-now.replicas, 0)
			was.replicas = now.replicas
		}
	}
	switch {
	case len(deleted) > 0 && len(deleted) == len(w.names):
		out.Gone = deleted[0] + " was deleted"
		return out, nil
	case len(deleted) > 0:
		out.Deploy = deleted[0] + " was deleted"
		return out, nil
	}

	pods, err := w.list(ctx)
	if err != nil {
		return out, err
	}
	here := map[types.UID]bool{}
	cache := map[string]string{}
	var gone []seenPod
	var evicted []string
	for i := range pods {
		p := &pods[i]
		why := leaving(p)
		if w.ours[p.UID] {
			continue
		}
		if seen, known := w.pods[p.UID]; known {
			here[p.UID] = true
			if why != "" {
				delete(w.pods, p.UID)
				if why == removed {
					gone = append(gone, seen)
				} else {
					evicted = append(evicted, "pod "+seen.name+" "+why)
				}
			}
			continue
		}
		if why != "" {
			continue // told before, or it came and went
		}
		// A new pod: the replacement of one that went, or of another version that
		// runs next to the old one.
		name := workloadOf(ctx, w.c, w.ns, p, cache)
		if name != "" && len(w.names) > 0 && !w.names[name] {
			out.Deploy = name + " was added"
			return out, nil
		}
		here[p.UID] = true
		w.pods[p.UID] = seenPod{p.Name, name}
	}
	for uid, seen := range w.pods {
		if !here[uid] {
			gone = append(gone, seen)
			delete(w.pods, uid)
		}
	}
	slices.SortFunc(gone, func(a, b seenPod) int { return cmp.Compare(a.name, b.name) })
	slices.Sort(evicted)
	explained := min(w.spare, len(gone)) // scaling down removed these
	w.spare -= explained
	for _, p := range gone[explained:] {
		if was := w.workloads[p.workload]; was != nil && was.rolling {
			out.Deploy = p.workload + " was already being rolled out"
			return out, nil
		}
		evicted = append(evicted, "pod "+p.name+" "+removed)
	}
	out.Notes = append(out.Notes, evicted...)
	return out, nil
}
