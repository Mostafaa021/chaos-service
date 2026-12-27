# 10 · Kubernetes pod-kill injector

🟧 Adapter · Go, `k8s.io/client-go` v0.37 · [`internal/plugins/injector/kubernetes`](../../internal/plugins/injector/kubernetes) · ~390 lines · [back to the guide](README.md)

## Role

Fault type `kubernetes.pod-kill`: **remove pods** picked by label in an opted-in namespace, as far as their disruption budget allows it. Their controller (Deployment, StatefulSet…) recreates them. This is the fault most teams on Kubernetes will run first: "if one of my pods dies, do users notice?"

If your applications run on Kubernetes, this is the **mandatory** fault adapter. It has unit tests on the client-go fake clientset and end-to-end scenarios on real `kind` clusters. It has not run on staging yet.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [client.go](../../internal/plugins/injector/kubernetes/client.go) | `NewClient`: kubeconfig → **context allow-list** → refuse anything else (e.g. prod) before any API call |
| 2 | [podkill.go:34-63](../../internal/plugins/injector/kubernetes/podkill.go#L34) | Params: `gracePeriodSeconds` 0–300 (default 0) |
| 3 | [podkill.go:69-248](../../internal/plugins/injector/kubernetes/podkill.go#L69) | `Resolve`: namespace opt-in label, pods by selector, **bare pods excluded**, `readyBefore` snapshot, and the workloads behind the pods with their desired replicas (`workloadOf`, `desiredReplicas`) |
| 4 | [leaveProtected](../../internal/plugins/injector/kubernetes/podkill.go#L84) ★ | Which pods a disruption budget protects now. [Design §8.1](../design.md#81-disruption-budgets) says why it looks, although Kubernetes decides |
| 5 | [podkill.go:305-341](../../internal/plugins/injector/kubernetes/podkill.go#L305) | `Inject`: evict with a **UID precondition**. A refusal by a disruption budget is `ErrRefused`, everything else an error |
| 6 | [podkill.go:343-381](../../internal/plugins/injector/kubernetes/podkill.go#L343) | `Rollback` is a no-op; `Verify` waits until ready pods ≥ `readyBefore`, lowered by any scale-down during the run |
| 7 | [podkill_test.go](../../internal/plugins/injector/kubernetes/podkill_test.go) | 9 tests with the fake clientset. `evicts` teaches it what an eviction does |

## How it works

```mermaid
sequenceDiagram
    participant C as chaosctl
    participant K as kube-apiserver (staging)
    participant D as Deployment controller
    C->>C: kube context "staging" in allowed list? else refuse
    C->>K: GET namespace payments → label chaos.company/enabled=true?
    C->>K: LIST pods -l app=payments
    K-->>C: 3 pods, 3 ready, all owned by a ReplicaSet
    C->>K: GET the Deployment behind them → 3 replicas wanted
    C->>K: LIST disruption budgets → one of the 3 may go now
    Note over C: readyBefore = 3, blast radius picks payments-7d9-abc
    C->>K: EVICT pod payments-7d9-abc<br/>gracePeriod 0, precondition uid=…
    alt the budget allows no more
        K-->>C: 429 → stop: Skipped, or Inconclusive if a pod is gone already
    end
    K->>D: pod gone
    D->>K: create payments-7d9-xyz
    loop Verify until recovery.within
        C->>K: LIST pods → ready count, GET Deployment → scaled down meanwhile?
    end
    Note over C: 3 ready again → restored
```

Safety details:

1. **Context allow-list.** The environment lists allowed kube contexts. If the kubeconfig's context (or `--kube-context`) isn't listed, the client is never created.
2. **Namespace opt-in**, not pod opt-in. The namespace owner decides once for the whole namespace.
3. **Bare pods are excluded.** A pod with no controller would not come back.
4. **UID precondition.** If the pod was already replaced by a new pod with the **same name** (StatefulSets do this), the eviction fails instead of killing the new one.
5. **Disruption budgets.** The owner of a service says how many pods must stay. A protected pod is no target, and Kubernetes checks it again at the kill ([design §8.1](../design.md#81-disruption-budgets)).
6. **No rollback needed.** The controller *is* the rollback. `Verify` checks it happened by counting ready pods.

## Review checklist

- [ ] What RBAC does chaosctl need? `get namespaces`; in opted-in namespaces `list pods`, `create pods/eviction` and `list poddisruptionbudgets`. And `get` on the workloads behind the pods. No `delete pods`: it would pass over a budget. They are written down in [rbac.yaml](../../examples/kubernetes/rbac.yaml): does your cluster team accept them?
- [ ] Should opt-in also be possible per Deployment (a label on the workload), not only per namespace?
- [ ] `Verify` counts ready pods matching the selector. If an HPA scales down during the run, the bar is lowered by as much (G2). Without `get` on the workloads it can't be. Acceptable?
- [ ] A protected service can't be tested with this fault, also not on purpose. Is asking its owner to lower the budget the right way?
- [ ] Is `gracePeriodSeconds: 0` the right default (a crash), or should it be the pod's own grace period (a normal eviction)?

## Open points

> **Update 2026-12-11:** point 1 is fixed (real runs on kind). Gaps G2 (scale-down → false Failed) and G3 (unreachable API → Inconclusive) were fixed here: [Gaps G1–G4](README.md#gaps-from-the-scenario-catalogue-g1g4).

> **Update 2026-12-22:** the lookup of the pods and the check afterwards ([podkill.go](../../internal/plugins/injector/kubernetes/podkill.go)) are now shared with the Chaos Mesh faults ([24](24-chaosmesh-injector.md)).

> **Update 2026-12-24:** a deploy, a deleted namespace or an eviction during the run is noticed, for pod kill and the Chaos Mesh faults: [38](38-changes-during-a-run.md).

> **Update 2026-12-24:** point 2 is fixed. Pods are evicted, and disruption budgets count ([design §8.1](../design.md#81-disruption-budgets)). Whoever gave an account its rights before has to apply [rbac.yaml](../../examples/kubernetes/rbac.yaml) again; the Helm chart does it with the next upgrade.

1. **Never run against a real cluster.** The fake clientset doesn't enforce RBAC, preconditions, finalizers or PodDisruptionBudgets. *Severity: high, before real use.* **Suggestion:** run [`examples/experiments/kubernetes-pod-kill.yaml`](../../examples/experiments/kubernetes-pod-kill.yaml) once on staging, or on a local `kind` cluster, before any team relies on it.
2. **PodDisruptionBudgets are not consulted.** Deleting a pod directly bypasses PDBs (only the eviction API respects them). The blast radius and `minHealthyRemaining` protect instead. Do you want to use the eviction API, so PDBs apply too?
3. **No way to pass over a budget.** A real crash doesn't ask for one. *Accepted:* on a shared cluster the owner decides. If you need it, it belongs in the settings of an environment, not in an experiment.
4. **A budget that lets fewer pods go than the experiment wants** ends the run after the first kill, without a verdict. The tool doesn't lower the number by itself, because the result would answer another question than the one that was asked.

The code review of the disruption budgets had two findings, both fixed: [CR87–CR88](README.md#code-review-findings-on-the-disruption-budgets-cr87cr88).

## Tests that prove it

| Test | Proves |
|---|---|
| `TestResolveAndKill` | Ready/opted-in detection, bare pod excluded, eviction, verify |
| `TestAProtectedPodIsNoTarget` | No budget, one may go, none may go, a budget of another app, two budgets |
| `TestABudgetRefusesTheKill` | Kubernetes refuses at the kill, also when the agent may not read budgets. A busy API or a missing right is no refusal, and the missing right is named |
| `TestNeverADifferentPodWithTheSameName` | The UID precondition |
| `TestNamespaceNotOptedIn` | No namespace label → every pod not opted in → Rejected |
| `TestForbiddenPodsOfANamespaceThatIsNotOptedIn` | No rights in a namespace that is not opted in → "not opted in", not "forbidden" (CR39) |
| `TestMissingNamespaceHasNoTargets` | Missing namespace → no targets → Error |
| `TestScaleDownDuringRunLowersTheBar` | A scale-down during the run is not a failed recovery (G2) |
| `TestVerifyUnreachableAPIIsPlatformUnavailable` | An unreachable API is "unknown", not "not recovered" (G3) |

End to end: D02 and D09 of the [cluster suite](16-e2e-suite.md) kill a pod through the server. N01 and N02 ([nodes_test.go](../../test/e2e/nodes_test.go)) use a cluster with several nodes: a pod of a DaemonSet comes back on its own node, and a node that fails during the run ends in `Failed`. N03–N05 change the target during a run ([38](38-changes-during-a-run.md)). N06 and N07 use a real disruption budget. D01 asks the cluster for the rights of the agent: it may evict pods, and not delete them. P01–P05 ([pods_test.go](../../test/e2e/pods_test.go)) are the basic cases on one cluster: a kill, a namespace that is not opted in, the wrong cluster, a killed `chaosctl` with its cleanup, and the account of `rbac.yaml`.

## Decision

**Keep. Mandatory if you run on Kubernetes,** proven on kind. Before real use, run it once on staging with the real RBAC.
