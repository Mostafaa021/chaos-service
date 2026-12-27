# 24 · Chaos Mesh faults

🟧 Adapter + 🟨 Integration + 🟪 Test code · Go, `k8s.io/client-go` (dynamic client), Chaos Mesh 2.8.10 · [`internal/plugins/injector/chaosmesh`](../../internal/plugins/injector/chaosmesh), [`examples/kubernetes`](../../examples/kubernetes), [`examples/server`](../../examples/server) · 45 min · [back to the guide](README.md)

## Role

Six faults on Kubernetes pods that chaosctl can't make itself: **lose packets, slow network, cut off from a service, failed name lookup, busy processor, full memory**. chaosctl keeps every decision: who may run it, which pods, how long, when to stop. Chaos Mesh only applies the fault and undoes it.

Together with it come a list of services and of allowed faults per environment, which the web app shows, and a second agent for the local cluster.

If you drop it, testers keep pod kill, container stop and slow connections.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §32.9](../design.md#329-chaos-mesh-through-chaosctl) | What the cluster showed before the code was written, and what follows from it |
| 2 | [kinds.go:58](../../internal/plugins/injector/chaosmesh/kinds.go#L58) | The six faults: parameters, limits, and what the object asks for. They differ in nothing else |
| 3 | [ResolvePods](../../internal/plugins/injector/kubernetes/podkill.go#L116) and [VerifyReady](../../internal/plugins/injector/kubernetes/podkill.go#L356) | Shared with pod kill: one opt-in rule for every fault on pods |
| 4 | [Resolve](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L124), [refusePartition](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L162), [memoryTooTight](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L187) | Which pods can't be chosen, and why |
| 5 | [Inject](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L229) ★ | One object per pod, by exact name, with a time limit. Done only when Chaos Mesh says so |
| 6 | [CheckActive](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L334) ★ | Also looks at the pod, because Chaos Mesh goes on saying "injected" after it was replaced |
| 7 | [remove](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L378) ★, [Sweep](../../internal/plugins/injector/chaosmesh/chaosmesh.go#L445) | Deleted is not undone: it waits until the object is gone, and never takes the finalizer off |
| 8 | [FaultsIn](../../internal/safety/config.go#L330), [KubernetesService](../../internal/safety/config.go#L255), [admission](../../internal/safety/admission.go#L88) | An environment can only narrow the general list. Server and agent both check |
| 9 | [Registry](../../internal/wiring/wiring.go#L30) | Passes the services and the longest run to the plugins |
| 10 | [the service list](../../web/src/app/pages/editor.ts#L851), [serviceOf](../../web/src/app/core/experiment-form.ts#L92) | The app stores namespace and labels, never the service's name, so an experiment means the same if the list changes |
| 11 | [docker-compose.cluster.yml](../../examples/server/docker-compose.cluster.yml), [cluster-agent.mjs](../../scripts/cluster-agent.mjs), [rbac.yaml](../../examples/kubernetes/rbac.yaml) | The cluster's agent: no Docker socket, no admin rights |
| 12 | [cluster_test.go](../../test/e2e/cluster_test.go#L245) | Measures the effect on the pods, not only the status |

## How it works

```mermaid
flowchart TD
    A["Resolve: pods of the service"] --> B{"namespace opted in?<br/>pod ready, with a controller?"}
    B -- no --> R["Rejected or Skipped"]
    B -- yes --> C["blast radius picks the pods"]
    C --> D["intent stored"]
    D --> E["Inject: one object per pod<br/>name chaos-RUN-HASH, label run ID,<br/>time limit = longest run + 5 min"]
    E --> F{"AllInjected?"}
    F -- "not within 30 s" --> G
    F -- yes --> H["every tick: object still active,<br/>same pod, container not restarted?"]
    H -- lost --> G
    H -- "time over, abort, kill switch" --> G["Rollback: delete the object"]
    G --> I{"gone?"}
    I -- yes --> J["Verify: as many ready pods as before"]
    I -- "no, after 5 tries" --> K["NeedsManualIntervention<br/>with the steps"]
    K -- "Chaos Mesh is back,<br/>Retry rollback" --> G
```

Start it locally, next to the stack of [22](22-server-packaging.md). The kind cluster and Chaos Mesh come first ([design §32.7](../design.md#327-kubernetes-on-kind), [§32.8](../design.md#328-phase-3-lab-k6-and-chaos-mesh)).

```powershell
kubectl --context kind-chaos apply -f examples/kubernetes/prometheus.yaml -f examples/kubernetes/demo.yaml
```

```powershell
node scripts/cluster-agent.mjs
```

Set `CHAOS_CLUSTER_AGENT_TOKEN` in `examples/server/.env`, then:

```powershell
docker compose -f examples/server/docker-compose.yml -f examples/server/docker-compose.cluster.yml up -d --build --wait
```

The end-to-end suite (about 25 minutes). Stop the demo mesh first:

```powershell
docker compose -f examples/mesh/docker-compose.yml stop
```

```powershell
$env:E2E_SUITE = "cluster"; go test -tags e2e -timeout 60m -count=1 -v ./test/e2e/
```

## Review checklist

- [ ] `guardrails.maxDuration` also decides how long a forgotten fault can live: that plus 5 minutes. Is 15 minutes acceptable where you will use it?
- [ ] The agent may create, read and delete three kinds of objects in the opted-in namespace, and can't change one. Does your cluster team accept [rbac.yaml](../../examples/kubernetes/rbac.yaml)?
- [ ] Chaos Mesh itself has far more rights than the agent (its daemon is privileged on every node). That is a decision about the cluster, not about chaosctl.
- [ ] A new fault is one entry in `kinds` and one name in the app's [words.ts](../../web/src/app/core/words.ts).

## Metrics

The faults have no metrics of their own. The checks of `payment-service` and how to run them by hand: [prometheus.md](../prometheus.md#the-cluster).

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | A partition also changes the network of the other service, but only the target is locked. With `maxConcurrentRuns` above 1, another run could hit that service at the same time | **Accept** while each environment runs one at a time; lock both before raising it |
| 2 | Chaos Mesh stresses the first container of a pod, so memory stress checks the limit of that one only | **Accept**: the usual layout |
| 3 | Chaos Mesh is installed cluster-wide ([18](18-phase3-lab.md#open-points), point 3) | **Decide** before a shared cluster |
| 4 | The access file of the cluster's agent is valid for 30 days | **Accept** for the local lab: run the script again |
| 7 | A deploy or a deleted namespace during the run | **Done**: [38](38-changes-during-a-run.md) |
| 5 | A fault on `payment-service` doesn't spread, because no other service calls it there | **Done**: the 10 services run there too ([25](25-mesh-on-kind.md)) |
| 6 | Memory stress close to the limit can get its own process killed. Chaos Mesh doesn't notice, so the run goes on without the pressure | **Accept**: leave some room, as the example does (100 MB of 256 MiB) |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestEveryFaultAsksForOnePodWithATimeLimit` | Each fault asks for the right thing, for exactly the chosen pod, with a time limit |
| `TestParamsOutsideTheLimitsAreRefused` | Limits, unknown services, typos |
| `TestMemoryStressNeedsAPodWithRoomBelowItsLimit`, `TestPartitionNeedsTheOtherServiceToOptInToo` | What can't be chosen |
| `TestFaultThatIsNotAppliedInTimeIsAnErrorWithTheReason`, `TestNothingIsInjectedWithoutATimeLimitOrIntoAnotherPod` | No fault that has no end or hits the wrong pod |
| `TestLostFaultIsNoticed`, `TestRestartedContainerLosesStressButNotNetworkFaults` | A fault that is gone is never reported as active |
| `TestRollbackWorksTwiceAndWithoutUndoData`, `TestRollbackFailsWhileChaosMeshHoldsTheObject`, `TestRollbackInADeletedNamespace` | The promise to undo, and honesty when that fails |
| `TestClusterThatDoesNotAnswerIsUnknownNotClean` | No answer is not "clean" |
| `TestSweepFindsARunByIDAloneAndLeavesOthers`, `TestSweepLooksOnlyWhereTheRunWorked`, `TestSweepWithoutARecordIsOnlyCleanAfterSearchingTheWholeCluster`, `TestSweepIsToldWhereTheRunWorked`, `TestRunWithoutARecordIsSweptAtItsTarget` | Cleanup without undo data, and without a record |
| `TestForbiddenPodsOfANamespaceThatIsNotOptedIn` | The tester reads "not opted in", not "forbidden" |
| `TestEnvironmentCanOnlyNarrowTheAllowedFaults`, `TestKubernetesServicesNeedNameNamespaceAndSelector`, `TestExampleConfigs` | Settings |
| `pages.spec.ts`, `fault-fields.spec.ts` | The app offers only the environment's faults, and its services by name |
| e2e C01–C16, C25, C26 | [Scenario catalogue §16](../scenarios.md#16-chaos-mesh-faults-on-the-cluster) |

## Decision

**Keep.** It brings the faults testers ask for first, and the rules around them are the ones every other fault has.
