package kubernetes

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// watched is the Deployment pay with the pods a, b and c, during a run on pod a.
type watched struct {
	t    *testing.T
	cs   *fake.Clientset
	ctx  context.Context
	d    *appsv1.Deployment
	ask  func(context.Context) (plugins.Changes, error)
	fail func(verb, resource string) error // what the API refuses
}

func watch(t *testing.T, before func(w *watched)) *watched {
	t.Helper()
	d, rs := deployment(3)
	w := &watched{t: t, ctx: context.Background(), d: d}
	w.cs = fake.NewSimpleClientset(ns(true), d, rs, pod("a", true, true), pod("b", true, true), pod("c", true, true))
	w.cs.PrependReactor("*", "*", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if w.fail != nil {
			if err := w.fail(a.GetVerb(), a.GetResource().Resource); err != nil {
				return true, nil, err
			}
		}
		return false, nil, nil
	})
	if before != nil {
		before(w)
	}
	p := New(func() (k8s.Interface, error) { return w.cs, nil })
	ts, err := p.Resolve(w.ctx, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w.ask, err = p.WatchChanges(w.ctx, target, ts[:1]); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *watched) must(_ any, err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *watched) saveDeployment() {
	w.t.Helper()
	w.must(w.cs.AppsV1().Deployments("payments").Update(w.ctx, w.d, metav1.UpdateOptions{}))
}

func (w *watched) scale(n int32) {
	w.t.Helper()
	w.d.Spec.Replicas = &n
	w.saveDeployment()
}

func (w *watched) add(p *corev1.Pod) {
	w.t.Helper()
	w.must(w.cs.CoreV1().Pods("payments").Create(w.ctx, p, metav1.CreateOptions{}))
}

func (w *watched) remove(name string) {
	w.t.Helper()
	w.must(nil, w.cs.CoreV1().Pods("payments").Delete(w.ctx, name, metav1.DeleteOptions{}))
}

func (w *watched) change(name string, f func(*corev1.Pod)) {
	w.t.Helper()
	p, err := w.cs.CoreV1().Pods("payments").Get(w.ctx, name, metav1.GetOptions{})
	w.must(nil, err)
	f(p)
	w.must(w.cs.CoreV1().Pods("payments").Update(w.ctx, p, metav1.UpdateOptions{}))
}

func (w *watched) expect(deploy, gone string, notes ...string) {
	w.t.Helper()
	c, err := w.ask(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	if c.Deploy != deploy || c.Gone != gone || !slices.Equal(c.Notes, notes) {
		w.t.Fatalf("got %+v\nwant deploy %q, gone %q, notes %q", c, deploy, gone, notes)
	}
}

func TestTheRunsOwnKillIsNoChange(t *testing.T) {
	w := watch(t, nil)
	w.expect("", "")
	w.remove("a")
	w.expect("", "")
	w.add(pod("a2", false, true))
	w.expect("", "")
	w.remove("a2") // not by the run: it kills once
	w.expect("", "", "pod a2 was removed by somebody else")
	w.expect("", "")
}

func TestADeployIsNoticedBeforeItsPodsAre(t *testing.T) {
	for name, change := range map[string]func(*corev1.PodTemplateSpec){
		"a new image": func(p *corev1.PodTemplateSpec) { p.Spec.Containers = []corev1.Container{{Name: "svc", Image: "pay:2"}} },
		"a restart": func(p *corev1.PodTemplateSpec) {
			p.Annotations = map[string]string{"kubectl.kubernetes.io/restartedAt": "now"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := watch(t, nil)
			w.expect("", "")
			change(&w.d.Spec.Template)
			w.saveDeployment()
			w.expect("Deployment/pay is being rolled out", "")
		})
	}
}

func TestScalingIsNoDeployAndExplainsThePodsThatGo(t *testing.T) {
	w := watch(t, nil)
	w.scale(2)
	w.expect("", "", "the desired replicas of Deployment/pay went from 3 to 2")
	w.remove("b")
	w.expect("", "")
	w.remove("c") // one more than was scaled down
	w.expect("", "", "pod c was removed by somebody else")
	w.scale(4)
	w.expect("", "", "the desired replicas of Deployment/pay went from 2 to 4")
}

func TestARolloutFromBeforeTheRunCountsOnceItReplacesPods(t *testing.T) {
	w := watch(t, func(w *watched) {
		w.d.Status.Replicas, w.d.Status.UpdatedReplicas = 3, 1
		w.saveDeployment()
	})
	w.expect("", "") // it may be stuck since last week
	w.remove("b")
	w.expect("Deployment/pay was already being rolled out", "")
}

func TestAnotherVersionNextToTheOldOneIsADeploy(t *testing.T) {
	w := watch(t, nil)
	yes := true
	w.must(w.cs.AppsV1().Deployments("payments").Create(w.ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "pay-canary", Namespace: "payments"}}, metav1.CreateOptions{}))
	w.must(w.cs.AppsV1().ReplicaSets("payments").Create(w.ctx, &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "canary-rs", Namespace: "payments",
		OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "pay-canary", Controller: &yes}}}}, metav1.CreateOptions{}))
	p := pod("canary", true, true)
	p.OwnerReferences[0].Name = "canary-rs"
	w.add(p)
	w.expect("Deployment/pay-canary was added", "")
}

func TestTheSameVersionInstalledAgainIsADeploy(t *testing.T) {
	w := watch(t, nil)
	w.must(nil, w.cs.AppsV1().Deployments("payments").Delete(w.ctx, "pay", metav1.DeleteOptions{}))
	w.d.UID = "another"
	w.must(w.cs.AppsV1().Deployments("payments").Create(w.ctx, w.d, metav1.CreateOptions{}))
	w.expect("Deployment/pay was deleted and created again", "")
}

func TestADeletedTargetIsGone(t *testing.T) {
	w := watch(t, nil)
	now := metav1.Now()
	n := ns(true)
	n.DeletionTimestamp = &now
	w.must(w.cs.CoreV1().Namespaces().Update(w.ctx, n, metav1.UpdateOptions{}))
	w.expect("", "namespace payments was deleted") // the deletion takes a while
	w.must(nil, w.cs.CoreV1().Namespaces().Delete(w.ctx, "payments", metav1.DeleteOptions{}))
	w.expect("", "namespace payments was deleted")

	w = watch(t, nil)
	w.must(nil, w.cs.AppsV1().Deployments("payments").Delete(w.ctx, "pay", metav1.DeleteOptions{}))
	w.expect("", "Deployment/pay was deleted")
}

func TestOneOfTwoWorkloadsDeletedIsADeploy(t *testing.T) {
	yes := true
	w := watch(t, func(w *watched) {
		w.must(w.cs.AppsV1().StatefulSets("payments").Create(w.ctx, &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "payments"}}, metav1.CreateOptions{}))
		p := pod("old-0", true, true)
		p.OwnerReferences = []metav1.OwnerReference{{Kind: "StatefulSet", Name: "old", Controller: &yes}}
		w.add(p)
	})
	w.expect("", "")
	w.must(nil, w.cs.AppsV1().StatefulSets("payments").Delete(w.ctx, "old", metav1.DeleteOptions{}))
	w.expect("StatefulSet/old was deleted", "")
}

func TestAnEvictionIsToldOnceAndIsNoDeploy(t *testing.T) {
	w := watch(t, nil)
	now := metav1.Now()
	drained := func(p *corev1.Pod) {
		p.DeletionTimestamp = &now
		p.Status.Conditions = append(p.Status.Conditions, corev1.PodCondition{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: "EvictionByEvictionAPI"})
	}
	w.change("b", drained)
	w.change("c", func(p *corev1.Pod) { p.Status.Phase, p.Status.Reason = corev1.PodFailed, "Evicted" })
	w.change("a", drained) // the pod of the run: whoever checks the fault tells
	w.expect("", "", "pod b was evicted (EvictionByEvictionAPI)", "pod c failed (Evicted)")
	w.expect("", "")
	w.remove("b")
	w.add(pod("b2", true, true))
	w.expect("", "")
}

func TestWithoutTheRightToReadWorkloadsTheRunGoesOn(t *testing.T) {
	w := watch(t, func(w *watched) {
		w.fail = func(_, resource string) error {
			if resource == "deployments" {
				return apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "", nil)
			}
			return nil
		}
	})
	w.expect("", "")
	w.remove("b")
	w.expect("", "", "pod b was removed by somebody else")
}

func TestAClusterThatDoesNotAnswerIsAnErrorAndNoChange(t *testing.T) {
	w := watch(t, nil)
	for _, down := range []string{"namespaces", "deployments", "pods"} {
		w.fail = func(_, resource string) error {
			if resource == down || down == "namespaces" {
				return errors.New("connection refused")
			}
			return nil
		}
		if c, err := w.ask(w.ctx); err == nil || !strings.Contains(err.Error(), "connection refused") || c.Deploy+c.Gone != "" || len(c.Notes) > 0 {
			t.Fatalf("%s: %+v, %v", down, c, err)
		}
	}
	w.fail = nil
	w.remove("b")
	w.expect("", "", "pod b was removed by somebody else")
}
