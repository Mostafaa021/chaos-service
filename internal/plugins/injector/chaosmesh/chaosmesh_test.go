package chaosmesh

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynfake "k8s.io/client-go/dynamic/fake"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// cluster is a fake cluster with a Chaos Mesh that can be told to misbehave.
type cluster struct {
	t       *testing.T
	core    *fake.Clientset
	dyn     *dynfake.FakeDynamicClient
	applied bool     // it applies what is created
	stuck   bool     // it never finishes undoing
	down    error    // the API answers with this
	hidden  []string // namespaces this account has no rights in ("" = the whole cluster)
	created []*unstructured.Unstructured
}

var target = experiment.Target{Kind: "kubernetes", Namespace: "shop", Selector: map[string]string{"app": "pay"}}

func namespace(name string, optedIn bool) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{plugins.OptInLabel: fmt.Sprint(optedIn)}}}
}

func pod(name, memory string) *corev1.Pod {
	yes := true
	c := corev1.Container{Name: "svc"}
	if memory != "" {
		c.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memory)}
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop", UID: types.UID("uid-" + name), Labels: map[string]string{"app": "pay"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "pay-rs", Controller: &yes}}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{c}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "svc"}},
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
}

func newCluster(t *testing.T) *cluster {
	c := &cluster{t: t, applied: true, core: fake.NewSimpleClientset(namespace("shop", true), namespace("private", false), pod("a", "256Mi"), pod("b", ""))}
	kindsOf := map[schema.GroupVersionResource]string{}
	for _, k := range kinds {
		kindsOf[(&Fault{kind: k}).gvr()] = k.object + "List"
	}
	c.dyn = dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), kindsOf)
	c.dyn.PrependReactor("*", "*", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if c.down != nil {
			return true, nil, c.down
		}
		if slices.Contains(c.hidden, a.GetNamespace()) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{}, "", nil)
		}
		switch a.GetVerb() {
		case "create":
			o := a.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured)
			c.created = append(c.created, o.DeepCopy())
			c.status(o, c.applied)
		case "delete":
			if c.stuck {
				return true, nil, nil // accepted, but the finalizer stays
			}
		}
		return false, nil, nil
	})
	return c
}

func (c *cluster) status(o *unstructured.Unstructured, injected bool) {
	s := map[bool]string{true: "True", false: "False"}[injected]
	rec := map[string]any{"events": []any{map[string]any{"message": map[bool]string{true: "", false: "no such container"}[injected]}}}
	_ = unstructured.SetNestedField(o.Object, map[string]any{
		"conditions": []any{map[string]any{"type": "Selected", "status": "True"}, map[string]any{"type": "AllInjected", "status": s}},
		"experiment": map[string]any{"containerRecords": []any{rec}},
	}, "status")
}

func (c *cluster) fault(name string) *Fault {
	c.t.Helper()
	fs := New(func() (k8s.Interface, dynamic.Interface, error) { return c.core, c.dyn, nil }, Options{
		MaxDuration: 10 * time.Minute,
		Services: []Service{{"pay", "shop", map[string]string{"app": "pay"}}, {"web", "shop", map[string]string{"app": "web"}},
			{"secret", "private", map[string]string{"app": "secret"}}},
	})
	i := slices.IndexFunc(fs, func(f plugins.Injector) bool { return f.Info().Name == name })
	f := fs[i].(*Fault)
	f.goneIn = 20 * time.Millisecond
	return f
}

// objects of this fault's kind that are left.
func (c *cluster) left(f *Fault) int {
	c.t.Helper()
	l, err := c.dyn.Resource(f.gvr()).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		c.t.Fatal(err)
	}
	return len(l.Items)
}

func (c *cluster) resolve(f *Fault, params map[string]any) map[string]plugins.Target {
	c.t.Helper()
	ts, err := f.Resolve(context.Background(), target, params)
	if err != nil {
		c.t.Fatal(err)
	}
	out := map[string]plugins.Target{}
	for _, t := range ts {
		out[t.Meta["pod"]] = t
	}
	return out
}

var loss = map[string]any{"lossPercent": 40}

// injected puts a packet loss on pod a and returns what the runner would hold.
func (c *cluster) injected(run string) (*Fault, plugins.Target) {
	c.t.Helper()
	f := c.fault(FaultNetworkLoss)
	t := c.resolve(f, loss)["a"]
	if _, err := f.Inject(context.Background(), run, t, loss); err != nil {
		c.t.Fatal(err)
	}
	return f, t
}

func TestEveryFaultAsksForOnePodWithATimeLimit(t *testing.T) {
	cases := map[string]struct {
		params map[string]any
		path   []string
		want   string
	}{
		FaultNetworkLoss:      {loss, []string{"loss", "loss"}, "40"},
		FaultNetworkDelay:     {map[string]any{"latencyMs": 300}, []string{"delay", "latency"}, "300ms"},
		FaultNetworkPartition: {map[string]any{"otherService": "web"}, []string{"target", "selector", "labelSelectors", "app"}, "web"},
		FaultDNSError:         {map[string]any{"otherService": "web"}, []string{"patterns"}, "[web web.*]"},
		FaultCPUStress:        {nil, []string{"stressors", "cpu", "load"}, "80"},
		FaultMemoryStress:     {map[string]any{"sizeMB": 64}, []string{"stressors", "memory", "size"}, "64MB"},
	}
	if len(cases) != len(kinds) {
		t.Fatalf("%d faults, %d cases", len(kinds), len(cases))
	}
	for name, x := range cases {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			f := c.fault(name)
			if _, err := f.Inject(context.Background(), "r1", c.resolve(f, x.params)["a"], x.params); err != nil {
				t.Fatal(err)
			}
			o := c.created[0]
			get := func(path ...string) string {
				v, _, _ := unstructured.NestedFieldNoCopy(o.Object, append([]string{"spec"}, path...)...)
				return fmt.Sprint(v)
			}
			if got := get(x.path...); got != x.want {
				t.Errorf("%v = %s, want %s", x.path, got, x.want)
			}
			if get("mode") != "all" || get("selector", "pods", "shop") != "[a]" {
				t.Errorf("must hit exactly pod a: %v", o.Object["spec"])
			}
			if get("duration") != "15m0s" || o.GetLabels()[plugins.RunIDLabel] != "r1" {
				t.Errorf("time limit %s, labels %v", get("duration"), o.GetLabels())
			}
		})
	}
}

func TestParamsOutsideTheLimitsAreRefused(t *testing.T) {
	c := newCluster(t)
	for name, bad := range map[string][]map[string]any{
		FaultNetworkLoss:      {nil, {"lossPercent": 0}, {"lossPercent": 101}, {"typo": 1}},
		FaultNetworkDelay:     {nil, {"latencyMs": 100, "jitterMs": 200}},
		FaultNetworkPartition: {nil, {"otherService": "unknown"}},
		FaultDNSError:         {{"otherService": ""}},
		FaultCPUStress:        {{"workers": 0}, {"loadPercent": 0}, {"workers": 5}},
		FaultMemoryStress:     {nil, {"sizeMB": 5000}},
	} {
		for _, p := range bad {
			if c.fault(name).ValidateParams(p) == nil {
				t.Errorf("%s accepted %v", name, p)
			}
		}
	}
}

func TestMemoryStressNeedsAPodWithRoomBelowItsLimit(t *testing.T) {
	c := newCluster(t)
	f := c.fault(FaultMemoryStress)
	ts := c.resolve(f, map[string]any{"sizeMB": 64})
	if !ts["a"].Eligible() || ts["b"].Eligible() || !strings.Contains(ts["b"].Reason, "no memory limit") {
		t.Fatalf("%+v", ts)
	}
	if ts := c.resolve(f, map[string]any{"sizeMB": 300}); ts["a"].Eligible() {
		t.Fatal("300 MB fits in no 256 MiB container")
	}
	if ts := c.resolve(c.fault(FaultCPUStress), nil); !ts["b"].Eligible() {
		t.Fatal("only memory stress needs a memory limit")
	}
}

func TestPartitionNeedsTheOtherServiceToOptInToo(t *testing.T) {
	c := newCluster(t)
	f := c.fault(FaultNetworkPartition)
	if ts := c.resolve(f, map[string]any{"otherService": "secret"}); ts["a"].Eligible() || !strings.Contains(ts["a"].Reason, "private") {
		t.Fatalf("%+v", ts["a"])
	}
	if ts := c.resolve(f, map[string]any{"otherService": "web"}); !ts["a"].Eligible() {
		t.Fatalf("%+v", ts["a"])
	}
	if _, err := f.Resolve(context.Background(), target, map[string]any{"otherService": "pay"}); err == nil {
		t.Fatal("a service can't be cut off from itself")
	}
}

func TestFaultThatIsNotAppliedInTimeIsAnErrorWithTheReason(t *testing.T) {
	c := newCluster(t)
	c.applied = false
	f := c.fault(FaultNetworkLoss)
	tg := c.resolve(f, loss)["a"]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := f.Inject(ctx, "r1", tg, loss); err == nil || !strings.Contains(err.Error(), "no such container") {
		t.Fatal(err)
	}
	if err := f.Rollback(context.Background(), "r1", tg, nil); err != nil || c.left(f) != 0 {
		t.Fatalf("%v, %d left", err, c.left(f))
	}
}

func TestNothingIsInjectedWithoutATimeLimitOrIntoAnotherPod(t *testing.T) {
	c := newCluster(t)
	f := c.fault(FaultNetworkLoss)
	tg := c.resolve(f, loss)["a"]
	f.o.MaxDuration = 0
	if _, err := f.Inject(context.Background(), "r1", tg, loss); err == nil {
		t.Fatal("no time limit")
	}
	f.o.MaxDuration = time.Minute
	tg.Meta["uid"] = "an earlier pod of this name"
	if _, err := f.Inject(context.Background(), "r1", tg, loss); err == nil || len(c.created) != 0 {
		t.Fatalf("%v, created %d", err, len(c.created))
	}
}

func TestLostFaultIsNoticed(t *testing.T) {
	ctx := context.Background()
	for name, lose := range map[string]func(c *cluster, f *Fault, name string){
		"object deleted": func(c *cluster, f *Fault, name string) {
			_ = c.dyn.Resource(f.gvr()).Namespace("shop").Delete(ctx, name, metav1.DeleteOptions{})
		},
		"time limit over": func(c *cluster, f *Fault, name string) {
			o, _ := c.dyn.Resource(f.gvr()).Namespace("shop").Get(ctx, name, metav1.GetOptions{})
			c.status(o, false)
			_, _ = c.dyn.Resource(f.gvr()).Namespace("shop").Update(ctx, o, metav1.UpdateOptions{})
		},
		// Chaos Mesh goes on saying AllInjected=True for these two.
		"pod gone": func(c *cluster, _ *Fault, _ string) {
			_ = c.core.CoreV1().Pods("shop").Delete(ctx, "a", metav1.DeleteOptions{})
		},
		"pod replaced": func(c *cluster, _ *Fault, _ string) {
			p := pod("a", "256Mi")
			p.UID = "new"
			_, _ = c.core.CoreV1().Pods("shop").Update(ctx, p, metav1.UpdateOptions{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			f, tg := c.injected("r1")
			if err := f.CheckActive(ctx, "r1", tg, nil); err != nil {
				t.Fatalf("before: %v", err)
			}
			lose(c, f, objectName("r1", tg))
			if err := f.CheckActive(ctx, "r1", tg, nil); !errors.Is(err, plugins.ErrFaultLost) {
				t.Fatal(err)
			}
		})
	}
}

func TestRestartedContainerLosesStressButNotNetworkFaults(t *testing.T) {
	ctx := context.Background()
	for name, lost := range map[string]bool{FaultCPUStress: true, FaultNetworkLoss: false} {
		c := newCluster(t)
		f := c.fault(name)
		params := map[bool]map[string]any{true: nil, false: loss}[lost]
		tg := c.resolve(f, params)["a"]
		if _, err := f.Inject(ctx, "r1", tg, params); err != nil {
			t.Fatal(err)
		}
		p := pod("a", "256Mi")
		p.Status.ContainerStatuses[0].RestartCount = 1
		_, _ = c.core.CoreV1().Pods("shop").Update(ctx, p, metav1.UpdateOptions{})
		if err := f.CheckActive(ctx, "r1", tg, nil); errors.Is(err, plugins.ErrFaultLost) != lost {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRollbackWorksTwiceAndWithoutUndoData(t *testing.T) {
	ctx := context.Background()
	c := newCluster(t)
	f, tg := c.injected("r1")
	if err := f.Verify(ctx, "r1", tg, nil); !errors.Is(err, plugins.ErrStillFaulty) {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.Rollback(ctx, "r1", tg, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Verify(ctx, "r1", tg, nil); err != nil || c.left(f) != 0 {
		t.Fatalf("%v, %d left", err, c.left(f))
	}
}

func TestRollbackFailsWhileChaosMeshHoldsTheObject(t *testing.T) {
	ctx := context.Background()
	c := newCluster(t)
	f, tg := c.injected("r1")
	c.stuck = true
	if err := f.Rollback(ctx, "r1", tg, nil); err == nil {
		t.Fatal("deleted is not undone")
	}
	if err := f.Verify(ctx, "r1", tg, nil); !errors.Is(err, plugins.ErrStillFaulty) {
		t.Fatal(err)
	}
	if steps := f.ManualSteps("r1", tg, nil); !strings.Contains(steps, objectName("r1", tg)) || !strings.Contains(steps, "Do not remove the finalizer") {
		t.Fatal(steps)
	}
	c.stuck = false
	if err := f.Rollback(ctx, "r1", tg, nil); err != nil {
		t.Fatal(err)
	}
}

func TestClusterThatDoesNotAnswerIsUnknownNotClean(t *testing.T) {
	ctx := context.Background()
	c := newCluster(t)
	f, tg := c.injected("r1")
	c.down = errors.New("connection refused")
	for name, err := range map[string]error{
		"verify": f.Verify(ctx, "r1", tg, nil), "active": f.CheckActive(ctx, "r1", tg, nil)} {
		if !errors.Is(err, plugins.ErrPlatformUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.Rollback(ctx, "r1", tg, nil) == nil {
		t.Error("rollback can't have worked")
	}
	if _, err := f.Sweep(ctx, "r1"); err == nil {
		t.Error("sweep can't know")
	}
}

func TestSweepFindsARunByIDAloneAndLeavesOthers(t *testing.T) {
	c := newCluster(t)
	c.injected("r1")
	c.injected("r2")
	fresh := c.fault(FaultNetworkLoss) // another agent, which never saw the run
	got, err := fresh.Sweep(context.Background(), "r1")
	if err != nil || len(got) != 1 || c.left(fresh) != 1 {
		t.Fatalf("%v %v, %d left", got, err, c.left(fresh))
	}
}

func TestSweepLooksOnlyWhereTheRunWorked(t *testing.T) {
	ctx := context.Background()
	c := newCluster(t)
	c.injected("r1")
	c.hidden = []string{"", "private"} // private is listed, but only as an other service
	f := c.fault(FaultNetworkLoss)     // another agent, for a run without items to roll back
	f.Locate(target)
	if got, err := f.Sweep(ctx, "r1"); err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	c.hidden = []string{"shop"}
	if _, err := f.Sweep(ctx, "r1"); err == nil {
		t.Fatal("the namespace of the run can't be read: nobody knows whether it is clean")
	}
}

func TestSweepWithoutARecordIsOnlyCleanAfterSearchingTheWholeCluster(t *testing.T) {
	ctx := context.Background()
	c := newCluster(t)
	c.injected("r1")
	c.hidden = []string{""}
	f := c.fault(FaultNetworkLoss)
	got, err := f.Sweep(ctx, "r1")
	if err == nil || len(got) != 1 || !strings.Contains(err.Error(), "looked in: private, shop") {
		t.Fatalf("it removes what it finds, but the run may have worked elsewhere: %v %v", got, err)
	}
	c.hidden = nil
	if got, err := f.Sweep(ctx, "r1"); err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}

// The rights in a namespace go before the namespace does, so "forbidden" must not
// end in "undo it by hand" for a fault that goes with it.
func TestRollbackInADeletedNamespace(t *testing.T) {
	ctx := context.Background()
	c := newCluster(t)
	f, tg := c.injected("r1")
	c.hidden = []string{"shop"}
	if err := f.Rollback(ctx, "r1", tg, nil); err == nil {
		t.Fatal("missing rights in a namespace that stays is a failure")
	}

	now := metav1.Now()
	n := namespace("shop", true)
	n.DeletionTimestamp = &now
	if _, err := c.core.CoreV1().Namespaces().Update(ctx, n, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := f.Rollback(ctx, "r1", tg, nil); err == nil {
		t.Fatal("as long as the namespace is there, the fault may be too")
	}

	f.goneIn = 10 * time.Second
	time.AfterFunc(50*time.Millisecond, func() {
		_ = c.core.CoreV1().Namespaces().Delete(ctx, "shop", metav1.DeleteOptions{})
	})
	if err := f.Rollback(ctx, "r1", tg, nil); err != nil {
		t.Fatalf("the namespace is gone, and the fault with it: %v", err)
	}
	if err := f.Verify(ctx, "r1", tg, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Sweep(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
}

func TestTheseFaultsNoticeADeployToo(t *testing.T) {
	ctx := context.Background()
	c := newCluster(t)
	f, tg := c.injected("r1")
	look, err := f.WatchChanges(ctx, target, []plugins.Target{tg})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.core.CoreV1().Namespaces().Delete(ctx, "shop", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, err := look(ctx); err != nil || got.Gone == "" {
		t.Fatalf("%+v %v", got, err)
	}
}
