package kubernetes

import (
	"context"
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

func pod(name string, ready, controlled bool) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "payments", UID: types.UID("uid-" + name), Labels: map[string]string{"app": "pay"}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: st}}
	if controlled {
		yes := true
		p.OwnerReferences = []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "pay-rs", Controller: &yes}}
	}
	return p
}

// evicts makes the fake cluster do what Kubernetes does with an eviction: remove
// the pod, if its ID matches.
func evicts(cs *fake.Clientset) *fake.Clientset {
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	cs.PrependReactor("create", "pods", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		e := a.(clienttesting.CreateAction).GetObject().(*policyv1.Eviction)
		o, err := cs.Tracker().Get(pods, e.Namespace, e.Name)
		if err != nil {
			return true, nil, err
		}
		if p := o.(*corev1.Pod); p.UID != *e.DeleteOptions.Preconditions.UID {
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, p.Name, errors.New("another pod"))
		}
		return true, nil, cs.Tracker().Delete(pods, e.Namespace, e.Name)
	})
	return cs
}

// budget allows so many pods of the app to go now.
func budget(name, app string, allowed int32) *policyv1.PodDisruptionBudget {
	return &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "payments"},
		Spec:   policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}},
		Status: policyv1.PodDisruptionBudgetStatus{DisruptionsAllowed: allowed, DesiredHealthy: 3, CurrentHealthy: 3}}
}

func ns(optedIn bool) *corev1.Namespace {
	l := map[string]string{}
	if optedIn {
		l[plugins.OptInLabel] = "true"
	}
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "payments", Labels: l}}
}

var target = experiment.Target{Kind: "kubernetes", Namespace: "payments", Selector: map[string]string{"app": "pay"}}

func TestResolveAndKill(t *testing.T) {
	cs := evicts(fake.NewSimpleClientset(ns(true), pod("a", true, true), pod("b", true, true), pod("c", false, true), pod("bare", true, false)))
	p := New(func() (k8s.Interface, error) { return cs, nil })
	ctx := context.Background()

	ts, err := p.Resolve(ctx, target, nil)
	if err != nil || len(ts) != 4 {
		t.Fatalf("%v %v", ts, err)
	}
	eligible := map[string]bool{}
	for _, tg := range ts {
		eligible[tg.Meta["pod"]] = tg.Eligible()
	}
	if !eligible["a"] || !eligible["b"] || eligible["c"] || eligible["bare"] {
		t.Fatalf("eligibility wrong: %v (not-ready and bare pods must be excluded)", eligible)
	}
	var a plugins.Target
	for _, tg := range ts {
		if tg.Meta["pod"] == "a" {
			a = tg
		}
	}
	undo, err := p.Inject(ctx, "r1", a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.CoreV1().Pods("payments").Get(ctx, "a", metav1.GetOptions{}); err == nil {
		t.Fatal("pod a not deleted")
	}
	// readyBefore was 3 (a, b, bare); only b + bare remain → not recovered.
	if err := p.Verify(ctx, "r1", a, undo); err == nil {
		t.Fatal("verify should fail until the controller recreates the pod")
	}
	cs.CoreV1().Pods("payments").Create(ctx, pod("a2", true, true), metav1.CreateOptions{})
	if err := p.Verify(ctx, "r1", a, undo); err != nil {
		t.Fatalf("verify after recreate: %v", err)
	}
	if err := p.Rollback(ctx, "r1", a, undo); err != nil {
		t.Fatal(err)
	}
}

func TestAProtectedPodIsNoTarget(t *testing.T) {
	for name, c := range map[string]struct {
		budgets []runtime.Object
		reason  string // "" = it may be hit
	}{
		"no budget":                 {nil, ""},
		"one may go":                {[]runtime.Object{budget("pay", "pay", 1)}, ""},
		"none may go":               {[]runtime.Object{budget("pay", "pay", 0)}, "protected by the disruption budget pay: it needs 3 healthy pods, and there are 3"},
		"of another app":            {[]runtime.Object{budget("other", "other", 0)}, ""},
		"two, which nobody adds up": {[]runtime.Object{budget("pay", "pay", 1), budget("too", "pay", 1)}, "protected by 2 disruption budgets (pay, too): Kubernetes removes no such pod"},
	} {
		t.Run(name, func(t *testing.T) {
			cs := fake.NewSimpleClientset(append(c.budgets, ns(true), pod("a", true, true), pod("b", false, true))...)
			ts, err := New(func() (k8s.Interface, error) { return cs, nil }).Resolve(context.Background(), target, nil)
			if err != nil || len(ts) != 2 || ts[0].Eligible() != (c.reason == "") || ts[0].Reason != c.reason || ts[1].Reason != "pod not ready" {
				t.Fatalf("%+v %v", ts, err)
			}
		})
	}
}

// The budget may change between the choice and the kill, and the agent may not be
// allowed to read budgets. Kubernetes refuses in both cases.
func TestABudgetRefusesTheKill(t *testing.T) {
	cs := evicts(fake.NewSimpleClientset(ns(true), budget("pay", "pay", 1), pod("a", true, true), pod("b", true, true)))
	cs.PrependReactor("list", "poddisruptionbudgets", func(a clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "poddisruptionbudgets"}, "", nil)
	})
	refuse := func(err error) {
		cs.PrependReactor("create", "pods", func(a clienttesting.Action) (bool, runtime.Object, error) { return true, nil, err })
	}
	p := New(func() (k8s.Interface, error) { return cs, nil })
	ctx := context.Background()
	ts, err := p.Resolve(ctx, target, nil)
	if err != nil || !ts[0].Eligible() {
		t.Fatalf("%+v %v", ts, err)
	}
	no := apierrors.NewTooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.", 0)
	no.ErrStatus.Details.Causes = []metav1.StatusCause{{Type: policyv1.DisruptionBudgetCause, Message: "The disruption budget pay needs 3 healthy pods and has 3 currently"}}
	refuse(no)
	if _, err = p.Inject(ctx, "r1", ts[0], nil); !errors.Is(err, plugins.ErrRefused) || err.Error() != "refused: payments/a is protected. The disruption budget pay needs 3 healthy pods and has 3 currently" {
		t.Fatalf("got %v", err)
	}
	for _, other := range []error{
		apierrors.NewTooManyRequests("the server is busy", 1), // no budget: an error like any other
		apierrors.NewForbidden(schema.GroupResource{Resource: "pods/eviction"}, "a", nil),
	} {
		refuse(other)
		if _, err = p.Inject(ctx, "r1", ts[0], nil); err == nil || errors.Is(err, plugins.ErrRefused) {
			t.Fatalf("%v: got %v", other, err)
		}
	}
	if !strings.Contains(err.Error(), "may not evict pods in payments, it needs the rights in examples/kubernetes/rbac.yaml") {
		t.Fatalf("got %v", err)
	}
}

func TestNeverADifferentPodWithTheSameName(t *testing.T) {
	cs := evicts(fake.NewSimpleClientset(ns(true), pod("a", true, true)))
	p := New(func() (k8s.Interface, error) { return cs, nil })
	ts, err := p.Resolve(context.Background(), target, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts[0].Meta["uid"] = "the pod before it"
	if _, err := p.Inject(context.Background(), "r1", ts[0], nil); !apierrors.IsConflict(errors.Unwrap(err)) {
		t.Fatalf("got %v", err)
	}
}

func TestNamespaceNotOptedIn(t *testing.T) {
	cs := fake.NewSimpleClientset(ns(false), pod("a", true, true))
	p := New(func() (k8s.Interface, error) { return cs, nil })
	ts, err := p.Resolve(context.Background(), target, nil)
	if err != nil || len(ts) != 1 || ts[0].OptedIn {
		t.Fatalf("pods in a namespace without the opt-in label must not be opted in: %+v %v", ts, err)
	}
}

func TestMissingNamespaceHasNoTargets(t *testing.T) {
	p := New(func() (k8s.Interface, error) { return fake.NewSimpleClientset(), nil })
	ts, err := p.Resolve(context.Background(), target, nil)
	if err != nil || len(ts) != 0 {
		t.Fatalf("%v %v", ts, err)
	}
}

// deployment builds Deployment "pay" ×replicas → ReplicaSet "pay-rs" → the pods.
func deployment(replicas int32) (*appsv1.Deployment, *appsv1.ReplicaSet) {
	yes := true
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "pay", Namespace: "payments"}, Spec: appsv1.DeploymentSpec{Replicas: &replicas}}
	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{Name: "pay-rs", Namespace: "payments",
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "pay", Controller: &yes}}},
		Spec: appsv1.ReplicaSetSpec{Replicas: &replicas},
	}
	return d, rs
}

// Gap G2: a scale-down during the run lowers the bar instead of failing forever.
func TestScaleDownDuringRunLowersTheBar(t *testing.T) {
	d, rs := deployment(3)
	cs := evicts(fake.NewSimpleClientset(ns(true), d, rs, pod("a", true, true), pod("b", true, true), pod("c", true, true)))
	p := New(func() (k8s.Interface, error) { return cs, nil })
	ctx := context.Background()
	ts, err := p.Resolve(ctx, target, nil)
	if err != nil || len(ts) != 3 {
		t.Fatalf("%v %v", ts, err)
	}
	a := ts[0]
	if a.Meta["workloads"] != "Deployment/pay" || a.Meta["desiredBefore"] != "3" {
		t.Fatalf("workload not recorded: %v", a.Meta)
	}
	undo, err := p.Inject(ctx, "r1", a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(ctx, "r1", a, undo); err == nil {
		t.Fatal("2 of 3 ready must not count as recovered")
	}
	two := int32(2)
	d.Spec.Replicas = &two
	if _, err := cs.AppsV1().Deployments("payments").Update(ctx, d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(ctx, "r1", a, undo); err != nil {
		t.Fatalf("after a scale-down to 2, 2 ready pods is recovered: %v", err)
	}
}

// Gap G3: an unreachable API server is "unknown", not "not recovered".
func TestVerifyUnreachableAPIIsPlatformUnavailable(t *testing.T) {
	p := New(func() (k8s.Interface, error) { return nil, errors.New("dial tcp: connection refused") })
	err := p.Verify(context.Background(), "r1", plugins.Target{Meta: map[string]string{"namespace": "payments", "readyBefore": "3"}}, nil)
	if !errors.Is(err, plugins.ErrPlatformUnavailable) {
		t.Fatalf("got %v, want ErrPlatformUnavailable", err)
	}
}

// An agent has rights only in opted-in namespaces.
func TestForbiddenPodsOfANamespaceThatIsNotOptedIn(t *testing.T) {
	for optedIn, wantErr := range map[bool]bool{false: false, true: true} {
		cs := fake.NewSimpleClientset(ns(optedIn))
		cs.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", nil)
		})
		p := New(func() (k8s.Interface, error) { return cs, nil })
		ts, err := p.Resolve(context.Background(), target, nil)
		if (err != nil) != wantErr || !wantErr && (len(ts) != 1 || ts[0].OptedIn) {
			t.Fatalf("opted in %v: %+v %v", optedIn, ts, err)
		}
	}
}
