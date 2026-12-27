// Package kubernetes kills pods selected by label in an opted-in namespace
// (namespace label chaos.company/enabled=true). Only pods owned by a
// controller are eligible, so every killed pod is recreated.
package kubernetes

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	k8s "k8s.io/client-go/kubernetes"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

const FaultPodKill = "kubernetes.pod-kill"

type PodKill struct {
	client func() (k8s.Interface, error) // lazy: no cluster connection unless used
}

func New(client func() (k8s.Interface, error)) *PodKill { return &PodKill{client: client} }

type params struct {
	GracePeriodSeconds *int64 `yaml:"gracePeriodSeconds"`
}

func decode(p map[string]any) (params, error) {
	var v params
	err := plugins.DecodeParams(p, &v)
	return v, err
}

func (k *PodKill) Info() plugins.Info {
	return plugins.Info{
		Name: FaultPodKill, TargetKind: "kubernetes", UsesBlastRadius: true,
		Description: "Removes pods at once, as far as their disruption budget allows it. New ones start by themselves, and the run waits until they are ready.",
		Params: []plugins.ParamDoc{
			{Name: "gracePeriodSeconds", Type: "int", Default: "0", Description: "Termination grace period (0 = kill immediately)", Min: plugins.Limit(0), Max: plugins.Limit(300)},
		},
	}
}

func (k *PodKill) ValidateParams(p map[string]any) error {
	v, err := decode(p)
	if err != nil {
		return err
	}
	if v.GracePeriodSeconds != nil && (*v.GracePeriodSeconds < 0 || *v.GracePeriodSeconds > 300) {
		return fmt.Errorf("%s params: gracePeriodSeconds must be 0..300", FaultPodKill)
	}
	return nil
}

func selectorString(sel map[string]string) string {
	return labels.SelectorFromSet(sel).String()
}

func (k *PodKill) Resolve(ctx context.Context, t experiment.Target, _ map[string]any) ([]plugins.Target, error) {
	c, err := k.client()
	if err != nil {
		return nil, err
	}
	ts, pods, err := ResolvePods(ctx, c, t)
	if err != nil || !slices.ContainsFunc(ts, plugins.Target.Eligible) {
		return ts, err
	}
	return ts, leaveProtected(ctx, c, t.Namespace, ts, pods)
}

// leaveProtected takes out the pods whose disruption budget allows no removal now.
// Kubernetes has the last word when the pod is killed; this only says it earlier,
// also in a dry run. Without the right to read budgets, only Kubernetes says it.
func leaveProtected(ctx context.Context, c k8s.Interface, ns string, ts []plugins.Target, pods []corev1.Pod) error {
	budgets, err := c.PolicyV1().PodDisruptionBudgets(ns).List(ctx, metav1.ListOptions{})
	if apierrors.IsForbidden(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list disruption budgets: %w", err)
	}
	for i := range ts {
		if !ts[i].Eligible() {
			continue
		}
		var by []*policyv1.PodDisruptionBudget
		for j := range budgets.Items {
			b := &budgets.Items[j]
			if sel, err := metav1.LabelSelectorAsSelector(b.Spec.Selector); err == nil && sel.Matches(labels.Set(pods[i].Labels)) {
				by = append(by, b)
			}
		}
		switch {
		case len(by) > 1:
			ts[i].Ready, ts[i].Reason = false, fmt.Sprintf("protected by %d disruption budgets (%s, %s): Kubernetes removes no such pod", len(by), by[0].Name, by[1].Name)
		case len(by) == 1 && by[0].Status.DisruptionsAllowed < 1:
			ts[i].Ready, ts[i].Reason = false, fmt.Sprintf("protected by the disruption budget %s: it needs %d healthy pods, and there are %d", by[0].Name, by[0].Status.DesiredHealthy, by[0].Status.CurrentHealthy)
		}
	}
	return nil
}

// ResolvePods lists the pods of t as targets, eligible or not, and the pods
// themselves in the same order. Every fault on pods starts here, so they all
// share one opt-in rule.
func ResolvePods(ctx context.Context, c k8s.Interface, t experiment.Target) ([]plugins.Target, []corev1.Pod, error) {
	ns, err := c.CoreV1().Namespaces().Get(ctx, t.Namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("get namespace %s: %w", t.Namespace, err)
	}
	nsOptedIn := ns.Labels[plugins.OptInLabel] == "true"
	sel := selectorString(t.Selector)
	pods, err := c.CoreV1().Pods(t.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if apierrors.IsForbidden(err) && !nsOptedIn {
		// An agent has rights only where owners opted in. Say that, not "forbidden".
		return []plugins.Target{{Kind: "kubernetes", ID: t.Namespace, Name: t.Namespace,
			Reason: "namespace " + t.Namespace + " not labelled " + plugins.OptInLabel + "=true"}}, make([]corev1.Pod, 1), nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("list pods: %w", err)
	}
	readyBefore := 0
	for i := range pods.Items {
		if podReady(&pods.Items[i]) {
			readyBefore++
		}
	}
	// The workloads behind these pods, and how many replicas they want now, so
	// Verify can lower its bar if someone scales down during the run.
	rsCache := map[string]string{}
	seen := map[string]bool{}
	var workloads []string
	for i := range pods.Items {
		if w := workloadOf(ctx, c, t.Namespace, &pods.Items[i], rsCache); w != "" && !seen[w] {
			seen[w] = true
			if _, err := desiredReplicas(ctx, c, t.Namespace, w); err == nil {
				workloads = append(workloads, w)
			}
		}
	}
	sort.Strings(workloads)
	desiredBefore, haveDesired := totalDesired(ctx, c, t.Namespace, workloads)
	items := pods.Items
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	out := make([]plugins.Target, 0, len(items))
	for i := range items {
		p := &items[i]
		tg := plugins.Target{
			Kind: "kubernetes", ID: t.Namespace + "/" + p.Name, Name: t.Namespace + "/" + p.Name,
			Ready: podReady(p), OptedIn: nsOptedIn,
			Meta: map[string]string{
				"namespace": t.Namespace, "pod": p.Name, "uid": string(p.UID),
				"selector": sel, "readyBefore": strconv.Itoa(readyBefore),
			},
		}
		if haveDesired {
			tg.Meta["workloads"] = strings.Join(workloads, ",")
			tg.Meta["desiredBefore"] = strconv.Itoa(desiredBefore)
		}
		switch {
		case !nsOptedIn:
			tg.Reason = "namespace " + t.Namespace + " not labelled " + plugins.OptInLabel + "=true"
		case metav1.GetControllerOf(p) == nil:
			tg.Ready, tg.Reason = false, "bare pod (no controller) — it would not come back"
		case !tg.Ready:
			tg.Reason = "pod not ready"
		}
		out = append(out, tg)
	}
	return out, items, nil
}

// workloadOf names the workload that decides how many of these pods should
// exist: the Deployment above a ReplicaSet, or the StatefulSet, DaemonSet or
// ReplicaSet itself. "" when unknown (no controller, another kind, no access).
func workloadOf(ctx context.Context, c k8s.Interface, ns string, p *corev1.Pod, rsCache map[string]string) string {
	ref := metav1.GetControllerOf(p)
	if ref == nil {
		return ""
	}
	switch ref.Kind {
	case "StatefulSet", "DaemonSet":
		return ref.Kind + "/" + ref.Name
	case "ReplicaSet":
		if w, ok := rsCache[ref.Name]; ok {
			return w
		}
		w := ""
		if rs, err := c.AppsV1().ReplicaSets(ns).Get(ctx, ref.Name, metav1.GetOptions{}); err == nil {
			w = "ReplicaSet/" + rs.Name
			if o := metav1.GetControllerOf(rs); o != nil && o.Kind == "Deployment" {
				w = "Deployment/" + o.Name
			}
		}
		rsCache[ref.Name] = w
		return w
	}
	return ""
}

// desiredReplicas returns how many pods workload w ("Kind/name") wants now.
func desiredReplicas(ctx context.Context, c k8s.Interface, ns, w string) (int, error) {
	now, err := readWorkload(ctx, c, ns, w)
	return now.replicas, err
}

type workload struct {
	uid      types.UID
	replicas int                     // how many pods it wants
	template *corev1.PodTemplateSpec // what a new one looks like
	rolling  bool                    // it still has pods of an older version
}

// readWorkload returns how workload w ("Kind/name") is now.
func readWorkload(ctx context.Context, c k8s.Interface, ns, w string) (workload, error) {
	kind, name, _ := strings.Cut(w, "/")
	n := func(r *int32) int {
		if r == nil {
			return 1 // the API default
		}
		return int(*r)
	}
	get := metav1.GetOptions{}
	switch kind {
	case "Deployment":
		d, err := c.AppsV1().Deployments(ns).Get(ctx, name, get)
		if err != nil {
			return workload{}, err
		}
		return workload{d.UID, n(d.Spec.Replicas), &d.Spec.Template,
			d.Status.Replicas > d.Status.UpdatedReplicas || d.Status.ObservedGeneration < d.Generation}, nil
	case "ReplicaSet":
		r, err := c.AppsV1().ReplicaSets(ns).Get(ctx, name, get)
		if err != nil {
			return workload{}, err
		}
		return workload{uid: r.UID, replicas: n(r.Spec.Replicas), template: &r.Spec.Template}, nil
	case "StatefulSet":
		s, err := c.AppsV1().StatefulSets(ns).Get(ctx, name, get)
		if err != nil {
			return workload{}, err
		}
		return workload{s.UID, n(s.Spec.Replicas), &s.Spec.Template,
			s.Status.UpdateRevision != s.Status.CurrentRevision || s.Status.ObservedGeneration < s.Generation}, nil
	case "DaemonSet":
		d, err := c.AppsV1().DaemonSets(ns).Get(ctx, name, get)
		if err != nil {
			return workload{}, err
		}
		return workload{d.UID, int(d.Status.DesiredNumberScheduled), &d.Spec.Template,
			d.Status.CurrentNumberScheduled > d.Status.UpdatedNumberScheduled || d.Status.ObservedGeneration < d.Generation}, nil
	}
	return workload{}, fmt.Errorf("unknown workload %q", w)
}

// totalDesired sums desiredReplicas; ok is false if there are none or any lookup fails.
func totalDesired(ctx context.Context, c k8s.Interface, ns string, workloads []string) (int, bool) {
	if len(workloads) == 0 {
		return 0, false
	}
	sum := 0
	for _, w := range workloads {
		d, err := desiredReplicas(ctx, c, ns, w)
		if err != nil {
			return 0, false
		}
		sum += d
	}
	return sum, true
}

func podReady(p *corev1.Pod) bool {
	if p.DeletionTimestamp != nil || p.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func (k *PodKill) WatchChanges(ctx context.Context, t experiment.Target, selected []plugins.Target) (func(context.Context) (plugins.Changes, error), error) {
	c, err := k.client()
	if err != nil {
		return nil, err
	}
	return WatchChanges(ctx, c, t, selected)
}

func (k *PodKill) Inject(ctx context.Context, _ string, t plugins.Target, p map[string]any) (plugins.Undo, error) {
	v, err := decode(p)
	if err != nil {
		return nil, err
	}
	c, err := k.client()
	if err != nil {
		return nil, err
	}
	grace := int64(0)
	if v.GracePeriodSeconds != nil {
		grace = *v.GracePeriodSeconds
	}
	uid := types.UID(t.Meta["uid"])
	// An eviction, not a deletion: only this way disruption budgets count.
	err = c.PolicyV1().Evictions(t.Meta["namespace"]).Evict(ctx, &policyv1.Eviction{
		ObjectMeta: metav1.ObjectMeta{Namespace: t.Meta["namespace"], Name: t.Meta["pod"]},
		DeleteOptions: &metav1.DeleteOptions{
			GracePeriodSeconds: &grace,
			Preconditions:      &metav1.Preconditions{UID: &uid}, // never a different pod with the same name
		},
	})
	if cause, ok := apierrors.StatusCause(err, policyv1.DisruptionBudgetCause); ok {
		return nil, fmt.Errorf("%w: %s is protected. %s", plugins.ErrRefused, t.Name, cause.Message)
	}
	if apierrors.IsForbidden(err) {
		return nil, fmt.Errorf("this account may not evict pods in %s, it needs the rights in examples/kubernetes/rbac.yaml: %w", t.Meta["namespace"], err)
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("evict pod %s: %w", t.Name, err)
	}
	return plugins.Undo{
		"namespace": t.Meta["namespace"], "pod": t.Meta["pod"],
		"selector": t.Meta["selector"], "readyBefore": t.Meta["readyBefore"],
	}, nil
}

// Rollback: nothing to undo — the controller recreates the pod. Verify checks it did.
func (k *PodKill) Rollback(context.Context, string, plugins.Target, plugins.Undo) error { return nil }

func (k *PodKill) Verify(ctx context.Context, _ string, t plugins.Target, _ plugins.Undo) error {
	c, err := k.client()
	if err != nil {
		return plugins.Unavailable(err)
	}
	return VerifyReady(ctx, c, t)
}

// VerifyReady wants as many ready pods as ResolvePods saw. If the workloads
// were scaled down during the run, the bar drops by the same amount: the
// missing pods are the owner's choice, not a failure to recover.
func VerifyReady(ctx context.Context, c k8s.Interface, t plugins.Target) error {
	ns := t.Meta["namespace"]
	want, _ := strconv.Atoi(t.Meta["readyBefore"])
	note := ""
	if ws := t.Meta["workloads"]; ws != "" {
		before, _ := strconv.Atoi(t.Meta["desiredBefore"])
		if now, ok := totalDesired(ctx, c, ns, strings.Split(ws, ",")); ok && now < before {
			want = max(want-(before-now), 0)
			note = fmt.Sprintf(" (desired replicas went from %d to %d during the run)", before, now)
		}
	}
	pods, err := c.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: t.Meta["selector"]})
	if err != nil {
		return plugins.Unavailable(err)
	}
	ready := 0
	for i := range pods.Items {
		if podReady(&pods.Items[i]) {
			ready++
		}
	}
	if ready < want {
		return fmt.Errorf("%d/%d pods ready for %s%s", ready, want, t.Meta["selector"], note)
	}
	return nil
}

func (k *PodKill) Sweep(context.Context, string) ([]string, error) { return nil, nil }

func (k *PodKill) ManualSteps(_ string, t plugins.Target, _ plugins.Undo) string {
	return fmt.Sprintf("kubectl -n %s get pods -l %s   # pod kill has nothing to undo; check the controller recreated %s",
		t.Meta["namespace"], strings.ReplaceAll(t.Meta["selector"], " ", ""), t.Meta["pod"])
}
