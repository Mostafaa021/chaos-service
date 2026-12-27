# 38 · Changes at the target during a run

🟥 Core + 🟧 Adapter · Go, `k8s.io/client-go`, Angular · [`changes.go`](../../internal/plugins/injector/kubernetes/changes.go), [`runner.go`](../../internal/runner/runner.go), [`chaosmesh.go`](../../internal/plugins/injector/chaosmesh/chaosmesh.go) · ~350 lines · 25 min · [back to the guide](README.md)

## Role

A run notices when **somebody else** changes the service that it tests: a deploy, a deleted namespace, an eviction, scaling. A deploy ends the run without a verdict, a deleted target ends it with an error, and everything smaller is written into the report.

If you drop it, a deploy in the wrong minute looks like a weakness of the service (`Failed`), or a run passes although half of it measured another version.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §16](../design.md#16-environment-changes-during-a-run) | What counts as what, and why |
| 2 | [ChangeWatcher](../../internal/plugins/plugin.go#L103) | Optional, like the check of the fault. The runner knows nothing about Kubernetes |
| 3 | [WatchChanges](../../internal/plugins/injector/kubernetes/changes.go#L36) | What is remembered before the fault. The chosen pods are left out: what happens to them is the run's own doing |
| 4 | [look](../../internal/plugins/injector/kubernetes/changes.go#L99) ★ | The comparison: first deleted, then deployed, then the pods |
| 5 | [leaving](../../internal/plugins/injector/kubernetes/changes.go#L75) | How an eviction differs from a removed pod |
| 6 | [readWorkload](../../internal/plugins/injector/kubernetes/podkill.go#L228) | Replicas, template, and whether old pods are still being replaced |
| 7 | [watchOthers](../../internal/runner/runner.go#L696) ★, and [its place in the loop](../../internal/runner/runner.go#L540) | Before the check of the fault, because a deploy also removes the pod with the fault |
| 8 | [the verdict](../../internal/runner/runner.go#L343) ★ | What broke before the change still counts |
| 9 | [remove](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L378) ★ | The rollback in a namespace that is being deleted |

## How it works

```mermaid
sequenceDiagram
    participant R as Runner
    participant W as look (changes.go)
    participant K as Kubernetes API
    R->>K: pods, workloads and their templates, before the fault
    loop every tick
        R->>W: what changed?
        W->>K: namespace, workloads, pods
        alt deleted
            W-->>R: Gone → undo → Error
        else new version, restart, second version
            W-->>R: Deploy → undo → Inconclusive
        else scaled, evicted, removed
            W-->>R: notes, each once
            R->>R: check the fault, then measure
        end
    end
    R->>W: once more after the recovery
```

## Review checklist

- [ ] Is a restart (`kubectl rollout restart`) a deploy for you too? Every pod is replaced, so here it is.
- [ ] Is scaling only a note? It changes how much load one copy gets, but the same version still answers.
- [ ] A deploy during the recovery ends the run without a verdict, even if everything had passed until then. Too strict?
- [ ] A new fault on pods must have `WatchChanges`. `TestEveryFaultOnPodsNoticesADeploy` in `internal/wiring` checks it.

## Metrics

None. It asks the Kubernetes API, not Prometheus: per tick one request for the namespace, one per workload and one for the list of pods.

## Code review

High effort, 2026-12-24. Every finding is fixed: [CR85–CR86](README.md#code-review-findings-on-the-changes-during-a-run-cr85cr86).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | Only the pods of the target are watched. A deploy of **another** service, on which it depends, is not noticed | Accepted: the tool doesn't know who depends on whom. The person who reads the result does |
| 2 | An eviction that is over between two ticks (5 seconds) is reported as "removed by somebody else" | Accepted: it says that something happened, and when |
| 3 | A search for the traffic limit doesn't notice a deploy | It sends traffic to an address, and doesn't know the pods behind it. Worth adding if it happens to you |
| 4 | A namespace that needs more than about 90 seconds to go ends a Chaos Mesh run with "Needs attention", although its fault goes with it | Accepted: nobody can look into a namespace without rights, so the tool must not claim that it is clean. **Retry rollback** settles it |
| 5 | A deploy doesn't wait for a run | Optional, [request flow 5.15](../request-flows.md#515-deploy-pipeline-checks-the-target-lock) |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestADeployIsNoticedBeforeItsPodsAre`, `TestAnotherVersionNextToTheOldOneIsADeploy`, `TestTheSameVersionInstalledAgainIsADeploy`, `TestARolloutFromBeforeTheRunCountsOnceItReplacesPods` | Every kind of deploy |
| `TestTheRunsOwnKillIsNoChange`, `TestScalingIsNoDeployAndExplainsThePodsThatGo` | What is not a deploy |
| `TestADeletedTargetIsGone`, `TestOneOfTwoWorkloadsDeletedIsADeploy` | Deleted, all or one of two |
| `TestAnEvictionIsToldOnceAndIsNoDeploy` | Evictions, by an API call or by the node |
| `TestWithoutTheRightToReadWorkloadsTheRunGoesOn`, `TestAClusterThatDoesNotAnswerIsAnErrorAndNoChange` | Missing rights and no answer never end a run |
| `changes_test.go` in `internal/runner` | The verdict for each, a break before the deploy, a change during the recovery, an abort |
| `TestRollbackInADeletedNamespace`, `TestTheseFaultsNoticeADeployToo` | Chaos Mesh faults, and rights that go with the namespace |
| `TestEveryFaultOnPodsNoticesADeploy` | No fault on pods is forgotten |
| `pages.spec.ts`, `TestSummaryTellsWhatElseChanged` | The notes in the app and in the summary |
| e2e N03–N05, C25, C26 | A real drain, rollout and deletion ([scenarios §3.4](../scenarios.md#34-when-recovery-goes-wrong), [§16](../scenarios.md#16-chaos-mesh-faults-on-the-cluster)) |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. In a shared test environment deploys happen all day, and a wrong "Failed" costs the trust in every right one.
