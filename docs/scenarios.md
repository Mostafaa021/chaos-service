# Chaos Service — Scenario Catalogue

Every case the chaos service handles today, from the command line (`chaosctl`) or through its server, and the ones it does not handle yet. Each case lists the setup, what the tool does, the result (status and exit code) and how well it is proven.

The cases come from the code and the tests, not from the plan. When a case is only expected and has never been run, the **Proof** column says so. To see *how* the tool works, read [design.md](design.md). To see *who uses it and how*, read [components.md §8](components.md#8-how-people-use-it-scenarios-and-request-flows).

## Contents

1. [How to read this](#1-how-to-read-this)
2. [The gates every run passes](#2-the-gates-every-run-passes)
3. [Kubernetes — killing pods](#3-kubernetes--killing-pods)
4. [Docker — stopping and pausing containers](#4-docker--stopping-and-pausing-containers)
5. [Disturbed connections to a dependency (Toxiproxy)](#5-disturbed-connections-to-a-dependency-toxiproxy)
6. [Killing or slowing a dependency — the mesh, service by service](#6-killing-or-slowing-a-dependency--the-mesh-service-by-service)
7. [Metrics and steady state](#7-metrics-and-steady-state)
8. [Admission and guardrails](#8-admission-and-guardrails)
9. [Experiment file mistakes](#9-experiment-file-mistakes)
10. [Aborts, crashes and cleanup](#10-aborts-crashes-and-cleanup)
11. [Storage](#11-storage)
12. [Not supported yet](#12-not-supported-yet)
13. [Gaps found while writing this (fixed)](#13-gaps-found-while-writing-this-fixed)
14. [Phase 3 lab: k6 and Chaos Mesh](#14-phase-3-lab-k6-and-chaos-mesh)
15. [The server and its agents](#15-the-server-and-its-agents)
16. [Chaos Mesh faults on the cluster](#16-chaos-mesh-faults-on-the-cluster)
17. [A fault under extra traffic](#17-a-fault-under-extra-traffic)
18. [How much traffic a service can take](#18-how-much-traffic-a-service-can-take)
19. [The watchdog](#19-the-watchdog)
20. [Teams and approvals](#20-teams-and-approvals)
21. [Time windows](#21-time-windows)
22. [Messages in Microsoft Teams](#22-messages-in-microsoft-teams)
23. [The tool in a cluster](#23-the-tool-in-a-cluster)
24. [Results and audit log](#24-results-and-audit-log)
25. [Safety rules in the app](#25-safety-rules-in-the-app)
26. [Schedules and random experiments](#26-schedules-and-random-experiments)
27. [Several clusters](#27-several-clusters)
28. [Pipelines](#28-pipelines)

---

## 1. How to read this

**Result** is the run's final status and `chaosctl`'s exit code:

| Status | Exit | Meaning |
|---|---|---|
| `Passed` | 0 | The fault was applied, the system stayed within its steady state, and it recovered in time. |
| `DryRun` | 0 | `--dry-run`: the tool showed what it would hit and touched nothing. |
| `Failed` | 1 | A real finding: an abort rule fired, the steady state broke, or the system did not recover. |
| `Skipped` | 2 | It was not safe to run (already unhealthy, too few healthy replicas). Nothing was touched. |
| `Cancelled` | 2 | Stopped (Ctrl+C) before anything was injected. |
| `Rejected` | 2 | Not allowed: not opted in, over a guardrail, wrong environment, or the target is busy. Nothing was touched. |
| `Inconclusive` | 2 | The fault was rolled back, but the evidence can't be trusted (metrics lost, user abort). |
| `Error` | 3 | The tool, the query or the setup is broken. If anything was applied, it was rolled back. |
| `NeedsManualIntervention` | 4 | Rollback failed or the fault is still active. The run prints the exact commands to fix it. |

**Proof** says how far a case has been exercised:

| Mark | Meaning |
|---|---|
| ✅ e2e N | Passes in the docker-compose end-to-end suite, scenario N ([design §32.4](design.md#324-end-to-end-suite), [reports](reports/)) |
| ✅ e2e C*N* | Passes in the cluster suite, scenario C*N* ([§16](#16-chaos-mesh-faults-on-the-cluster)) |
| ✅ e2e N0*N* | Passes on a cluster with several nodes, scenario N0*N* ([nodes_test.go](../test/e2e/nodes_test.go)) |
| ✅ e2e P0*N* | Passes on one cluster that is there already, scenario P0*N* ([pods_test.go](../test/e2e/pods_test.go), [design §32.7](design.md#327-kubernetes-on-kind)) |
| ✅ e2e J0*N* | Passes in a real Jenkins, scenario J0*N* ([jenkins_test.go](../test/e2e/jenkins_test.go), [design §17.5](design.md#175-proven-in-a-real-jenkins)) |
| 🔬 lab | Run by hand with the Phase 3 lab tools (Chaos Mesh, k6), **not through chaosctl**, with before / during / after evidence ([§14](#14-phase-3-lab-k6-and-chaos-mesh)) |
| 🧪 unit | Covered by a unit test (named in the row) |
| 📄 code | Follows from the code. Never run on purpose. |
| ⚠️ | Works, but the result can be misleading, or it was never tried |
| 🚫 | Not supported. The row names the phase that adds it. |

**13 faults exist today**, these seven and [six through Chaos Mesh](#16-chaos-mesh-faults-on-the-cluster):

| Fault | Target | What it does | Undo |
|---|---|---|---|
| `kubernetes.pod-kill` | pods by label, in one namespace | Deletes pods; their controller makes new ones | Nothing to undo; the tool waits until as many pods are ready as before |
| `docker.container-stop` | containers by label | `mode: stop` stops them; `mode: pause` freezes them | Start or unpause, then remove the run's marker volume |
| `toxiproxy.latency` | one Toxiproxy proxy (one dependency) | Adds latency, with optional jitter, to the connections through it | Delete the toxic named `chaos-<runID>-<fault>-until-<end time>`. The same for the four below |
| `toxiproxy.timeout` | the same | Loses every request: the caller waits for an answer that never comes | |
| `toxiproxy.reset-peer` | the same | Cuts every connection: the caller gets an error at once | |
| `toxiproxy.bandwidth` | the same | Lets only so many kilobytes per second through | |
| `toxiproxy.slicer` | the same | Sends the answer in small pieces, with pauses | |

---

## 2. The gates every run passes

Every case below goes through this flow. Which gate stops a run decides its result.

```mermaid
flowchart TD
  A[chaosctl run exp.yaml] --> V{File valid?}
  V -- "mistakes in it" --> VR[Rejected 2<br/>every mistake listed]
  V -- "unreadable or<br/>unknown field" --> VE[Error 3]
  V -- yes --> ID{Idempotency key<br/>already used?}
  ID -- yes --> IDR[Return the earlier run<br/>nothing new happens]
  ID -- no --> AD{Admission:<br/>env, kube context, fault allowed,<br/>params, guardrails}
  AD -- no --> R1[Rejected 2]
  AD -- yes --> KS{"Kill switch off?<br/>(not asked in a dry run)"}
  KS -- no --> R0[Rejected 2<br/>KILL_SWITCH_ACTIVE]
  KS -- yes --> LK{"Target lock free?<br/>(not asked in a dry run)"}
  LK -- no --> R2[Rejected 2<br/>TARGET_BUSY]
  LK -- yes --> PC{Pre-check:<br/>steady state healthy now?}
  PC -- no data / metrics down --> E1[Error 3<br/>nothing injected]
  PC -- unhealthy --> S1[Skipped 2]
  PC -- healthy --> BR{Targets and blast radius}
  BR -- none matched --> E2[Error 3]
  BR -- none opted in --> R3[Rejected 2]
  BR -- none ready /<br/>min healthy not kept --> S2[Skipped 2]
  BR -- ok --> DR{--dry-run?}
  DR -- yes --> D0[DryRun 0]
  DR -- no --> IN[Save intent, then inject<br/>target by target]
  IN --> OB[Observe:<br/>sample every interval]
  OB --> RB[Roll back — always]
  RB -- rollback failed --> N4[NeedsManualIntervention 4]
  RB -- ok --> VF[Verify recovery]
  VF --> VD[Passed 0 · Failed 1 ·<br/>Inconclusive 2 · Error 3 · NMI 4]
```

A `--dry-run` skips the kill switch and the lock, because it changes nothing. The same gates apply to a run started through the server, which adds a queue and checks admission again when an agent takes the run ([§15](#15-the-server-and-its-agents)).

Two rules apply to every fault:

- **Nothing is touched before the rollback record is saved.** If the store can't save it, the run ends as `Error` and nothing is injected.
- **Every path after injection goes through rollback.** That includes abort rules, lost metrics, Ctrl+C and partial injection.

---

## 3. Kubernetes — killing pods

Fault `kubernetes.pod-kill`. Parameter `gracePeriodSeconds` takes 0 to 300 (default 0 = kill at once).

A pod is **eligible** only when all of these hold:

- its namespace has the label `chaos.company/enabled=true`;
- a controller owns it (a ReplicaSet/Deployment, StatefulSet, DaemonSet or Job);
- it is Running and Ready, and not already being deleted;
- its disruption budget, if it has one, allows a removal now.

The tool **evicts** each pod, so that disruption budgets count ([design §8.1](design.md#81-disruption-budgets)), and with a **UID precondition**, so it never removes a different pod that has the same name. Rollback has nothing to undo. Verification waits until at least as many pods are ready as before (`readyBefore`), within `recovery.within`. If the owner scales the workload down during the run, that bar drops by the same amount.

Example experiments: [payment-pod-kill.yaml](../examples/kubernetes/experiments/payment-pod-kill.yaml), [not-opted-in.yaml](../examples/kubernetes/experiments/not-opted-in.yaml), [kubernetes-pod-kill.yaml](../examples/experiments/kubernetes-pod-kill.yaml).

### 3.1 Killing pods — the normal cases

| # | Case | Setup | What chaosctl does | Result | Proof |
|---|---|---|---|---|---|
| K1 | Kill 1 of 3 replicas | Deployment ×3, `count: 1, minHealthyRemaining: 2` | Deletes one random pod (seeded); the ReplicaSet makes a new one; waits until 3 are ready | `Passed` 0 if error rate held | ✅ e2e P01 |
| K2 | Kill a percentage | ×4, `percent: 50, minHealthyRemaining: 1` | ceil(4 × 50%) = 2 pods deleted | `Passed`/`Failed` by metrics | 🧪 `TestBlastRadiusOutcomes` |
| K3 | Percentage above the guardrail | `percent: 80` with `maxBlastRadiusPercent: 50` | Refused before touching anything | `Rejected` 2 `GUARDRAIL_EXCEEDED` | 🧪 `TestAdmit` |
| K4 | Large deployment, percent mode | ×20, `percent: 50`, `maxTargets: 3` | 10 would be hit; capped at 3; logs "blast radius capped by guardrail maxTargets=3" | as metrics say | 🧪 `TestMaxTargetsCapsPercentMode`, `TestMaxTargetsCapsEveryMode` |
| K5 | Asking for more than is safe | ×3, `count: 3, minHealthyRemaining: 2` | Lowers the count to 3 − 2 = 1 | as metrics say | 🧪 `TestMinHealthyWinsOverBlastRadius` |
| K6 | Single replica, safe setting | ×1, `minHealthyRemaining: 1` | 1 − 1 = 0 safe targets | `Skipped` 2 | 🧪 `TestBlastRadiusOutcomes` (same rule as ✅ e2e 08 on Docker) |
| K7 | Single replica, `minHealthyRemaining: 0` | ×1 | One target always stays healthy unless `allowFullOutage` (refused today); the reason says so | `Skipped` 2 | 🧪 `TestZeroMinHealthyIsNotAFullOutage` (fixed gap G1) |
| K8 | No blast radius in the file | — | Default: 1 target, keep 1 healthy | as metrics say | 🧪 |
| K9 | Graceful kill | `gracePeriodSeconds: 30` | Pod gets SIGTERM and up to 30s to stop, like a rolling update | as metrics say | 📄 code |
| K10 | Same seed, same pods | `seed` from the run / Jenkins | The same pods are picked every time, so the run can be reproduced | — | 🧪 `TestSameSeedSameTargets` |
| K11 | Two runs on different targets | e.g. payments and orders at once | Allowed: the locks are per target | — | 📄 code |
| K12 | Two runs on the same target | Same env + namespace + selector | The second is refused at once; it never waits | `Rejected` 2 `TARGET_BUSY` | 🧪 `TestLock` (✅ e2e 17 on Toxiproxy, same lock code) |

### 3.2 What gets excluded

| # | Case | What chaosctl does | Result | Proof |
|---|---|---|---|---|
| K13 | Namespace not opted in | Every pod is excluded with the reason "namespace … not labelled" | `Rejected` 2 `TARGET_NOT_OPTED_IN` | ✅ e2e P02, 🧪 `TestNamespaceNotOptedIn` |
| K14 | Namespace does not exist | No targets | `Error` 3 "selector matched no targets" | 🧪 `TestMissingNamespaceHasNoTargets` |
| K15 | Selector matches no pods (a typo) | No targets | `Error` 3 | 🧪 |
| K16 | Some pods not ready | Those pods are excluded; the rest are counted as healthy | as metrics say | 🧪 `TestResolveAndKill` |
| K17 | No pod ready | — | `Skipped` 2 "no opted-in target can be hit: pod not ready" | 🧪 `TestBlastRadiusOutcomes`, `TestSaysWhyNoTargetCanBeHit` |
| K18 | Bare pod (no controller) | Excluded: "it would not come back" | `Skipped` 2 if it was the only one | 🧪 `TestResolveAndKill` |
| K19 | Pod already being deleted | Counts as not ready, so excluded | — | 📄 code |
| K20 | Pod deleted by someone else between selection and kill | The eviction returns NotFound, which counts as done | as metrics say | 📄 code |
| K21 | StatefulSet pod recreated with the same name but a new UID before the kill | The UID precondition refuses; nothing wrong is deleted | `Error` 3 (partial injection, rolled back) | 🧪 `TestNeverADifferentPodWithTheSameName` |
| K31 | A disruption budget needs every healthy pod | All pods are excluded, and the reason names the budget and its numbers. A dry run says it, too | `Skipped` 2, no pod touched | ✅ e2e N06, 🧪 `TestAProtectedPodIsNoTarget` |
| K50 | A disruption budget lets fewer pods go than the experiment wants | Kubernetes refuses the next eviction. The run ends: fewer pods were hit than planned. Those that went come back by themselves | `Inconclusive` 2 "only 1 of 2 targets could be hit" | ✅ e2e N07, 🧪 `TestARefusedTargetIsNotHit` |
| K51 | Two disruption budgets select the same pod | Kubernetes never evicts such a pod, so it is excluded | `Skipped` 2 if it is so for all | 🧪 `TestAProtectedPodIsNoTarget` |
| K52 | The budget changes between the choice and the kill, or the agent may not read budgets | Kubernetes refuses at the kill, and nothing was changed | `Skipped` 2 | 🧪 `TestABudgetRefusesTheKill`, `TestARefusedTargetIsNotHit` |

### 3.3 Which controllers

| # | Workload | Behaviour | Proof |
|---|---|---|---|
| K22 | Deployment / ReplicaSet | New pod with a new name; readiness is counted by selector | ✅ e2e P01 |
| K23 | StatefulSet | The same pod name returns, with its volume. Restarts can be slow (ordered), so set `recovery.within` generously | 📄 code |
| K24 | DaemonSet | The pod is recreated on the same node; the pods on the other nodes are untouched | ✅ e2e N01 |
| K25 | Job / CronJob pods | Eligible (a controller owns them), but the Job may count the deleted pod as a failure against its `backoffLimit`. Don't target Jobs | ⚠️ not tested |
| K26 | Static / mirror pods | The kubelet recreates them; never tried | ⚠️ not tested |

### 3.4 When recovery goes wrong

| # | Case | What chaosctl does | Result | Proof |
|---|---|---|---|---|
| K27 | The replacement pod never gets ready (crash loop, bad image, no node capacity) | Waits `recovery.within`, then reports "1/2 pods ready" | `Failed` 1 — a real finding | 🧪 `TestSlowRecoveryFails` (generic) |
| K28 | Pods come back, but error rate stays high | Waits for both targets and metrics | `Failed` 1 "did not recover within …" | 🧪 `TestRecoveryWaitsForTargets` |
| K29 | Someone scales the deployment down during the run (3 → 2) | The bar drops from 3 to 2 ready pods; the reason notes "desired replicas went from 3 to 2". Needs `get` on the workloads ([rbac.yaml](../examples/kubernetes/rbac.yaml)); without it the old bar stays. The report names the change | as metrics say | 🧪 `TestScaleDownDuringRunLowersTheBar` (fixed gap G2), `TestScalingIsNoDeployAndExplainsThePodsThatGo` |
| K30 | A rollout (new image, changed setting, restart) during the run | Noticed at the next tick, before its first pod is replaced. The run ends and undoes its fault: what it would measure is not evidence. If a check had failed before, it stays `Failed` | `Inconclusive` 2 "a deploy happened during the run" | ✅ e2e N04, 🧪 `TestADeployIsNoticedBeforeItsPodsAre`, `TestABreakBeforeTheDeployStaysAFailure` |
| K32 | Node fails during the run, and its pod has no other place | The replacement stays Pending; the reason says "1/2 pods ready" | `Failed` 1 after `recovery.within` | ✅ e2e N02 |
| K44 | The namespace or the Deployment is deleted during the run | The run ends and doesn't wait for a recovery | `Error` 3 "the target was deleted" | ✅ e2e N05, 🧪 `TestADeletedTargetIsGone` |
| K45 | A node is emptied during the run (`kubectl drain`), or somebody deletes other pods | The run goes on, and the report lists every pod that went | as metrics say | ✅ e2e N03, 🧪 `TestAnEvictionIsToldOnceAndIsNoDeploy` |
| K46 | A rollout began before the run and goes on | It counts as a deploy as soon as it replaces a pod. A rollout that is stuck changes nothing | `Inconclusive` 2 | 🧪 `TestARolloutFromBeforeTheRunCountsOnceItReplacesPods` |
| K47 | A canary or a second version starts next to the old one, with the same labels | Its pods get a part of the requests, so it counts as a deploy | `Inconclusive` 2 | 🧪 `TestAnotherVersionNextToTheOldOneIsADeploy` |
| K48 | The agent may not read the workloads (`get deployments`) | A deploy can't be noticed. Everything else works | as metrics say | 🧪 `TestWithoutTheRightToReadWorkloadsTheRunGoesOn` |
| K49 | The same version is removed and installed again (`helm uninstall`, `helm install`) between two looks | Its ID is another one, so it counts as a deploy | `Inconclusive` 2 | 🧪 `TestTheSameVersionInstalledAgainIsADeploy` |

### 3.5 Cluster access

| # | Case | What chaosctl does | Result | Proof |
|---|---|---|---|---|
| K33 | Kube context not in the environment's `contexts` list (e.g. you're pointed at prod) | Checked at admission, before anything else | `Rejected` 2 `ENV_NOT_ALLOWED` | ✅ e2e P03, 🧪 `TestAdmitKubeContext` |
| K34 | `--kube-context` flag | Used instead of the kubeconfig's current context, then checked as above | — | ✅ e2e P03 |
| K35 | Current context changed after a crash | `cleanup` uses the context saved in the run record, not today's | `cleanup` exit 0 | ✅ e2e P04 |
| K36 | Missing RBAC to read namespaces or list pods | Fails while resolving targets | `Error` 3, nothing injected | 📄 code |
| K37 | Missing RBAC to evict pods, for example an account made before 2026-12-24 | The eviction fails, and the log names the file with the rights | `Error` 3 "partial injection", rolled back | 🧪 `TestABudgetRefusesTheKill`, `TestPartialInjectionRollsBackAppliedOnes` (generic) |
| K38 | API server unreachable at start | Fails while resolving targets | `Error` 3, nothing injected | 📄 code |
| K39 | API server unreachable during verification | Recovery can't be measured | `Inconclusive` 2 | 🧪 `TestVerifyUnreachableAPIIsPlatformUnavailable`, `TestPlatformUnreachableDuringVerifyIsInconclusive` (fixed gap G3) |
| K40 | Running inside the cluster (the Jenkins agent pod) | ServiceAccount kubeconfig with the minimum RBAC ([rbac.yaml](../examples/kubernetes/rbac.yaml)) | `Passed` 0, JUnit + JSON written | ✅ e2e P05 with that account, ✅ e2e D02 inside a cluster |

### 3.6 Crashes during a pod kill

| # | Case | What happens | Proof |
|---|---|---|---|
| K41 | `chaosctl` is killed after deleting pods | The controller recreates them anyway; nothing stays broken. The record stays open, and the target lock is kept | ✅ e2e P04 |
| K42 | `chaosctl cleanup --all --force` after the crash | Checks the pods are ready again and closes the record | ✅ e2e P04 |
| K43 | Ctrl+C during observation | Stops, "rolls back" (nothing to do), still checks recovery | 🧪 `TestUserAbortDuringObservationRollsBack` (✅ e2e 14 on Toxiproxy) |

---

## 4. Docker — stopping and pausing containers

Fault `docker.container-stop`. Parameters:

- `mode`: `stop` (the default; the process exits) or `pause` (the process freezes, and connections hang);
- `stopTimeoutSec`: 0 to 300 (default 0 = SIGKILL at once).

A container is **eligible** when it has the label `chaos.company/enabled=true`, is running, and is `healthy` (if it has a health check).

Before it stops a container, the tool creates a **marker volume** labelled with the run ID and the container. That lets `cleanup` find and restart the container even if the run record is lost. Rollback starts or unpauses the container, then removes the marker.

Example experiments: [mesh-inventory-stop.yaml](../examples/experiments/mesh-inventory-stop.yaml), [mesh-orders-stop.yaml](../examples/experiments/mesh-orders-stop.yaml), [mesh-catalog-stop.yaml](../examples/experiments/mesh-catalog-stop.yaml), [mesh-pricing-pause.yaml](../examples/experiments/mesh-pricing-pause.yaml), [mesh-payments-stop.yaml](../examples/experiments/mesh-payments-stop.yaml), [mesh-gateway-stop.yaml](../examples/experiments/mesh-gateway-stop.yaml).

### 4.1 Normal cases

| # | Case | Setup | What chaosctl does | Result | Proof |
|---|---|---|---|---|---|
| D1 | Stop 1 of 2 — Java | `inventory`, `percent: 50, minHealthyRemaining: 1` | Stops one; the other keeps serving; starts it again on rollback | `Passed` 0 | ✅ e2e 04 |
| D2 | Stop 1 of 2 — .NET | `orders` | as D1 | `Passed` 0 | ✅ e2e 05 |
| D3 | Stop 1 of 2 — Node.js | `catalog` | as D1 | `Passed` 0 | ✅ e2e 06 |
| D4 | Pause 1 of 2 — Go | `pricing`, `mode: pause` | Freezes one. Callers that hit it hang until their timeout, so errors rise more than with a stop | `Failed` 1 (the expected finding), unpaused afterwards | ✅ e2e 07 |
| D5 | Single replica, safe setting | `payments` ×1, `minHealthyRemaining: 1` | Nothing safe to hit | `Skipped` 2 | ✅ e2e 08 |
| D6 | Single replica, `minHealthyRemaining: 0` | `payments` ×1 | Refuses a full outage: "hitting all of them is a full outage, which needs allowFullOutage" | `Skipped` 2 | 🧪 + live dry run (fixed gap G1) |
| D7 | Graceful stop | `stopTimeoutSec: 10` | SIGTERM, then up to 10s before SIGKILL | as metrics say | 📄 code |
| D8 | Bad parameters | `mode: kill` or `stopTimeoutSec: 900` | Refused | `Rejected` 2 `INVALID_PARAMS` | 🧪 `TestValidateParams` |
| D9 | Big service, percent mode | ×10, `percent: 50`, `maxTargets: 3` | Capped at 3 | as metrics say | 🧪 `TestMaxTargetsCapsEveryMode` |

> **About flaky results:** D1 failed once (15% error rate, limit 10%) while a kind cluster was using the same machine. With one of two replicas stopped, some calls still go to the stopped one until Docker DNS stops returning it. So keep the thresholds a little generous, and don't run the mesh beside other heavy workloads. See [design §32.6](design.md#326-lesson-from-the-polyglot-mesh-the-test-harness-can-be-the-bottleneck).

### 4.2 What gets excluded

| # | Case | Result | Proof |
|---|---|---|---|
| D10 | Container not labelled `chaos.company/enabled=true` (the `gateway`) | `Rejected` 2 `TARGET_NOT_OPTED_IN` | ✅ e2e 11 |
| D11 | Container exited, or health check says `unhealthy` / `starting` | Excluded ("container exited", "running (unhealthy)"); `Skipped` 2 if none are left | 🧪 `TestResolveEligibility` |
| D12 | Selector labels match nothing | `Error` 3 "selector matched no targets" | 🧪 |

### 4.3 When things go wrong

| # | Case | What chaosctl does | Result | Proof |
|---|---|---|---|---|
| D13 | Rollback starts it, then the service crashes again | There's no marker any more, so this isn't the tool's fault still being active: it waits, then reports no recovery | `Failed` 1 | 🧪 `TestCrashAfterRestartIsNotStillFaulty` |
| D14 | Container still down **with** its marker, or still paused, after rollback | The fault is still active | `NeedsManualIntervention` 4, prints `docker start/unpause … && docker volume rm …` | 🧪 `TestStillFaultyAfterRollbackNeedsManualIntervention` |
| D15 | Docker daemon unreachable during rollback | Retries 5× with backoff, then gives up | `NeedsManualIntervention` 4 + manual steps | 🧪 `TestRollbackFailureNeedsManualIntervention` |
| D16 | Docker daemon unreachable at start | Fails while resolving targets | `Error` 3, nothing injected | 📄 code |
| D16a | Docker daemon unreachable while verifying recovery | Recovery can't be measured | `Inconclusive` 2 | 🧪 `TestVerifyTellsUnreachableFromGone` (fixed gap G3) |
| D17 | Someone removes or recreates the container during the run (`docker compose up`) | Rollback can't find the old container ID | `NeedsManualIntervention` 4; check the new container by hand | 📄 code |
| D18 | Restart policy `always` / `unless-stopped` | Docker doesn't restart a container that was stopped on purpose, so the fault holds until rollback. (After a daemon restart, `always` containers do come back on their own.) | as metrics say | 📄 code |
| D18a | Someone `docker start`s (or removes) the stopped container mid-run | Noticed at the next observation tick; observation stops, rollback runs | `Inconclusive` 2 | ✅ e2e 19, 🧪 `TestCheckActiveNoticesRestartedContainer` |
| D19 | Containers managed by Swarm or another orchestrator | The orchestrator may replace a stopped task; use the Kubernetes fault instead | — | 🚫 not supported |

### 4.4 Crashes during a stop

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| D20 | `chaosctl` killed while a container is stopped | The container **stays stopped**. The record says "fault may be active"; the lock is kept | `runs` shows it | ✅ e2e 18 |
| D21 | `chaosctl cleanup --run-id … --force` (record exists) | Starts the container, removes the marker, closes the record | `cleanup` 0 | 🧪 + ✅ e2e 15 (on Toxiproxy) |
| D22 | Record **lost** too (another machine, deleted state dir) | `cleanup --run-id R --fault docker.container-stop --env mesh` finds the marker volumes by run ID and restarts the container | "1 swept", `cleanup` 0 | ✅ e2e 18, 🧪 `TestSweepRestoresFromRunIDAlone` |
| D23 | Lost record, `--env` left out, several environments configured | Refuses: "give --env" | `cleanup` 3 | ✅ e2e 18 |
| D23a | Lost record, typo in `--fault` (`docker.container_stop`) | Refuses: "unknown fault type"; nothing is swept or saved, so the corrected command still works | `cleanup` 3 | ✅ e2e 18, 🧪 `TestLostRecordRejectsUnknownFault` (code review CR1) |
| D24 | Sweep run a second time | Nothing left | "0 swept", `cleanup` 0 | ✅ e2e 18 |

---

## 5. Disturbed connections to a dependency (Toxiproxy)

### 5.1 Slow: `toxiproxy.latency`

Each dependency is reached **through a Toxiproxy proxy**, so slowing the proxy slows every caller of that dependency. Parameters:

| Param | Default | Allowed | Effect |
|---|---|---|---|
| `proxy` | — | a proxy listed in the environment's `toxiproxy.proxies` | Which dependency |
| `latencyMs` | — | 1 to 60000 | Added delay |
| `jitterMs` | 0 | 0 to `latencyMs` | Random ± spread |
| `toxicity` | 1.0 | (0, 1] | Share of **connections** affected. This is the only way to limit blast radius: the experiment may not set `blastRadius` |
| `stream` | `downstream` | `upstream` / `downstream` | Delay the response (downstream) or the request (upstream) |

The toxic is named `chaos-<runID>-latency-until-<end time>`, so a sweep finds it by run ID alone, and the watchdog by its end time.

| # | Case | Setup | What chaosctl does | Result | Proof |
|---|---|---|---|---|---|
| L1 | Slow **optional** dependency | `reviews` +latency; callers fall back (`X-Degraded`) | Degraded but no errors | `Passed` 0 | ✅ e2e 02 |
| L2 | Slow **critical** dependency, slower than the caller waits (`orders`: 1200 ms) | `payments` +2000ms | Callers time out → 503 → abort rule fires after 10s → rollback | `Failed` 1 | ✅ e2e 03 |
| L3 | Critical dependency, slow but under the timeout | e.g. +300ms | No errors; p99 rises. Fails only if a latency check is set | as metrics say | 📄 code |
| L4 | An outage made with latency | `latencyMs` above every caller's timeout | Every call through the proxy times out. [`toxiproxy.timeout`](#52-no-answer-cut-narrow-in-pieces) says the same more clearly | `Failed` if it matters | ✅ e2e 03 |
| L5 | Jitter | `latencyMs: 500, jitterMs: 400` | Delay varies from 100 to 900ms, so some calls time out and some don't | as metrics say | 🧪 `TestLatencyLifecycle` |
| L6 | Partial | `toxicity: 0.3` | About 30% of new connections are slowed | as metrics say | 🧪 |
| L7 | `toxicity: 0` | — | Refused (not silently 100%) | `Rejected` 2 `INVALID_PARAMS` | 🧪 `TestValidateParams` |
| L8 | `blastRadius` set on a latency experiment | — | Refused: "acts on a single target" | `Rejected` 2 | 🧪 `TestAdmit` |
| L9 | Proxy not opted in for the environment | — | Refused before anything is touched | `Rejected` 2 `TARGET_NOT_OPTED_IN` | 🧪 `TestNotOptedInAndMissing` |
| L10 | Proxy does not exist | — | No target to hit | `Error` 3 "selector matched no targets" | 🧪 `TestNotOptedInAndMissing` |
| L11 | Proxy disabled | — | Not ready | `Skipped` 2 | 📄 code |
| L12 | Toxic already there (inject retried after a timeout) | — | Toxiproxy answers 409; counted as done | — | 📄 code |
| L13 | Two runs on the same proxy | — | Second refused | `Rejected` 2 `TARGET_BUSY` | ✅ e2e 17 |
| L14 | Toxiproxy unreachable during rollback | — | Retries, then gives up | `NeedsManualIntervention` 4 with a `curl -X DELETE …` step | 🧪 `TestRollbackFailureNeedsManualIntervention` (generic) |
| L15 | `chaosctl` crashes with a toxic on | — | The latency stays. `cleanup` removes it, even with the record lost (by name prefix) | `cleanup` 0 | ✅ e2e 15, 🧪 `TestSweepRemovesOnlyThisRun` |
| L16 | Toxiproxy restarts during the run | — | Toxics live in memory, so the restart removes the fault (and drops every connection). Noticed at the next tick; a break seen after the fault was last confirmed is not evidence | `Inconclusive` 2 | 🧪 `TestCheckActiveNoticesLostToxic`, `TestBreakAfterFaultLostIsNotEvidence`; run live (fixed gap G4) |
| L16b | Toxiproxy is still restarting when an **abort rule** fires (the dropped connections spike the error rate) | — | Each tick checks the fault before sampling. The breach began at a tick that could not confirm the fault, so it is not evidence; the reason names why ("could not check … connection refused") | `Inconclusive` 2 | 🧪 `TestAbortWhileFaultUnconfirmedIsNotEvidence` (code review CR3) |
| L16a | Toxiproxy unreachable while verifying recovery | — | Recovery can't be measured | `Inconclusive` 2 | 🧪 `TestCheckActiveNoticesLostToxic` (fixed gap G3) |
| L17 | Dependency used by many callers (e.g. `users`) | — | Every caller is slowed at once; use `toxicity` to limit it | as metrics say | 📄 code |
| L18 | Latency on Kubernetes | — | Works if Toxiproxy runs in the cluster and the callers are pointed at it. Native network faults: [§16](#16-chaos-mesh-faults-on-the-cluster) | — | 📄 never tried |

### 5.2 No answer, cut, narrow, in pieces

Four more faults on the same proxies. `proxy` and `toxicity` work as above, and everything about the target, the rollback, a crash and the watchdog (L6–L17) is the same code. What each one does to a caller, measured: [design §8.2](design.md#82-disturbed-connections).

| Fault | Param | Default | Allowed | Effect |
|---|---|---|---|---|
| `toxiproxy.timeout` | `closeAfterMs` | 0 | 0 to 60000 | When the connection is closed; 0 = when the fault ends |
| | `stream` | `upstream` | `upstream` / `downstream` | Lose the request, or the answer (see T3) |
| `toxiproxy.reset-peer` | `afterMs` | 0 | 0 to 60000 | When it is cut; 0 = at once |
| `toxiproxy.bandwidth` | `rateKBps` | — | 1 to 100000 | Kilobytes per second that get through |
| `toxiproxy.slicer` | `pieceBytes` | — | 1 to 65536 | Average size of a piece |
| | `variationBytes` | 0 | 0 to `pieceBytes` − 1 | Pieces are so much larger or smaller |
| | `pauseMs` | 0 | 0 to 1000 | Pause after each piece |

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| T1 | A **critical** dependency never answers: `payments` | `orders` waits its 1.2 s for each call, then answers 503. The abort rule fires | `Failed` 1 | ✅ e2e 24 |
| T2 | The connections to an **optional** dependency are cut: `reviews` | Every caller falls back at once, nobody gets slower | `Passed` 0 | ✅ e2e 25 |
| T3 | `timeout` with `stream: downstream`, and a service that closes its connection after each answer | The caller doesn't wait: it gets an error at once | as metrics say | 📄 measured by hand ([design §8.2](design.md#82-disturbed-connections)) |
| T4 | A narrow line: `payments` at 1 KB per second | `orders` gets about 0.1 s slower. Nobody notices | `Passed` 0 | ✅ e2e 26 |
| T5 | Answers in small pieces: `payments`, 20 bytes every 40 ms | `orders` needs more than 0.5 s, **without one error**. Only the check of the response time finds it | `Failed` 1 | ✅ e2e 27 |
| T6 | A number out of its limits, not a whole one, or a parameter of another fault | Refused, and names it | `Rejected` 2 `INVALID_PARAMS` | 🧪 `TestWrongParamsOfTheOtherKinds` |
| T7 | The run is killed while a connection is cut | The watchdog removes the cut after its end time | `cleanup` 0 | ✅ e2e 22, 🧪 `TestAnyFaultFindsWhatTheOthersLeft` |

---

## 6. Killing or slowing a dependency — the mesh, service by service

The demo mesh ([examples/mesh](../examples/mesh)) is ten services in four stacks. Every call goes through Toxiproxy, and each call is either **critical** (`!`: a failure gives the caller a 503) or **optional** (`?`: a failure gives a fallback, 200 with `X-Degraded`). Callers give up after **800ms** (`UPSTREAM_TIMEOUT`).

```mermaid
flowchart LR
  LG[loadgen] --> GW[gateway · Go ×1]
  GW -- "!" --> US[users · .NET ×1]
  GW -- "!" --> CA[catalog · Node ×2]
  GW -- "!" --> OR[orders · .NET ×2]
  GW -. "?" .-> RV[reviews · Node ×1]
  CA -- "!" --> PR[pricing · Go ×2]
  CA -- "!" --> IN[inventory · Java ×2]
  CA -. "?" .-> RV
  PR -. "?" .-> US
  PR -. "?" .-> IN
  OR -- "!" --> PA[payments · Java ×1]
  OR -- "!" --> IN
  OR -- "!" --> SH[shipping · .NET ×1]
  OR -. "?" .-> NO[notifications · Go ×1]
  OR -. "?" .-> RV
  PA -- "!" --> US
  PA -. "?" .-> NO
  PA -. "?" .-> RV
  IN -. "?" .-> SH
  US -. "?" .-> NO
  SH -. "?" .-> NO
  RV -. "?" .-> US
```

Solid arrows are critical calls; dotted arrows are optional. "Who feels it" follows the arrows backwards, up to the `gateway`, which is where the steady state is measured.

| Dependency | Replicas | Called by (critical / optional) | Stop or pause 1 replica | Slow it past 800ms | Proof |
|---|---|---|---|---|---|
| `users` | 1 | gateway!, payments! / pricing?, reviews? | `Skipped` (single replica) | Gateway errors at once → `Failed` | 📄 expected |
| `catalog` | 2 | gateway! | `Passed`: the other replica serves | gateway errors → `Failed` | ✅ e2e 06 (stop) |
| `pricing` | 2 | catalog! | Stop: like catalog. **Pause** → `Failed` (calls hang until timeout) | catalog → gateway errors → `Failed` | ✅ e2e 07 (pause) |
| `inventory` | 2 | catalog!, orders! / pricing? | `Passed` | **Two** critical paths fail → `Failed` quickly | ✅ e2e 04 (stop) |
| `orders` | 2 | gateway! | `Passed` | gateway errors → `Failed` | ✅ e2e 05 (stop) |
| `payments` | 1 | orders! | `Skipped` (single replica) | orders → gateway errors → `Failed` | ✅ e2e 08 (stop), ✅ e2e 03 (latency) |
| `shipping` | 1 | orders! / inventory? | `Skipped` | Critical for orders → `Failed`; inventory only degrades | 📄 expected |
| `notifications` | 1 | — / users?, orders?, payments?, shipping? | `Skipped` | Only optional callers → degraded, `Passed` | 📄 expected |
| `reviews` | 1 | — / gateway?, catalog?, orders?, payments? | `Skipped` | Only optional callers → `Passed` | ✅ e2e 02 (latency) |
| `gateway` | 1 | (entry point) | `Rejected`: not opted in on purpose | no proxy in front of it | ✅ e2e 11 |

What this teaches:

- **The same fault gives different results on a critical call and an optional one.** Compare L1 with L2 (the same latency fault, `Passed` vs `Failed`). That is the point of the tool: it shows which dependencies really have a fallback.
- **One slow shared dependency hurts more than one dead replica.** Stopping 1 of 2 `inventory` passes; slowing `inventory` breaks two critical paths at once.
- **Pause is harsher than stop.** A stopped container refuses connections at once, so callers fail fast. A paused one makes callers wait the full timeout (D4 vs D1).
- **Single-replica services can't be stopped safely.** To prove a dependency can be lost entirely, use latency above the timeout (L4) instead. It is rolled back the same way, and no container is lost.
- **Killing a dependency's pods on Kubernetes** is the same `kubernetes.pod-kill` fault pointed at the dependency's selector, with the steady state measured at the caller. The kind demo has only `payment-service`, so this has not been run against a caller graph (📄).

---

## 7. Metrics and steady state

The tool reads Prometheus. **An empty result is never treated as zero.**

| # | Case | What chaosctl does | Result | Proof |
|---|---|---|---|---|
| M1 | Query returns nothing at pre-check (a typo, or no traffic) | Stops; explains that empty is never zero | `Error` 3, nothing injected | ✅ e2e 10, 🧪 `TestPrecheckEmptyQueryIsErrorNotZero` |
| M2 | Prometheus down at pre-check | Retries 3× (2s, 4s), then stops | `Error` 3, nothing injected | 🧪 `TestPrecheckMetricsDownRetriesThenError` |
| M3 | System already unhealthy before the run | Doesn't make it worse | `Skipped` 2 | ✅ e2e 09, 🧪 `TestPrecheckUnhealthySkips` |
| M4 | Query returns several series | Asks you to aggregate ("aggregate it to one, e.g. sum(...)") | `Error` 3 | 🧪 `TestQuery` |
| M5 | Query returns NaN or ±Inf (0/0 with no traffic) | Counted as no data | gap during observation; `Error` at pre-check | 🧪 `TestQuery` |
| M6 | PromQL syntax error | — | `Error` 3 | 🧪 `TestQuery` |
| M7 | One sample out of bounds, no `for:` | The hypothesis breaks at once | `Failed` 1 | 🧪 `TestHypothesisBrokenWithoutAbortRuleFails` |
| M8 | Short blip, with `for: 20s` on the check | Ignored unless it stays out of bounds for 20s | `Passed` 0 | 🧪 `TestSteadyStateForToleratesShortBlip` |
| M9 | Abort rule breached for its `for:` | Stops observing at once and rolls back early | `Failed` 1 | ✅ e2e 03, 🧪 `TestAbortRuleFiresAndFails` |
| M10 | A few samples missing (fewer than `maxGaps` in a row) | Keeps going; the report counts the gaps | `Inconclusive` 2 (gaps make the result untrustworthy) | 🧪 |
| M11 | Metrics lost for `maxGaps` samples in a row | "blind, aborting"; rolls back | `Inconclusive` 2 | ✅ e2e 13, 🧪 `TestMetricsLostMidRunAbortsInconclusive` |
| M12 | Metrics missing during verification | Can't tell whether it recovered | `Inconclusive` 2 | 🧪 `TestRecoveryUnmeasurableIsInconclusive` |
| M13 | Recovery slower than `recovery.within` | — | `Failed` 1 "did not recover within …" | 🧪 `TestSlowRecoveryFails` |
| M14 | Try the queries without injecting | `chaosctl query exp.yaml` runs every check once: 0 = all in bounds, 1 = out of bounds, 3 = no data | — | tested by hand ([prometheus.md](prometheus.md)) |
| M15 | Error-rate query written as `errors / total` with zero errors | Returns *nothing* (no 5xx series), not 0 → M1 | Write `(sum(rate(…5xx…)) or vector(0)) / sum(rate(…))` | [design §32.5](design.md#325-lesson-from-the-first-live-run-write-error-rate-queries-for-zero-errors) |

---

## 8. Admission and guardrails

These checks run before anything is touched. Every refusal is `Rejected` (exit 2), with a code, unless noted.

| # | Case | Code | Proof |
|---|---|---|---|
| A1 | Environment not in `chaosctl.yaml` | `ENV_NOT_ALLOWED` | 🧪 `TestAdmit` |
| A2 | Kube context not allowed for the environment | `ENV_NOT_ALLOWED` | ✅ e2e P03, 🧪 |
| A3 | Fault not in `guardrails.allowedFaults` (e.g. pod-kill in an env that allows only latency) | `FAULT_NOT_ALLOWED` | 🧪 `TestAdmit` |
| A4 | Unknown fault type | `INVALID_PARAMS` | 🧪 |
| A5 | Fault and `target.kind` don't match (pod-kill on `kind: docker`) | `INVALID_PARAMS` | 🧪 |
| A6 | Bad fault parameters | `INVALID_PARAMS` | 🧪 per plugin |
| A7 | `duration` longer than `maxDuration` (1h vs 10m) | `GUARDRAIL_EXCEEDED` | ✅ e2e 12 |
| A8 | `percent` above `maxBlastRadiusPercent` | `GUARDRAIL_EXCEEDED` | 🧪 |
| A9 | `count` above `maxTargets` | `GUARDRAIL_EXCEEDED` | 🧪 |
| A10 | `allowFullOutage: true` | `GUARDRAIL_EXCEEDED` (not allowed yet) | 🧪 |
| A11 | `blastRadius` on a single-target fault (latency) | `INVALID_PARAMS` | 🧪 |
| A12 | Target locked by a running run | `TARGET_BUSY` | ✅ e2e 17 |
| A13 | Target locked by a run that crashed with a fault possibly active, even after the lock's TTL | Still `TARGET_BUSY` until `cleanup` succeeds | 🧪 `TestExpiredLockTakeoverRespectsHolderState` |
| A14 | Lock expired and its run is finished or dead with nothing active | Taken over | 🧪 same test |
| A15 | Same `--idempotency-key` twice (a Jenkins retry) | The second call returns the first run's result; nothing runs again | ✅ e2e 16 |
| A17 | The kill switch is on (someone pressed **stop everything** on the server that shares this SQL Server storage) | `KILL_SWITCH_ACTIVE`, naming who pressed it and why | 🧪 `TestKillSwitchStopsTheCLIToo` |
| A16 | `--dry-run`: full checks, shows the targets, injects nothing (not a refusal: `DryRun` 0) | — | ✅ e2e 01, 🧪 `TestDryRunInjectsNothing` |

---

## 9. Experiment file mistakes

`chaosctl validate` and `chaosctl run` list **every** mistake at once, and run nothing. Both exit 2 (`run` says `Rejected (INVALID_PARAMS)`). A file that can't be read as an experiment at all (broken YAML, an unknown field, no such file) stops at that first problem: `validate` exits 2, `run` exits 3. Each line below is a check in [load.go](../internal/experiment/load.go), covered by `internal/experiment` tests.

| Area | Checks |
|---|---|
| Header | `apiVersion: chaos/v1`, `kind: Experiment`, `metadata.name` required; unknown fields are refused (strict YAML) |
| Target | `environment` required; `target.kind` must be `kubernetes`, `docker` or `toxiproxy`; Kubernetes needs `namespace` and `selector`; Docker needs `selector` |
| Fault | `fault.type` required. `spec.load`: a peak above the normal rate, and a rush of at most two thirds of the duration |
| Time | `duration` > 0; `observation.interval` 1s to 30s (it is also the heartbeat); `observation.maxGaps` ≥ 1; `recovery.within` ≥ 0 |
| Blast radius | `mode` = `count` or `percent`; count ≥ 1; percent 1 to 100; `minHealthyRemaining` ≥ 0 |
| Steady state | At least one check; names unique; `query` required; `min` or `max` required; `for` ≥ 0 and shorter than `duration` (otherwise it could never fail) |
| Abort rules | `ref` must name a steady-state check; `min` or `max`; `for` ≥ 0 and shorter than `duration` (otherwise it could never fire) |

---

## 10. Aborts, crashes and cleanup

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| R1 | Ctrl+C during observation | Rolls back, then checks recovery (up to `recovery.within`) | `Inconclusive` 2 | ✅ e2e 14 |
| R2 | Ctrl+C during injection | Stops injecting; rolls back what was applied | `Inconclusive` 2 | 📄 code |
| R3 | Ctrl+C before injection | Nothing touched | `Cancelled` 2 | 📄 code |
| R4 | Ctrl+C **twice** | Forced exit; the fault may stay; prints "run chaosctl cleanup --all" | exit 4 | 📄 code |
| R5 | Jenkins aborts the build (SIGTERM), without a server | Same as Ctrl+C; the `post { aborted }` block runs `cleanup`. With a server: [PL6](#28-pipelines) | as R1 | 📄 ([Jenkinsfile.local](../examples/jenkins/Jenkinsfile.local)) |
| R6 | Process killed (`kill -9`, agent lost) | Fault stays; the record says "fault may be active"; the lock is kept | `runs` shows it | ✅ e2e 15, 18 |
| R7 | `cleanup` while the run looks alive (heartbeat < 60s) | Skipped with a message; `--force` overrides. The heartbeat comes once per `observation.interval`, which is capped at 30s, so a live run never looks dead | `cleanup` 2 | 🧪 `TestHeartbeatIntervalFitsStaleAfter` (code review CR2) |
| R8 | `cleanup` of a run left in `NeedsManualIntervention`, target now clean | Rolls back what it can, then checks each target (`Verify`). The record's result becomes `Inconclusive` ("was NeedsManualIntervention; rolled back by chaosctl cleanup"), and the locks are released | `cleanup` 0 | 🧪 `TestCleanupKeepsNMIWhileTargetStillFaulty` |
| R8a | Same, but the target is **still faulty** (or can't be checked) | Stays `NeedsManualIntervention`; prints the manual steps; keeps the lock | `cleanup` 4 | 🧪 `TestCleanupKeepsNMIWhileTargetStillFaulty` (code review CR5) |
| R9 | Some targets injected, then one fails | Rolls back the applied ones | `Error` 3 "partial injection" | 🧪 `TestPartialInjectionRollsBackAppliedOnes` |
| R10 | An inject call times out ("maybe applied") | Kept as an intent; rollback is tried anyway (idempotent) | `Error` 3 | 📄 code |
| R11 | Rollback fails 5× | Prints the manual steps | `NeedsManualIntervention` 4 | 🧪 `TestRollbackFailureNeedsManualIntervention` |
| R12 | `chaosctl runs` | Lists the newest 50, flags "(fault may be active — run cleanup)", and says how to get older ones (`--before ID`) | 0 | ✅ e2e 28, 🧪 `TestRunsShowsPagesAndHidesNothingUrgent` |
| R12a | A run that was killed long ago isn't on the page | It is named below the list: a page hides nothing that somebody still has to do | 0 | ✅ e2e 28 |
| R13 | `chaosctl report RUN_ID` | Prints a saved report again (any store) | — | 📄 code |

---

## 11. Storage

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| S1 | Store down when the run starts | Nothing is injected | `Error` 3 | 🧪 `TestStoreDownAtStartInjectsNothing` |
| S2 | Store fails just before an injection | That target is not touched; earlier ones are rolled back | `Error` 3 | 🧪 `TestNoInjectionWithoutStoredIntent` |
| S3 | Store fails during observation (heartbeat) | Warns and keeps going; the fault is still rolled back | as metrics say | 📄 code |
| S4 | Two agents, one SQL Server, same target | The second is `TARGET_BUSY` | `Rejected` 2 | ✅ e2e 17 (SQL run) |
| S5 | Two agents, **file** storage, same target | Each has its own state dir, so **they don't see each other** | Both run | ⚠️ by design: use SQL Server for more than one agent |
| S6 | Two agents start against an empty SQL database at once | Only one creates the tables (app lock) | — | 🧪 `TestConcurrentFirstMigration` |
| S7 | SQL deadlock while saving | Retried up to 3× | — | 📄 code |
| S8 | The same 17 behaviours for every provider | Conformance suite | — | 🧪 `storagetest.Run` (file, memory, SQL Server) |
| S8a | The same 36 behaviours for every provider with a queue | Conformance suite: claims, leases, tokens, kill switch, accounts, teams, approvals | — | 🧪 `storagetest.RunControl` (memory, SQL Server) |
| S9 | One run record damaged (disk error, hand edit) | Skipped with a warning; every other run, `runs`, `cleanup --all` and idempotency lookups still work | — | 🧪 `TestCorruptRecordIsSkipped`, `TestDamagedRowIsSkippedByListRuns` (code review CR6) |
| S10 | File storage: two runs take over the same expired lock while a third locks it | At most one holder; a takeover never moves a lock it doesn't own | — | 🧪 `TestTakeOverNeverMovesForeignLockAndRecoversFromCrash` (code review CR4) |
| S11 | `chaosctl prune --older-than 90d` | Runs that ended before are gone: record, report, result in the app, live events. The command says how many. In a cluster it runs in the pod of the server | 0 | ✅ e2e 28, S37, D01, 🧪 `PruneRemovesWhatEndedBefore` |
| S12 | An old run that was never closed, ended with exit code 4, or has a target that was not rolled back | It stays and is named. `cleanup` can still undo its fault | 0 | ✅ e2e 28, 🧪 `PruneKeepsWhatMayStillBeBroken` |
| S13 | The same with `--dry-run` | Only the number; nothing is removed | 0 | ✅ e2e 28, S37 |
| S14 | Less than one day, or a time that can't be read | Refused. A pipeline that repeats a start must still find its first run | 3 | ✅ e2e 28, 🧪 `TestAgeInDays` |
| S15 | The server and its agents work meanwhile | They go on: 100 runs at a time, each checked again. A run that waits or goes on is never removed | 0 | ✅ e2e S37, 🧪 `PruneRemovesARunFromTheQueueToo` |
| S16 | Somebody opens the address of a removed run, or asks who started it | The page says that it may have been removed. The audit log still has the start, and a line about the removal | — | ✅ e2e S37 |
| S17 | File storage: the record of an old run can't be read | Its report stays: nobody knows what the run left behind | 0 | 🧪 `TestPruneKeepsTheReportOfADamagedRecord` |
| S18 | The login may only read and write rows, and an administrator set up the tables | Everything works: runs, locks, queue, accounts, removing old runs | — | ✅ e2e 29 and the whole installation of D01–D12, 🧪 `TestALoginThatOnlyReadsAndWritesRowsIsEnough` |
| S19 | The same login, and the tables are missing or older than the program | chaosctl ends before it breaks anything, and names `chaosctl storage setup` | 3 | ✅ e2e 29, D12, 🧪 `TestWithoutRightsTheErrorSaysWhatToDo` (for every version) |
| S20 | An administrator runs `chaosctl storage setup` | The tables are there, or updated. Data stays; a second time changes nothing | 0 | ✅ e2e 29 |
| S21 | An administrator runs the SQL of `storage setup --print-sql` instead | The same tables, from any earlier version | 0 | ✅ e2e D01, 🧪 `TestThePrintedSQLMakesTheSameTables` |
| S21a | The SQL runs in `master` by mistake | It does nothing and says to choose the database first | — | 🧪 `TestThePrintedSQLDoesNothingInASystemDatabase` |
| S22 | The login has no rights on the tables | The message lists the four rights it needs | 3 | ✅ e2e 29 |
| S23 | The tables are newer than the program | It ends and says: upgrade chaosctl | 3 | 🧪 `TestWithoutRightsTheErrorSaysWhatToDo` |

---

## 12. Not supported yet

| Wanted | Today | Comes with |
|---|---|---|
| Scale a deployment to 0 / full outage on purpose | `allowFullOutage` is refused, and `minHealthyRemaining: 0` no longer gets around it (G1) | later: approvals are built, a full outage is still refused |
| Drain or kill a node | — | not planned yet |
| Network: loss, partition or DNS failure outside Kubernetes; a bandwidth limit without a proxy | Loss, delay, partition and DNS failure work on Kubernetes only ([§16](#16-chaos-mesh-faults-on-the-cluster)). A narrow line needs Toxiproxy ([§5.2](#52-no-answer-cut-narrow-in-pieces)) | not planned yet |
| CPU / memory pressure outside Kubernetes | On Kubernetes only ([§16](#16-chaos-mesh-faults-on-the-cluster)) | not planned yet |
| Extra traffic other than `GET`, with sign-in, or from several machines | — | [scaling decisions](scaling-decisions.md) |
| Notice a deploy of **another** service during a run, or one during a search for the traffic limit | Only the pods of the target are watched ([design §16](design.md#16-environment-changes-during-a-run)) | not planned: the tool doesn't know who depends on whom |
| A deploy waits for a run | — | optional ([request flow 5.15](request-flows.md#515-deploy-pipeline-checks-the-target-lock)) |
| Kill a pod although its disruption budget forbids it | It is skipped, and the reason names the budget (K31) | not planned: the owner decides ([design §8.1](design.md#81-disruption-budgets)) |
| Several targets / faults in one experiment | One fault, one selector per experiment; run several experiments | later |
| Automatic rollback when the runner dies | With the server: another agent does it ([SV9](#152-when-something-dies)). With `chaosctl run` alone: `cleanup` must be run (by Jenkins `post`, or by hand). If nobody does it, the watchdog removes the fault after its end time ([§19](#19-the-watchdog)). The run itself is closed by `cleanup` or the next agent | built, 2026-12-23 |
| Wait until the time window opens | It is refused, and says when it can start ([§21](#21-time-windows)). A schedule can start it at that time ([§26](#26-schedules-and-random-experiments)) | not planned |
| A pipeline sends an experiment file to the server, or does a dry run there | Only experiments that are saved in the app ([§28](#28-pipelines)) | not planned: a stolen token could make up a fault |
| A pipeline waits until another team approves | It is refused, and names the team ([§28](#28-pipelines)) | not planned: the build would hang |
| A random fault on a random service, without a saved experiment | A schedule picks one of the saved experiments that somebody chose ([§26](#26-schedules-and-random-experiments)) | not planned |

---

## 13. Gaps found while writing this (fixed)

None of these left a fault running. Each could let a run go further than intended, or report the wrong result. G1–G4 were fixed on 2026-12-11; how, and the tests that prove it, are in the [review guide](review/README.md#gaps-from-the-scenario-catalogue-g1g4). G5 is by design.

| # | Gap | Why it mattered | Fix |
|---|---|---|---|
| G1 | `minHealthyRemaining: 0` allows a **full outage** of a single-replica service (K7, D6), even though `allowFullOutage: true` is refused. A dry run of `mesh-payments-stop.yaml` with `minHealthyRemaining: 0` selects the only `payments` container | A typo could take a service down completely, bypassing the guardrail's intent | ✅ One target always stays healthy unless `allowFullOutage`, which is refused today |
| G2 | Pod-kill verification needs `readyBefore` pods back. If someone scales down during the run, it can never succeed (K29) | False `Failed` | ✅ The workloads' desired replicas are recorded at start; a scale-down lowers the bar |
| G3 | During verification, any error that isn't "still faulty" counts as "not recovered", including the Kubernetes API or the Docker daemon being unreachable (K39) | A tooling outage became a `Failed` finding | ✅ `ErrPlatformUnavailable` → `Inconclusive`, like missing metrics |
| G4 | If Toxiproxy restarts mid-run, its toxics are gone and nobody notices (L16) | The run could report `Passed` for a fault that wasn't there | ✅ Checked every observation tick (Toxiproxy and Docker) → `Inconclusive`. Found live: the restart also breaks the error rate, so a break after the fault was last confirmed is not evidence |
| G5 | File storage doesn't share locks between agents (S5) | Two Jenkins agents can hit the same target | By design. The README and the Jenkinsfiles tell CI and teams to use the server, or to share one SQL Server |

---

## 14. Phase 3 lab: k6 and Chaos Mesh

Run **by hand**, not through chaosctl, so without admission, lock, rollback record or verdict. The Chaos Mesh faults now also run through chaosctl: [§16](#16-chaos-mesh-faults-on-the-cluster) ([design §32.8](design.md#328-phase-3-lab-k6-and-chaos-mesh)). So the **Result** column is what was observed, not a chaosctl status. Run on 2026-12-21: Chaos Mesh 2.8.10 on kind (Kubernetes 1.37), k6 2.4.0.

### 14.1 Chaos Mesh on kind

Every experiment targets one of the three `payment-service` pods (`mode: one`) in the opted-in `payments` namespace. **After every one:** the object reported `AllRecovered=True`, it was deleted, no Chaos Mesh object was left in the cluster, and `payment-service` was back to 3/3 ready.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| CM1 | [pod-kill.yaml](../examples/kubernetes/chaos-mesh/experiments/pod-kill.yaml): kill 1 of 3 pods | One pod deleted; the Deployment creates a new one | `…-smd9n` killed, `…-9wt4b` created, 3/3 ready | 🔬 lab |
| CM2 | [network-delay.yaml](../examples/kubernetes/chaos-mesh/experiments/network-delay.yaml): 300 ms ± 50 ms on one pod's egress, 60 s | Every packet the pod sends waits ~300 ms | curl to that pod: 0.60–0.65 s during (handshake + response each delayed), 0.5–2 ms after | 🔬 lab |
| CM3 | [network-loss.yaml](../examples/kubernetes/chaos-mesh/experiments/network-loss.yaml): 60 % loss on one pod's egress, 60 s | Packets dropped; TCP retransmits, some calls time out | 10 curls (3 s timeout) to the target: 3 failed, 6 slow. To an untargeted pod: 10/10 fast. After: 10/10 fast | 🔬 lab |
| CM4 | [network-partition.yaml](../examples/kubernetes/chaos-mesh/experiments/network-partition.yaml): cut one pod off from `loadgen`, both ways, 60 s | `loadgen` can't reach that pod; the Service sends its traffic to the other two | Target pod: 6.3 → **0.0** → 6.3 req/s; others kept ~7 req/s. A pod outside the partition still reached the target 10/10 | 🔬 lab (Prometheus `demo_http_requests_total` per instance) |
| CM5 | [dns-error.yaml](../examples/kubernetes/chaos-mesh/experiments/dns-error.yaml): `loadgen`'s lookups of `payment-service` fail, 60 s | `loadgen`, the only caller, can't resolve its target | `payment-service` traffic 19.7 → **0.0** → 19.8 req/s | 🔬 lab (Prometheus) |
| CM6 | [cpu-stress.yaml](../examples/kubernetes/chaos-mesh/experiments/cpu-stress.yaml): 2 workers at 80 % in one pod, 60 s | stress-ng runs inside the pod | Stress processes on the node: 0 → 3 → 0 | 🔬 lab |
| CM7 | [memory-stress.yaml](../examples/kubernetes/chaos-mesh/experiments/memory-stress.yaml): 256 MB in one pod, 60 s | A memory stressor runs inside the pod | Stress processes: 0 → 2 → 1 **zombie**: `memStress` had exited (no memory, no CPU) but its parent is the service, PID 1 in the container, which never reaps children. It goes away when the pod restarts | 🔬 lab · ⚠️ [review 18, open point 5](review/18-phase3-lab.md#open-points) |
| CM8 | Pod kill in a namespace without `chaos-mesh.org/inject: enabled` | `enableFilterNamespace` in [values.yaml](../examples/kubernetes/chaos-mesh/values.yaml): Chaos Mesh selects nothing there | `Selected=False`, event "no pod is selected"; the pod kept running, 0 restarts | 🔬 lab (throwaway namespace `not-opted-in`, deleted after) |

### 14.2 k6 load profiles on the mesh

Run with `docker compose -f examples/load/k6/docker-compose.yml run --rm -e K6_PROFILE=<profile> k6`, with the kind cluster **stopped** (CLAUDE.md). The mesh's own `loadgen` adds 30 req/s on top of k6. **After every one:** the gateway error rate went back to 0.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| LP1 | `TARGET` host not in `ALLOWED_HOSTS` | `fail()` in the init code, before any request (design §15) | k6 exit 107, "refusing to send load" | 🔬 lab |
| LP2 | `smoke`: 50 req/s, 30 s | Thresholds: errors < 2 %, p95 < 1.5 s, < 1 dropped iteration/s | 1 501 requests, 0 errors, p95 155 ms, 0 dropped, exit 0 | 🔬 lab |
| LP3 | `ramp`: 10 → 100 req/s over 2 min, hold 1 min | Same thresholds | 14 080 requests, 3 errors (0.02 %), p95 160 ms, exit 0 | 🔬 lab |
| LP4 | `spike`: 30 → 120 → 30 req/s | Same thresholds | 7 049 requests, 0 errors, p95 142 ms, exit 0 | 🔬 lab |
| LP5 | `soak` with `SOAK_DURATION=3m` (default 30 min) | Same thresholds | 9 001 requests, 0 errors, p95 141 ms, exit 0 | 🔬 lab. The 30-minute default was not run |
| LP6 | `step`, `STEP_DURATION=30s`: 25 req/s, +25 per stage | Each stage has its own error threshold; the summary lists the stages reached and the capacity, the last stage before the first one over 5 % (code review CR11). The whole-run 5 % abort only stops the test | First run (warm mesh, read from Prometheus): held 25 to **125** req/s with 0 errors; at 150 the gateway error rate reached 18 % then 39 %. **Capacity ≈ 125 req/s from k6, ≈ 155 at the gateway.** Runs right after rebuilding every image from scratch broke earlier (11.6 % errors at 100; then 12.7 % at 50, with a 70 s stall of the Docker VM): capacity depends on a warm mesh and an idle machine | 🔬 lab (summary, Prometheus `k6_http_req_failed_rate` by `stage`) · ⚠️ noisy on a laptop |
| LP8 | `STEP_INC=0`, `-5`, `RAMP_MAX=abc`, `STEP_DURATION=2`, `STEP_START=400` | Refused in the init code, before any request (code review CR12) | Each: a message naming the setting, exit 107 | 🔬 lab (`k6 inspect`) |
| LP9 | k6 running while the mesh is up | k6 is its own Compose project (`chaos-load`) on the mesh network (code review CR10) | 17 containers in project `chaos-mesh`, the k6 run in `chaos-load`; the e2e suite's "every container running" check never sees it | 🔬 lab |
| LP7 | `ramp` to 200 or `spike` to 300 req/s (above capacity), with the kind cluster **running** | The mesh saturates: the gateway's 2 s upstream timeout returns 503s; k6 drops iterations | ramp: 67 % errors, p95 2.04 s; spike: 59 % errors; exit 99. Moments later a `soak` could not even read its script ("cannot allocate memory" in the Docker VM). The mesh went back to 0 errors by itself | 🔬 lab. Why the defaults sit under capacity, and why cluster and mesh runs don't share the machine |

---

## 15. The server and its agents

What happens when a run is started through `chaosctl serve` and executed by `chaosctl agent` ([design §12](design.md#12-runner-crash-leases--fencing)). Every case of the earlier chapters stays the same, because the agent uses the same admission, runner and rollback. The cases here are the ones that only exist with a server.

**Proof** S01–S37 is the server e2e suite ([server_test.go](../test/e2e/server_test.go)): the packaged containers with two agents, over HTTP, against the mesh, on SQL Server. "HTTP" is the status code of the request.

### 15.1 Normal use

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| SV1 | Start a container fault on 1 of 2 replicas | An agent takes the run, stops one container, starts it again | `Passed` 0 | ✅ e2e S01 |
| SV2 | A critical dependency gets slow | The abort rule fires, the toxic is removed at once | `Failed` 1 | ✅ e2e S02 |
| SV3 | Dry run from the editor, saved or not | Real targets and current values; nothing injected, no lock, no waiting | `DryRun` 0 | ✅ e2e S03 |
| SV4 | Second run in the same environment | Waits, and shows its place in the queue; starts when the first one ends | `Pending` → as usual | ✅ e2e S04, S11 |
| SV5 | A run waits longer than 30 minutes | Cancelled, its target is free again | `Cancelled` 2 | 🧪 `WaitingTooLongIsCancelled` |
| SV6 | Abort a waiting run / a running one | Never starts / rolls back; the report names who and why | `Cancelled` 2 / `Inconclusive` 2 | ✅ e2e S04 |
| SV7 | The same start sent twice (same `Idempotency-Key`) | One run; the second answer is that run, also when both arrive at once | HTTP 201, then 200 | ✅ e2e S11, 🧪 `TestTheSameStartSentTwiceAtOnceIsOneRun` |
| SV8 | A key used again for another experiment | Refused, naming the run that used it | HTTP 409 | 🧪 `TestStartRules` |

### 15.2 When something dies

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| SV9 | The agent is killed while the fault is active | Its lease ends after 60 s; another agent rolls back from the record and checks the target. The experiment is never resumed | `Inconclusive` 2 | ✅ e2e S06 |
| SV10 | The agent freezes, loses its run, and wakes up | The server refuses its writes (409). It undoes only what it injected itself; the result and a newer run's fault on the same target stay as they are | unchanged | ✅ e2e S07 |
| SV11 | The server restarts mid-run | The agent keeps going and reconnects; people stay signed in | as usual | ✅ e2e S08 |
| SV12 | The server is gone for longer | The agent rolls back by itself after 40 s; the run is closed when the server is back | `Inconclusive` 2 | ✅ e2e S09 |
| SV13 | The agent is stopped politely (deploy, `docker stop`) | Rolls back and reports before it exits. The reason says that the agent was stopped | `Inconclusive` 2 | ✅ e2e S10, 🧪 `TestShutdownRollsBackAndReportsFirst` |
| SV14 | The rollback fails (Toxiproxy is down) | The run needs attention and shows the steps by hand; its target stays locked. **Retry rollback** cleans up once Toxiproxy is back | `NeedsManualIntervention` 4 → `Inconclusive` 2 | ✅ e2e S14 |
| SV15 | The **only** agent dies and none comes back | The watchdog removes the fault after its end time ([§19](#19-the-watchdog)). The run shows `RecoveryPending` until an agent is back | `Inconclusive` 2, then | ✅ e2e S25, S26 |
| SV16 | An agent injects in the moment it loses its lease | It undoes that fault although the run is no longer its own | — | 🧪 `TestFaultInjectedAfterTheLeaseWasLostIsUndone` |

### 15.3 Stop everything

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| SV17 | Someone presses the kill switch, viewers included | Waiting runs are cancelled, active ones roll back, the report names who and why | `Cancelled` / `Inconclusive` 2 | ✅ e2e S05 |
| SV18 | Start while the switch is on, from the API or from `chaosctl run` on the same storage | Refused | HTTP 423, or `Rejected` 2 | ✅ e2e S05, 🧪 `TestKillSwitchStopsTheCLIToo` |
| SV19 | Start at the very moment the switch is pressed | Either refused or stopped: never missed | — | 🧪 `KillSwitchRacesEnqueue` |
| SV20 | Reset while a run still rolls back / by an engineer / by an admin | Refused / refused / switched off | HTTP 409 / 403 / 200 | ✅ e2e S05 |
| SV21 | A `chaosctl run` already in progress when the switch is pressed | **Not stopped**: that process has no server to ask. Press Ctrl+C there | — | 📄 by design |

### 15.4 Who may do what

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| SV22 | No session / a viewer starts a run / a wrong agent token | Refused | HTTP 401 / 403 / 401 | ✅ e2e S12 |
| SV23 | Another website sends a request with your cookie | Refused | HTTP 403 | ✅ e2e S12 |
| SV24 | An agent uses its token for a run of another environment | It doesn't see that run | HTTP 404 | 🧪 `TestTokenOfAnotherEnvironmentGivesNoAccess` |
| SV25 | Five wrong passwords in a minute, in any spelling of the name | That account waits a minute, right password or not | HTTP 429 | 🧪 `TestSignInIsRateLimitedPerAccount`, `TestOtherSpellingsOfANameAreNoAccount` |
| SV26 | `serve` with a public http address, a short agent token, or file storage | Doesn't start, and says why | exit 3 | 🧪 `TestServeRefusesUnsafeSetups`, `TestUnsafeSetupsAreRefused` |

### 15.5 Experiments and live view

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| SV27 | Two people edit the same experiment | The second save is refused instead of overwriting the first | HTTP 409 | 🧪 `TestExperimentLifecycle` |
| SV28 | An experiment breaks a rule | Every mistake is listed at once; nothing is saved | HTTP 422 | 🧪 `TestBadExperimentsAreRefusedWithEveryReason` |
| SV29 | The rules changed while a run was waiting | Checked again when an agent takes it, and refused | `Rejected` 2 | 🧪 `TestClaimChecksTheRulesAgain` |
| SV30 | The browser loses the live view and comes back | It gets exactly the events it missed; the run was never affected | — | ✅ e2e S13 |

### 15.6 In the web app

S15 runs [web/e2e](../web/e2e/app.spec.ts) in a real browser, through the web container, against the mesh. "🧪" rows are unit tests of the app (`npm --prefix web test`), named by file.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| SV31 | A tester builds an experiment, dry-runs, saves, starts and watches it | The form comes from the plugin; the dry run shows the targets; the live view shows charts and timeline | `Passed` 0 | ✅ e2e S15 |
| SV32 | The page is closed during a run and opened again | The run goes on; the page shows every event once, from the start | as usual | ✅ e2e S15 |
| SV33 | Abort from the run page, with a reason | Rolled back; the page shows the reason | `Inconclusive` 2 | ✅ e2e S15 |
| SV34 | A viewer uses the app | Sees everything, can change nothing, but can stop everything (a reason is required). Only an admin sees **Allow runs again** | start refused while stopped | ✅ e2e S15 |
| SV35 | Import a YAML file that breaks a rule, then a good one | The first lists the mistakes; the second opens in the form, and opening changes nothing | saved as version 1 | ✅ e2e S15 |
| SV36 | Two people edit one experiment in the app | The second one keeps their changes and can save them as a copy | both versions exist | ✅ e2e S15 |
| SV37 | An admin disables a user who has the app open | At the next poll (5 s) that person is on the sign-in page, and can't sign in | HTTP 401 | ✅ e2e S15 |
| SV38 | A rollback fails | The run page and **Needs attention** show how to undo it; **Retry rollback** solves it | `NeedsManualIntervention` 4 → `Inconclusive` 2 | ✅ e2e S15 |
| SV39 | The app is used with the keyboard, or 375 px wide | A skip link comes first; no page scrolls sideways | — | ✅ e2e S15 |
| SV40 | The session ends while someone edits | After signing in again in that tab, the same person gets the unsaved changes back; nobody else does | — | 🧪 `pages.spec.ts` |
| SV41 | The answer to **Start** is lost | The next try sends the same key, so there is one run. After a refusal it is a new request | HTTP 201, then 200 | 🧪 `pages.spec.ts` |
| SV42 | The server is away for a moment | The app says that what is shown may be out of date, keeps the last values, and goes on by itself | — | 🧪 `poll.spec.ts`, `live-run.spec.ts`, `dry-run.spec.ts` |
| SV43 | Many runs are open in tabs | Only the tab on screen holds a live connection, so **Stop everything** always gets through | — | 🧪 `live-run.spec.ts` |
| SV44 | The web container is updated while a tab is open | A page whose file is gone is loaded anew instead of doing nothing | — | 🧪 `updated.spec.ts` |

---

## 16. Chaos Mesh faults on the cluster

Through the web app or the server, an agent of the cluster, and Chaos Mesh ([design §32.9](design.md#329-chaos-mesh-through-chaosctl)). The experiments are in [examples/kubernetes/experiments](../examples/kubernetes/experiments).

**Proof** C01–C26 is the cluster e2e suite ([cluster_test.go](../test/e2e/cluster_test.go)). It measures the effect on the pods, from the kind node, because "injected" in Chaos Mesh is no proof that anything happened. After every scenario: no Chaos Mesh object in any namespace, no stress process, three fast `payment-service` pods, normal traffic.

### 16.1 The six faults

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| CF1 | `network-loss`, 40 % on 1 of 3 pods | At least 5 of 20 calls to that pod are slow or fail; calls to another pod stay fast. The others take over its traffic | `Passed` 0 | ✅ e2e C01 |
| CF2 | `network-delay`, 300 ms on 1 of 3 pods | Every call to that pod waits twice: to connect and for the answer | `Passed` 0 | ✅ e2e C02 |
| CF3 | `network-partition` between 1 pod and `loadgen` | That pod gets no request from `loadgen` any more; everyone else still reaches it | `Passed` 0 | ✅ e2e C03 |
| CF4 | `dns-error`: 1 of 2 `loadgen` pods can't look up `payment-service` | That caller is gone, so half of the traffic stops; the early stop ends the run | `Failed` 1 | ✅ e2e C04 |
| CF5 | `cpu-stress`, one worker at 80 % in 1 pod | More than half a processor core used there, none in the others | `Passed` 0 | ✅ e2e C05 |
| CF6 | `memory-stress`, 100 MB in 1 pod | More than 80 MB used there; free again after the run, no process left | `Passed` 0 | ✅ e2e C06 |
| CF7 | `network-loss`, 95 % on 1 of 2 callers | Far too much: the early stop ends the run and the fault is gone | `Failed` 1 | ✅ e2e C07 |

### 16.2 Stopping, and when something dies

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| CF8 | Dry run | Names the pod; creates nothing in the cluster | `DryRun` 0 | ✅ e2e C08 |
| CF9 | Abort / Stop everything | Object gone, network normal | `Inconclusive` 2 | ✅ e2e C09, C10 |
| CF10 | The agent is killed while the fault is active | Another agent removes the object by the run's ID | `Inconclusive` 2 | ✅ e2e C11 |
| CF11 | No agent is left at all | Chaos Mesh ends the fault itself when its time limit is over: the longest allowed run + 5 minutes. The run is closed when an agent is back | `Inconclusive` 2 | ✅ e2e C12: the limit is on the object, and a copy with 20 s ended by itself |
| CF12 | The pod is replaced during the run | The new pod has no fault, although Chaos Mesh still says "injected". chaosctl compares the pod's identity | `Inconclusive` 2 | ✅ e2e C13 |
| CF13 | A container restarts during a stress or DNS fault | That fault lived in the container, so it is lost. Network faults stay | `Inconclusive` 2 | 🧪 `TestRestartedContainerLosesStressButNotNetworkFaults` |
| CF14 | Chaos Mesh is down during the rollback | The object can't go, the fault stays. The run shows the steps; **Retry rollback** works once Chaos Mesh is back. chaosctl never removes the finalizer: the fault would stay with nothing pointing to it | `NeedsManualIntervention` 4 → `Inconclusive` 2 | ✅ e2e C14 |
| CF15 | Someone deletes the object during the run | Noticed at the next measurement | `Inconclusive` 2 | 🧪 `TestLostFaultIsNoticed` |
| CF32 | Someone deploys a new version, or restarts the service, while the fault is active | The run ends at once, and names the deploy as the reason, not the pod that went with it | `Inconclusive` 2 | ✅ e2e C25 |
| CF33 | The namespace is deleted while the fault is active | The agent loses its rights there before Chaos Mesh is done. It waits until the namespace is gone, and the fault with it. Nothing stays locked | `Error` 3 | ✅ e2e C26, 🧪 `TestRollbackInADeletedNamespace` |
| CF16 | Chaos Mesh can't apply the fault | The run says why, in Chaos Mesh's own words, and removes the object | `Error` 3 | 🧪 `TestFaultThatIsNotAppliedInTimeIsAnErrorWithTheReason` |

### 16.3 Refused

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| CF17 | The namespace is not opted in | Refused, also when the agent may not even list its pods | `Rejected` 2 | ✅ e2e C15 |
| CF18 | The fault is not allowed in this environment | The app doesn't offer it; the API refuses to save it | HTTP 403 | ✅ e2e C15, 🧪 `TestEnvironmentCanOnlyNarrowTheAllowedFaults` |
| CF19 | Memory stress on a pod without a memory limit, or with one that is too small | No pod can be chosen. Without a limit the stress could take down the node | `Skipped` 2 | ✅ e2e C15, 🧪 `TestMemoryStressNeedsAPodWithRoomBelowItsLimit` |
| CF20 | Cut off from a service whose namespace is not opted in | Refused: a partition also changes the other service's network | `Rejected` 2 | 🧪 `TestPartitionNeedsTheOtherServiceToOptInToo` |

### 16.4 In the web app

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| CF21 | A tester loses packets of a service picked from a list | Choosing `cluster` shows only its seven faults; the namespace and labels are filled in | `Passed` 0 | ✅ e2e C16 |
| CF22 | Other pods, by namespace and labels | A last entry of the list opens those fields | as usual | 🧪 `pages.spec.ts` |
| CF23 | A tester changes the environment after the form has filled in a ready-made check | The check stays, for a service that exists in the new environment | as usual | ✅ e2e C16, 🧪 `pages.spec.ts` |

### 16.5 The 10 services in the cluster

Two copies of each service, in the namespace `mesh` ([design §32.10](design.md#3210-the-10-services-in-the-cluster)). Every run hits one of the two.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| CF24 | Nothing is broken | Go, .NET, Java and Node.js services all call each other, with the contract's metrics | — | ✅ e2e C17 |
| CF25 | `payments` answers 100 ms late | `orders` waits for it and gets slow; `shipping` doesn't. Nothing fails, because `orders` waits up to 1.2 s | `Passed` 0 | ✅ e2e C18 |
| CF26 | Go: `pricing` loses 10 % of its packets | Calls to that copy get slow, to the other one not. Some answers of the gateway are errors, within the limit of the experiment | `Passed` 0 | ✅ e2e C19 |
| CF27 | .NET: busy processor in `orders` | More than half a core used by that copy | `Passed` 0 | ✅ e2e C20 |
| CF28 | Java: 100 MB more in `inventory` | That copy uses at least 80 MB more than the other | `Passed` 0 | ✅ e2e C21 |
| CF29 | Node.js: `catalog` can't look up `pricing` | It needs `pricing`, so that copy answers with errors; the early stop ends the run | `Failed` 1 | ✅ e2e C22 |
| CF30 | A fault on `gateway` | Its namespace is not opted in, and the agent has no rights there | `Rejected` 2 | ✅ e2e C17 |
| CF31 | The Docker setup changes and the cluster's doesn't, or the other way round | The build fails: images, settings, copies and opt-in are compared | — | 🧪 `TestClusterMeshMatchesTheDockerMesh` |

---

## 17. A fault under extra traffic

`spec.load` adds requests to the normal traffic, from before the fault until the recovery is over ([design §15](design.md#15-load-generation-edge-cases)). The experiments are `mesh-traffic-*.yaml` in [examples/experiments](../examples/experiments). They run on the server; the settings files for the CLI allow no extra traffic. Traffic without a fault: [§18](#18-how-much-traffic-a-service-can-take).

**Proof** S16–S21 count the requests at the gateway itself, not only in k6's own numbers. After every scenario the extra requests must be gone.

### 17.1 The traffic

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| LT1 | Steady, 60 requests/s, slow `reviews` | They arrive before, during and after the fault. The report counts them | `Passed` 0 | ✅ e2e S16 |
| LT2 | Ramp, 20 → 90 requests/s | Grows only while the fault is in place | `Passed` 0 | ✅ e2e S17 |
| LT3 | Spike to 90 requests/s while `payments` is slower than its callers wait | The rush ends before the fault does; the normal rate stays on until the recovery | `Failed` 1 | ✅ e2e S18 |
| LT4 | On the cluster: one slow `payments` copy and 60 requests/s more | Prometheus in the cluster counts them at the gateway | `Passed` 0 | ✅ e2e C23 |
| LT5 | Dry run | Shows target, pattern and rate; sends nothing | `Passed` 0 | 🧪 `TestDryRunSendsNoTraffic` |

### 17.2 When something goes wrong

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| LT6 | k6 is not installed (`chaosctl run`) | Nothing injected | `Error` 3 | ✅ e2e 20 |
| LT7 | k6 can't reach the asked rate | Nothing injected | `Error` 3 | 🧪 `TestTrafficThatCannotStartInjectsNothing` |
| LT8 | The services are unhealthy under the traffic alone | Nothing injected | `Skipped` 2 | 🧪 `TestUnhealthyUnderTrafficIsSkippedBeforeTheFault` |
| LT9 | k6 dies during the fault | Rolled back at once | `Inconclusive` 2 | ✅ e2e S20 |
| LT10 | k6 dies during the recovery | The recovery is finished, but wasn't measured under the traffic | `Inconclusive` 2 | 🧪 `TestTrafficLostDuringRecoveryIsInconclusive` |
| LT11 | A check had failed before k6 died | The failure stays | `Failed` 1 | 🧪 `TestFailureBeforeTheTrafficWasLostStillCounts` |
| LT12 | k6 sends more than 1 % less than asked | A pass would be worth nothing | `Inconclusive` 2 | 🧪 `TestTooLittleTrafficTurnsPassedIntoInconclusive` |
| LT13 | An abort rule fires during a rush | The rush ends, the normal rate stays | `Failed` 1 | 🧪 `TestAbortRuleEndsThePeakButKeepsTheNormalRate` |
| LT14 | Someone aborts | The traffic stops first, then the rollback | `Inconclusive` 2 | ✅ e2e S21 |
| LT15 | The agent is killed | The traffic dies with it; another agent rolls the fault back | `Inconclusive` 2 | ✅ e2e S21 |

### 17.3 Limits

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| LT16 | More than the limit, on the server | Can't be saved | HTTP 422 | ✅ e2e S19 |
| LT17 | More than the start limit, with the CLI | Nothing injected | `Rejected` 2 | ✅ e2e 20 |
| LT18 | A target that is not on the list | Refused; the message has no address in it | HTTP 422 | ✅ e2e S19 |
| LT19 | The environment has no `load` | Refused | `Rejected` 2 | ✅ e2e 20 |
| LT20 | An administrator raises the limit in the app | It counts at once, without a restart | HTTP 200 | ✅ e2e S19, S15 |
| LT21 | Above the hard limit, by an engineer, or on top of a change they didn't see | Refused | HTTP 422, 403, 409 | ✅ e2e S19 |
| LT22 | The limit is lowered while a run waits for its turn | The run never starts | `Rejected` 2 | ✅ e2e S19 |
| LT23 | The server allows more than the agent's own file | The agent refuses | `Rejected` 2 | 🧪 `TestTrafficNeedsAnAllowedTargetAndRate` |

## 18. How much traffic a service can take

No fault: the traffic grows step by step until a health check breaks ([design §15.9](design.md#159-how-much-traffic-it-can-take)). The sample is [mesh-traffic-limit.yaml](../examples/experiments/mesh-traffic-limit.yaml).

**Proof** The real limit differs per computer. So the end-to-end scenarios use a check that must break at a known step: with the usual 30 requests per second, more than 90 in all may not arrive at the gateway.

### 18.1 The answer

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| TL1 | A step breaks, no goal | The traffic stops there. "holds 50, breaks at 75" | `Measured` 0 | ✅ e2e S22, 21, C24, S15 |
| TL2 | A goal, and its step holds | "limit not reached (goal: 50)", or the break comes later | `Passed` 0 | ✅ e2e S23 |
| TL3 | A goal, and its step or a lower one breaks | "(goal: 100)" | `Failed` 1 | ✅ e2e S23 |
| TL4 | The first step breaks | "holds less than 75" | `Measured` 0, `Failed` 1 with a goal | ✅ e2e S23, 🧪 `TestResultOfASearch` |
| TL5 | Nothing breaks | "holds at least …, limit not reached" | `Measured` 0 | 🧪 `TestResultOfASearch` |
| TL6 | Dry run | Shows the steps, the length and the numbers of this moment; sends nothing | `DryRun` 0 | ✅ e2e S22, 21 |

### 18.2 Which step was it?

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| TL7 | A check is bad only in the first 30 s of a step | Doesn't count: it still sees the change | goes on | 🧪 `TestTheStartOfAStepDoesNotCount` |
| TL8 | A check goes bad just before a step ends, and its `for` runs out in the next one | The step it began in is the broken one. After the last step the traffic waits for that | `Measured` 0 | 🧪 `TestACheckThatGoesBadAtTheEndOfAStepBelongsToIt` |
| TL9 | An early-stop rule fires while a step settles | Stops at once; that step is the broken one | `Measured` 0 | 🧪 `TestAnAbortRuleStopsTheClimbEvenWhileAStepSettles` |
| TL23 | A check goes bad at the very end of the last step | That step broke | `Measured` 0, `Failed` 1 with it as the goal | 🧪 `TestTheValueAtTheVeryEndOfTheLastStepCounts` |

### 18.3 When something goes wrong

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| TL10 | A measurement is missing in a step | That step doesn't count as held, unless a higher one holds | `Inconclusive` 2 if it is the goal's step | 🧪 `TestAMissingMeasurementIsNeverCountedAsHeld` |
| TL11 | k6 can't send enough | Stops: the service was not the limit | `Inconclusive` 2, or `Passed` 0 if the goal held | 🧪 `TestAWeakGeneratorIsNotTheLimitOfTheService` |
| TL12 | Abort | Traffic gone within seconds. The report says what had held | `Inconclusive` 2 | ✅ e2e S24 |
| TL13 | k6 is killed, or the metrics are lost | As TL12 | `Inconclusive` 2 | ✅ e2e S24, 🧪 `TestASearchThatEndsEarlyHasNoVerdictButTellsWhatHeld` |
| TL14 | The agent is killed | Its traffic dies with it; the next agent closes the run | `Inconclusive` 2 | ✅ e2e S24, 🧪 `TestASearchWhoseAgentDiedIsClosedByTheNextOne` |
| TL15 | The search ends (abort, or an early stop in the next step) while a check was still out of its limits | The step it began in doesn't count as held | `Inconclusive` 2, or a break at the higher step | 🧪 `TestAStepIsNotHeldIfItsCheckWasStillBadWhenTheRunEnded`, `…WhenSomethingElseEndedTheSearch` |
| TL16 | The services don't recover without the extra traffic | The number is still shown | `Failed` 1 | 🧪 `TestServicesThatStayBrokenAfterTheSearchFail` |
| TL17 | Unhealthy before the start | No traffic sent | `Skipped` 2 | 🧪 `TestASearchThatCannotStartSendsNothing` |
| TL22 | `chaosctl` is killed outside a container | k6 dies with it (Linux, Windows) | the record stays open for `cleanup` | 🧪 `TestK6DiesWithTheProgramThatStartedIt` |
| TL18 | k6 is not installed (`chaosctl run`) | No traffic sent | `Error` 3 | ✅ e2e 21 |

### 18.4 Refused

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| TL19 | The last step is above the limit | Can't be saved | HTTP 422, or `Rejected` 2 | ✅ e2e S23, 🧪 `TestASearchForTheLimitIsBoundByTheSameRules` |
| TL20 | All steps together take longer than `maxDuration` | Refused | as TL19 | 🧪 the same test |
| TL21 | With a fault or a target; steps that don't add up; a goal between two steps; a step under 40 s | Refused, with what to change | HTTP 422, exit 2 | 🧪 `TestMistakesInStepsAreNamed` |

## 19. The watchdog

A fault carries its end time: the planned end, plus 1 minute, plus 30 seconds for each target. The watchdog removes what is still there after it ([design §13](design.md#13-dead-man-switch)). It needs no server, no database and no record.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| WD1 | Every agent is killed during a slow connection | The toxic stays until its end time, then the watchdog removes it. The next agent closes the run, and the target is free | `Inconclusive` 2 | ✅ e2e S25 |
| WD2 | Agents, server and database are killed during a paused container | The watchdog wakes the container up, alone | `Inconclusive` 2 once everything is back | ✅ e2e S26 |
| WD3 | `chaosctl run` is killed twice, with a stopped container and a cut connection, and nobody runs `cleanup` | The watchdog starts the container again and removes the cut. The records stay open until `cleanup` | `cleanup` 0 | ✅ e2e 22 |
| WD4 | A run that still works | It always undoes its fault first. The watchdog's log names no such run | as usual | ✅ e2e S26, 🧪 `TestEveryFaultGetsAnEndTimeThatTheRunItselfNeverReaches` |
| WD5 | A fault before its end time | Not touched | — | ✅ e2e S25, 22, 🧪 `TestSweepExpiredRemovesOnlyWhatIsPastItsEndTime`, `TestAFaultIsRemovedSoonAfterItsEndTimeAndNotBefore` |
| WD6 | A fault without an end time, from an older version | Not touched, logged once | — | 🧪 `TestAFaultWithoutAnEndTimeIsLeftAloneAndLoggedOnce` |
| WD7 | A newer run holds the same container | Only the old marker goes | — | 🧪 `TestSweepExpiredLeavesAContainerToItsNewerRun` |
| WD8 | The run undoes its fault at the same moment | The watchdog leaves the container alone | — | 🧪 `TestSweepExpiredSkipsAFaultItsOwnRunJustUndid` |
| WD9 | One fault can't be removed, or its container is gone | The others are removed; the failed one is tried again | unhealthy until it works | 🧪 `TestSweepExpiredGoesOnAfterAFailureAndForgetsRemovedContainers` |
| WD10 | Docker or Toxiproxy doesn't answer | Cleaning up goes on at the other one. `/healthz` fails after a minute, and is well again by itself | HTTP 503 | 🧪 `TestAPlatformThatHangsDoesNotBlockTheOthers`, `TestAFailedLookIsRepeatedAndMakesItUnhealthy` |
| WD11 | An injection never answered, so the full name of the toxic is unknown | The rollback finds it by the start of its name | as usual | 🧪 `TestRollbackFindsADatedToxicWithoutUndo` |
| WD12 | The clocks of two computers differ by more than a minute | The fault may end early, and the run notices it | `Inconclusive` 2 | 📄 as any fault that is lost |
| WD13 | The watchdog is down too | The fault stays until one of them is back | — | 📄 by design |

---

## 20. Teams and approvals

A run on the service of another team waits until that team has approved it ([design §7.1](design.md#71-teams-and-approvals)). Without teams nothing changes.

### 20.1 Who is asked

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| AP1 | A service of another team | Nothing is touched until an engineer of that team approves; then the run takes its turn | `WaitingApproval` → `Passed` 0 | ✅ e2e S27, S15 |
| AP2 | The own service, or one without an owner | Starts at once | as usual | ✅ e2e S27, 🧪 `TestARunOnAnotherTeamsServiceWaitsForThatTeam` |
| AP3 | Two services with different owners: a broken connection, or extra traffic to one of them | Both teams are asked, and both must approve | `WaitingApproval` | 🧪 `TestApproversAreTheOwnersOfEverythingTheRunTouches`, `TestEveryOwnerIsAskedAndTheLastOneStartsIt`, `ConcurrentApprovalsAllCount`, `TestTwoTeamsApprovingAtOnceStillLockTheTarget` |
| AP4 | A selector written by hand that names no known service | An administrator is asked, so the owner can't be avoided | `WaitingApproval` | ✅ e2e S27, 🧪 same test |
| AP5 | `chaosctl run` on the same storage, for a service with an owner | Refused: "team Money must approve this first: start it in the web app" | `Rejected` 2, `NEEDS_APPROVAL` | ✅ e2e S27, 🧪 `TestTheCLILeavesOwnedServicesToTheServer` |
| AP6 | Dry run on any service | Needs no approval | `DryRun` 0 | 🧪 `TestTheStartPageKnowsWhoWillBeAsked` |

### 20.2 The answer

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| AP7 | Declined, with a reason | The run ends; the person who started it sees who and why | `Cancelled` 2 | ✅ e2e S28 |
| AP8 | Declined without a reason | Refused | HTTP 422 | ✅ e2e S28 |
| AP9 | The person who started the run, a viewer, or an engineer of another team answers | Refused, also for an administrator's own run | HTTP 403 | ✅ e2e S27, 🧪 `teams_test.go` |
| AP10 | An administrator answers for a team | Works, and the audit log says "as administrator" | as AP1 | ✅ e2e S15, 🧪 `teams_test.go` |
| AP11 | Nobody answers for 24 hours | Ends by itself | `Cancelled` 2 | 🧪 `UnansweredApprovalEndsAndTheWaitForATurnStartsAfterIt` |
| AP12 | The target is busy when the last team approves | The approval is refused and can be given later. The run goes on waiting | HTTP 409 `TARGET_BUSY` | 🧪 `teams_test.go` |

### 20.3 While it waits

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| AP13 | Someone else tests the same environment or service | They are not held up: a waiting run holds no place in the line and no lock | as usual | ✅ e2e S27 |
| AP14 | Aborted, or "Stop everything" | Ends at once; a late approval changes nothing | `Cancelled` 2, HTTP 409 | ✅ e2e S28 |
| AP15 | The service gets another owner, or the person another team, after the approval | Found when an agent takes the run | `Rejected` 2, `NEEDS_APPROVAL` | ✅ e2e S28 |
| AP16 | The server restarts | The run still waits, with the answers so far | as AP1 | ✅ e2e S28 |
| AP17 | The experiment is edited | The version that was started is the one that runs | as AP1 | 📄 as every run |

### 20.4 Teams

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| AP18 | Delete a team that still has members or services | Refused; the app offers the button only for an empty team | HTTP 409 | ✅ e2e S15, 🧪 `Teams` |
| AP19 | Two administrators change the same owner | The second one is told, and sees the new owner | HTTP 409 | 🧪 `Teams` |
| AP20 | A team owns a service, but has nobody who can approve | The page **Teams** warns; until then only an administrator can | — | ✅ e2e S15 |
| AP21 | A service with an owner disappears from the settings file | Still listed, marked, and can be taken from its team | — | 🧪 `teams_test.go` |

---

## 21. Time windows

An environment can say when experiments may run ([design §7.2](design.md#72-time-windows)). Without windows every hour is allowed.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| TW1 | Started while the environment is open, and it ends in time | Runs | as usual | ✅ e2e S29 |
| TW2 | Started while it is closed, in the app | Refused before the question "Start this experiment?". Says when it can start | HTTP 409 `OUTSIDE_WINDOW` | ✅ e2e S29, 🧪 `TestARunStartsOnlyInsideTheTimeWindow` |
| TW3 | The same with `chaosctl run` | Refused, nothing is touched | `Rejected` 2 | ✅ e2e 23, 🧪 `TestTheCLIKeepsTheTimeWindow` |
| TW4 | Open now, but it closes before the run and its recovery would be over | Refused as when closed | HTTP 409 | 🧪 `TestARunMustEndWithItsRecoveryWhileOpen` |
| TW4a | The same, with extra traffic that begins before the fault | That time counts too: up to 70 seconds more | HTTP 409 | 🧪 same test |
| TW5 | The run waits its turn until there is not enough time left | Found when an agent takes it | `Rejected` 2 | ✅ e2e S29, 🧪 `TestARunThatWaitedUntilTheWindowClosedDoesNotStart` |
| TW6 | The last team approves while it is closed | The approval is refused, the run goes on waiting, the target stays free. Declining works at any hour | HTTP 409 | 🧪 `TestAnApprovalCountsOnlyInsideTheTimeWindow` |
| TW7 | A dry run while it is closed | Allowed: it breaks nothing | `DryRun` 0 | ✅ e2e S29, 23 |
| TW8 | The agent's own file has a window, the server's has none | The agent refuses | `Rejected` 2 | 🧪 `TestAgentKeepsItsOwnTimeWindow` |
| TW9 | The window closes while a run is active, because its rollback takes long | The rollback goes on: nothing ever stops it | as usual | 📄 only a start asks for the window |
| TW10 | Over midnight, over the weekend, winter and summer time, windows that touch | The next opening is right in the environment's own time zone | — | 🧪 `TestNextFindsTheFirstTimeThatFits` (14 cases) |
| TW11 | No run fits, because every window is too short | Refused, and says so | HTTP 409 | 🧪 `TestARunMustEndWithItsRecoveryWhileOpen` |
| TW12 | A mistake in the file: an unknown time zone, day or time | The program doesn't start, and names the line | exit 3 | 🧪 `TestWindowsAreValidated` |

---

## 22. Messages in Microsoft Teams

A message says when somebody has to act ([design §21.1](design.md#211-messages-in-microsoft-teams)). The end-to-end tests use a stand-in for Teams; nothing is ever sent to a real channel.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| MS1 | A run waits for a team | "Approval needed" with a link, in the channel of that team, else in the common one | once for each team | ✅ e2e S30, 🧪 `TestEveryAskedTeamGetsOneMessage` |
| MS2 | A team has answered before the server looked | No message for it | — | 🧪 `TestATeamThatAnsweredIsNotAsked` |
| MS3 | A run ends `Failed` | "Weakness found", with the reason | once | ✅ e2e S30, 🧪 `TestOnlyBadEndsAreAnnounced` |
| MS4 | A run ends with exit code 4 | "Needs attention". Again if another rollback fails too | once for each end | 🧪 `TestAnotherFailedRollbackIsAnnouncedAgain` |
| MS5 | "Stop everything" is pressed | Says who and why | once each time | ✅ e2e S30, 🧪 `TestStopEverythingIsAnnouncedOnceEachTime` |
| MS6 | The watchdog removed a fault while server and database are gone | The watchdog sends the message itself | once | ✅ e2e S26 |
| MS7 | A run ends in any other way: passed, measured, cancelled, refused, no verdict, error | No message | — | ✅ e2e S30, 🧪 `TestOnlyBadEndsAreAnnounced` |
| MS8 | Teams is down | The run ends as usual. The message comes when Teams is back, at most an hour later | once | ✅ e2e S30, 🧪 `TestAFailedMessageIsTriedAgainAndHoldsNothingBack` |
| MS9 | The server restarts, or several servers run | Nothing is lost and nothing comes twice | once | ✅ e2e S30, 🧪 `TestManyServersSendEachMessageOnce`, `NoticesAreSentOnce` |
| MS10 | Messages are switched on later | Nothing older than an hour is sent | — | 🧪 `TestOldNewsIsNotSent` |
| MS11 | A name or reason contains a link or formatting | Shown as plain text | — | 🧪 `TestTheCardIsWhatTeamsExpects` |
| MS12 | The address is wrong, or Teams refuses it | Logged without the address. `chaosctl notify test` says so at once | exit 3 | 🧪 `TestNoErrorContainsTheAddress`, `TestNotifyTestSaysWhetherAMessageArrives` |
| MS13 | Someone writes the address itself into the settings file | The program doesn't start, and doesn't repeat it | exit 3 | 🧪 `TestATeamsAddressInTheConfigIsRefusedWithoutShowingIt` |
| MS14 | No address is set | No messages; the server says so when it starts | — | 🧪 `TestNotifyTestSaysWhetherAMessageArrives` |

---

## 23. The tool in a cluster

Web app, server and agents installed with the Helm chart ([design §23.1](design.md#231-the-deployment-in-a-cluster), [how to install](../deploy/README.md)). The end-to-end tests install it on the local cluster, with https and a host name in front of it.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| CD1 | Installed for the first time | A database administrator runs the printed SQL, and the server's login only reads and writes rows; web, server and two agents get ready; an administrator is created with one command | — | ✅ e2e D01 |
| CD2 | Signing in at the public address | The session cookie is sent over https only. A request from another site is refused | HTTP 403 for the other site | ✅ e2e D01 |
| CD3 | A pod of another application calls the server | No answer: only the web app and the agents reach it | — | ✅ e2e D01 |
| CD4 | The agent's account outside the listed namespaces | It may neither evict pods nor read secrets there, nor in its own namespace | — | ✅ e2e D01, 🧪 `TestChartAgentRightsMatchTheManifest` |
| CD5 | Pod kill, and a Chaos Mesh fault with extra traffic | Work with the account of the pod; k6 runs in the agent's pod. The live view arrives through Ingress and web pod | `Passed` 0 | ✅ e2e D02 |
| CD6 | The namespace is opted in, but not listed in `agent.namespaces` | Kubernetes refuses the agent; nothing is touched | `Error` 3, "forbidden" | ✅ e2e D03 |
| CD7 | The server is replaced during a run | The new one is ready before the old one stops, and the old one answers its last requests. Someone who uses the app all the time gets no error. The same agent finishes the run | `Passed` 0 | ✅ e2e D04 |
| CD8 | Update of everything during a run | The agent undoes its fault before it stops, and the result says why. The new version and the new settings count from then on | `Inconclusive` 2 | ✅ e2e D05 |
| CD9 | The agent is killed hard during a run | An agent undoes the fault when the lease has ended | `Inconclusive` 2 | ✅ e2e D06 |
| CD10 | The database is away for a while | The server is not ready, but isn't restarted. It goes on by itself | — | ✅ e2e D07 |
| CD11 | Removed during a run, agents first | The fault is undone, and nothing of the tool is left but your Secret | `Inconclusive` 2 | ✅ e2e D08 |
| CD12 | Installed again with the same database | Accounts, experiments and results are back | — | ✅ e2e D08 |
| CD13 | Removed during a run with `helm uninstall` alone, or the namespace is taken off the list | The agent loses its rights before it can undo the fault. Chaos Mesh ends it by its time limit, at most 15 minutes with the default settings | fault stays until then | 📄 [how to remove it](../deploy/README.md#remove); the time limit: e2e C12 |
| CD14 | A setting is missing: host name, version, environments, Secret | Helm refuses and names it; nothing is installed | — | 🧪 `TestChartRefusesAnIncompleteSetup` |
| CD15 | A setting is changed | The pods that read it are restarted by the update | — | ✅ e2e D05, 🧪 `TestChartRestartsThePodsWhenASettingChanges` |
| CD16 | A new version is installed before its tables are set up | Its server doesn't get ready, and its log says what to do. The old one goes on, so people notice nothing. After the set-up the new one starts by itself | — | ✅ e2e D12 |

## 24. Results and audit log

Old runs and the record of who did what ([design §21.2](design.md#212-results-and-audit-log)).

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| RA1 | A run of last month is needed | Found by a part of the experiment's name, the result, the environment, the person or the days | — | ✅ e2e S31, S15, 🧪 `OldRunsCanBeFound` |
| RA2 | More than 50 runs match | The newest 50, then **Show older**. Runs that end meanwhile move nothing | — | ✅ e2e S31, 🧪 `history.spec.ts` |
| RA3 | A run that has not ended | It isn't in the results; the dashboard shows it | — | ✅ e2e S31 |
| RA4 | Who started or stopped this run? | The log has both, with name, time and reason. A search for the experiment's name finds them | — | ✅ e2e S31, S15, 🧪 `TestTheAuditLogNamesTheExperiment` |
| RA5 | A viewer reads the log; somebody without a session tries | The viewer sees it, the other one doesn't | HTTP 200 / 401 | ✅ e2e S31, 🧪 `TestWhoIsSignedInReadsTheAuditLog` |
| RA6 | Passwords and session cookies | Never in the log | — | ✅ e2e S31 |
| RA7 | The list is needed in Excel | A file with everything that matches, at most 10,000 rows | — | ✅ e2e S15, 🧪 `history.spec.ts` |
| RA8 | An experiment is named like a formula | It stays text in Excel | — | 🧪 `csv.spec.ts` |
| RA9 | The server fails in the middle of a download | No file, and a message | — | 🧪 `history.spec.ts` |
| RA10 | A link with a filter, or "Back" | The same list again, also for an environment that no longer exists | — | ✅ e2e S15, 🧪 `history.spec.ts` |
| RA11 | A date that can't be read is sent to the server | Refused. It never means "all" | HTTP 400 | 🧪 `TestWhoIsSignedInReadsTheAuditLog` |
| RA12 | The server can't be reached after the filter changed | A message and no rows of the old filter; the fields stay, to try again | — | 🧪 `history.spec.ts` |
| RA13 | Hundreds of thousands of old runs | The search reads a small index, not the documents of the runs | — | 🧪 `TestTheRunsOfTheLastHourAreFoundWithoutReadingAllRuns` |

## 25. Safety rules in the app

An administrator makes an environment stricter than the settings file ([design §7.3](design.md#73-safety-rules-in-the-app)).

| # | Case | What happens | Result and exit code | Proof |
|---|---|---|---|---|
| SR1 | Release week: only runs of 20 s, on one target | They count at once, without a restart. A longer experiment can't be saved or started any more | HTTP 422 `GUARDRAIL_EXCEEDED` | ✅ e2e S32, 🧪 `TestSafetyRulesAreSetInTheAppAndCountAtOnce` |
| SR2 | A run waits while the rules get stricter | Checked again when an agent takes it. Nothing is touched | `Rejected` 2 | ✅ e2e S32, 🧪 `TestRulesMadeStricterWhileWaitingAreRespected` |
| SR3 | A run is active while its fault is switched off | It goes on and is undone as planned | as metrics say | ✅ e2e S32, 🧪 `TestARunningExperimentKeepsItsRules` |
| SR4 | An administrator asks for more than the file allows | Refused, with every reason | HTTP 422 | ✅ e2e S32, S15, 🧪 `TestRulesOfTheAppCanOnlyBeStricterThanTheFile` |
| SR5 | Two administrators change the rules at once | The second one is told, and sees the new rules | HTTP 409 | ✅ e2e S32, 🧪 `ConcurrentRuleChangesHaveOneWinner`, `pages.spec.ts` |
| SR6 | A tester or a viewer tries | Refused. The page isn't in their menu | HTTP 403 | ✅ e2e S32, S15, 🧪 `TestRolesDecideWhatIsAllowed` |
| SR7 | A fault is switched off | It isn't in the form, and a saved experiment with it can't start | HTTP 403 `FAULT_NOT_ALLOWED` | ✅ e2e S32, S15 |
| SR8 | Half of 12 containers, the file allows 3, the app 1 | One is chosen | dry run shows 1 | ✅ e2e S32, 🧪 `TestOfFileAndServerTheAgentTakesTheFewerTargets` |
| SR9 | Opening hours set in the app | As with hours of the file: outside them nothing starts | HTTP 409 `OUTSIDE_WINDOW` | ✅ e2e S32, S15, 🧪 `TestOpeningHoursSetInTheAppCount` |
| SR10 | The settings file has hours | The app shows them, and nobody can change them there | HTTP 422 | 🧪 `TestAnAdministratorSeesTheFileAndWhatWasSet` |
| SR11 | `chaosctl run` on the same database | It obeys the same rules | `Rejected` 2 | ✅ e2e S32, 🧪 `TestTheCLIKeepsTheRulesSetInTheApp` |
| SR12 | The file becomes stricter after the rules were set | The stricter one counts | — | 🧪 `TestOfFileAndRulesTheStricterOneCounts` |
| SR13 | A new fault is added to the file later | It works at once. Switched off is only what an administrator switched off | — | 🧪 `TestSwitchingOffFaultsLeavesTheOthersToTheFile` |
| SR14 | The database holds a rule that this version doesn't know | Nothing starts until the server is updated. A rule is never ignored | HTTP 503, `chaosctl run` 3 | 🧪 `TestARuleThatCantBeReadStopsNewRuns`, `TestRulesAreStoredWithoutLosingAnything` |
| SR15 | Who made the rules stricter, and what were they before? | The audit log has the name, the time, and the old and new value of what changed | — | ✅ e2e S32 |
| SR16 | The page is left with changes that were not saved | It asks first | — | ✅ e2e S15 |
| SR17 | A limit of 0, or a time zone that doesn't exist | Refused, and the message says what to write. To allow no fault at all, switch every fault off | HTTP 422 | 🧪 `TestSafetyRulesThatCantBeSetChangeNothing`, `safety-rules.spec.ts` |

## 26. Schedules and random experiments

A schedule starts a saved experiment by itself, with the same checks as a start by hand ([design §18](design.md#18-schedules-and-random-experiments)). "Skipped" means: nothing starts, the reason is on the page, in the audit log and in a message, and the next planned time stays.

| # | Case | What happens | Result and exit code | Proof |
|---|---|---|---|---|
| SH1 | The planned time comes | It starts once, in the name of the person who saved the schedule. The run, the results and the audit log name the schedule | as a start by hand | ✅ e2e S33, S15, 🧪 `TestOneOfSeveralServersStartsARunThatIsDue` |
| SH2 | Several servers look at the same moment | One of them starts it | — | 🧪 `ADueScheduleIsClaimedOnce` on both stores |
| SH3 | A server dies after the start and before it wrote it down | Another one finds the run and starts nothing | — | 🧪 `TestAServerThatDiesAfterTheStartDoesNotStartItTwice` |
| SH4 | The server was off for less than 10 minutes | It starts late, once | as a start by hand | ✅ e2e S33 |
| SH5 | The server was off for longer | Skipped. It doesn't catch up | — | 🧪 `TestWhyAPlannedRunDoesNotStart` |
| SH6 | Someone else tests the same target at that moment | Skipped, with the run that holds it | — | ✅ e2e S33, 🧪 `TestWhyAPlannedRunDoesNotStart` |
| SH7 | Its last run has not ended, or needs attention | Skipped | — | 🧪 `TestAPlannedRunWaitsForTheEndOfTheOneBefore` |
| SH8 | **Stop everything** was pressed, the rules are stricter now, or the environment is closed | Skipped, with the reason | — | 🧪 `TestWhyAPlannedRunDoesNotStart` |
| SH9 | The person who saved it is disabled, or may only read now | Skipped, until someone else saves the schedule | — | 🧪 `TestWhyAPlannedRunDoesNotStart` |
| SH10 | The service belongs to another team | The schedule can't be saved. If the service got its owner later: skipped | HTTP 403 `NEEDS_APPROVAL` | 🧪 `TestAScheduleThatCantWorkIsNotSaved`, `TestWhyAPlannedRunDoesNotStart` |
| SH11 | A member of the team planned it, then somebody from outside changed the experiment | Skipped, until a member of the team saves the schedule again | — | 🧪 `TestWhyAPlannedRunDoesNotStart` |
| SH12 | An experiment is improved after it was planned | The newest version runs | — | 🧪 `TestAPlannedRunUsesTheNewestVersion` |
| SH13 | Several experiments are chosen | One of them is picked at random. A second try picks the same one | — | ✅ e2e S33, 🧪 `TestThePickIsRandomButTheSameForASecondTry` |
| SH14 | A surprise between two times | It starts at a random moment between them. The app shows the time span only | — | ✅ e2e S33, 🧪 `TestASurpriseStartsAtARandomMomentOfItsTimeSpan` |
| SH15 | The clock changes to summer time | It starts at the same time of the day | — | 🧪 `TestTheNextStart` |
| SH16 | The environment is closed on one of the chosen days | The schedule can't be saved, and the message names the day | HTTP 409 `OUTSIDE_WINDOW` | 🧪 `TestAScheduleThatCantWorkIsNotSaved` |
| SH17 | An experiment of a schedule is archived | Refused, with the name of the schedule | HTTP 409 `IN_USE` | ✅ e2e S33, 🧪 `TestSchedulesAreCreatedChangedAndDeleted` |
| SH18 | A viewer opens the page | Reads everything, changes nothing | HTTP 403 | ✅ e2e S33, S15 |
| SH19 | Two people change the same schedule | The second one is told | HTTP 409 | 🧪 `TestSchedulesAreCreatedChangedAndDeleted`, `pages.spec.ts` |
| SH20 | It is switched off | Nothing starts, and nobody gets a message | — | ✅ e2e S33, 🧪 `TestASwitchedOffScheduleStartsNothing` |
| SH21 | People should know before | A message 10 minutes before, and one if it didn't start. Each once | — | ✅ e2e S33, 🧪 `TestPeopleAreToldAboutPlannedRuns` |
| SH22 | The database fails at the planned time | Tried again every minute, for 10 minutes | — | 🧪 `TestADatabaseThatFailsMeansAnotherTry` |

## 27. Several clusters

One server, and agents in each cluster ([design §23](design.md#23-several-clusters), [how to add a cluster](../deploy/README.md#one-more-cluster)). The end-to-end tests make a second local cluster, connect the two through https, and throw it away.

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| MC1 | One run in each cluster at the same time | They don't wait for each other. Each cluster loses one pod of its own, killed by its own agent | `Passed` 0, twice | ✅ e2e D09 |
| MC2 | The way in for agents was not opened | The address answers as if it didn't exist | HTTP 404 | ✅ e2e D09, 🧪 `TestChartWayInForAgentsIsClosedUntilItIsOpened` |
| MC3 | Somebody calls the open way in without a token, or tries the people's part with the token of an agent | Refused | HTTP 401 | ✅ e2e D09 |
| MC4 | Agents are installed with the token of the other cluster | They stop, and their log names both clusters. The app doesn't show them, and nothing is touched | — | ✅ e2e D10, 🧪 `TestAnAgentInTheWrongClusterStopsAndTouchesNothing` |
| MC5 | A run waits while only the wrong agents are there | It goes on waiting. With the right token it starts by itself | `Passed` 0 | ✅ e2e D10 |
| MC6 | An agent that doesn't check by itself, for example an older version | It gets no work, and isn't shown as connected | HTTP 403 | ✅ e2e D09, 🧪 `TestTheServerGivesWorkOnlyToTheRightCluster` |
| MC7 | The connection between the clusters is cut during a run | The agent ends the run by itself after 40 seconds. The dashboard says that no agent is connected there; the other cluster notices nothing | `Inconclusive` 2 | ✅ e2e D11 |
| MC8 | The connection is back | The agents go on by themselves, and the next run works | `Passed` 0 | ✅ e2e D11 |
| MC9 | `chaosctl run` or `cleanup` with the wrong context on some computer, and the environment names its cluster | Refused before anything is asked or changed there | error, "belongs to the cluster" | 🧪 `TestNoFaultReachesAClusterOfAnotherEnvironment` |
| MC10 | The cluster doesn't answer when the agent starts | It tries again until it does | — | 🧪 `TestAnAgentWorksInTheClusterOfItsEnvironment` |
| MC11 | During an update, a new agent meets the old server first, which doesn't ask for the cluster | Within 10 seconds the agent notices that the new server does, and gets work. In the wrong cluster it stops | — | ✅ e2e D09, 🧪 `TestAnAgentThatMetTheOldServerFirstGetsWorkAfterTheUpdate`, `TestAnAgentStopsWhenAnUpdateShowsThatItIsInTheWrongCluster` |
| MC12 | Two environments, or only agents, without `clusterId`; an address with `http` | Helm refuses and says what is missing | nothing is installed | 🧪 `TestChartRefusesAnIncompleteSetup` |
| MC13 | A second cluster with agents only | No web app, no server, no address, the same rights as in the first cluster | — | ✅ e2e D09, 🧪 `TestChartInstallsOnlyAgentsInAFurtherCluster` |

## 28. Pipelines

A build starts a saved experiment through the server with `chaosctl run NAME --server URL` ([design §17](design.md#17-jenkins-integration)). In the end-to-end tests a build is `chaosctl` in a container that knows only the address of the app and a token (S34–S36), or a build of a real Jenkins (J01–J05).

| # | Case | What happens | Result | Proof |
|---|---|---|---|---|
| PL1 | The service tolerates the fault | The log of the build shows the run live. JUnit and JSON files are written, and the run in the app links to the build | `Passed` 0 | ✅ e2e S34, J01 |
| PL2 | The service has a weakness | The release stops | `Failed` 1 | ✅ e2e S34, J02 |
| PL3 | Jenkins repeats the stage, with the same key | The first run is shown again with its result. Nothing breaks twice | exit code of the first run | ✅ e2e S34 |
| PL4 | The answer to the start is lost | The next try sends the same key, so there is one run | as usual | 🧪 `TestAnAnswerThatGotLostDoesntStartASecondRun` |
| PL5 | A rule refuses the run: **Stop everything** is on, a closed time window, a busy target | Nothing starts. JUnit shows "skipped" with the reason | `Rejected` 2 | ✅ e2e S36, J04, 🧪 `TestARefusalOfARuleIsExit2AndSkipped` |
| PL6 | The build is stopped | `chaosctl` asks the server to end the run. Jenkins ends `chaosctl` after a few seconds, so the last block of the stage waits until the fault is undone | `Inconclusive` 2 | ✅ e2e S35, J03 |
| PL7 | It is stopped in the moment in which the run starts | The run is ended too | `Cancelled` 2 | 🧪 `TestABuildThatStopsWhileItStartsLeavesNoRun` |
| PL7a | It is stopped while the server restarts | `chaosctl` keeps asking until the server is back | `Cancelled` 2 | 🧪 `TestAStopIsNotForgottenWhileTheServerRestarts` |
| PL8 | `chaosctl` is killed | The run goes on, because the server owns it. `chaosctl abort` with the key ends it and waits for the rollback | `abort` 0 | ✅ e2e S35 |
| PL9 | `chaosctl abort` for a build that never came to its run, or whose run is over | Nothing to do | `abort` 0 | ✅ e2e S35, 🧪 `TestAbortEndsTheRunOfAKey` |
| PL10 | The rollback failed | The message names the page of the run, where **Retry rollback** is | 4, also from `abort` | 🧪 `TestTheExitCodeIsTheOneOfTheRun`, `TestAbortSaysWhenAFaultMayStillBeActive` |
| PL11 | The server restarts during a build | `chaosctl` connects again and shows every event once | as usual | ✅ e2e S35, 🧪 `TestABuildSurvivesARestartOfTheServer` |
| PL12 | The server stays away for 5 minutes, or a connection goes silent | It gives up with the address of the run, which goes on. A silent connection is replaced after 45 seconds | 3 | 🧪 `TestABuildGivesUpWhenTheServerStaysAway`, `TestASilentConnectionIsReplaced` |
| PL13 | A wrong, replaced or ended token, or a disabled account | Refused | 3 `BAD_TOKEN` | ✅ e2e S36, 🧪 `TestTheTokenOfAPipeline` |
| PL14 | Somebody uses the token for something else: change an experiment, accounts, **Stop everything**, approve | Refused | HTTP 403 | ✅ e2e S36, 🧪 `TestAPipelineMayOnlyStartWatchAndEndRuns` |
| PL15 | Somebody signs in with the name of a pipeline, or uses a stolen session as a token | Refused | HTTP 401 | ✅ e2e S36, 🧪 `TestThePipelineAccountHasNoPassword`, `TestTokensAndSessionsAreNotInterchangeable` |
| PL16 | A pipeline ends the run of a person or of another pipeline | Refused; that run goes on | HTTP 403, exit 3 | ✅ e2e S36 |
| PL17 | The service belongs to another team | Refused, naming the team: a build can't wait for an approval. In that team, the account may start it | `Rejected` 2 | ✅ e2e S36 |
| PL18 | Somebody from outside the team changed the experiment last | Refused, naming that person, until somebody of the team saves it again | `Rejected` 2 | ✅ e2e S36, 🧪 `TestAPipelineDoesntStartWhatAnOutsiderChanged` |
| PL19 | Two experiments have the same name, none has it, or a file is given | Nothing starts; the message lists the IDs, or says what to do | 3 | ✅ e2e J04, 🧪 `TestWhatTheBuildDidWrongIsExit3` |
| PL20 | The address sends `chaosctl` on to another host | The token isn't sent there | 3 | 🧪 `TestATokenIsNeverSentToAnotherHost` |
| PL21 | An administrator adds a pipeline and its token | The token is shown once. A new one replaces the old one at once | — | ✅ e2e S15, 🧪 `pages.spec.ts` |
| PL22 | The build starts the experiment before its own rollout is done | As soon as an old pod goes, the run ends without a verdict (K46). Wait with `kubectl rollout status` first, as the [Jenkinsfile](../examples/jenkins/Jenkinsfile) says | `Inconclusive` 2 | 🧪 `TestARolloutFromBeforeTheRunCountsOnceItReplacesPods` |
| PL23 | Jenkins itself is restarted during the run | The run goes on and ends as planned, because the server owns it. Jenkins finds after some minutes that `chaosctl` is gone (10 when we measured) and marks the build as unstable. Nothing goes to production | as planned; Jenkins says -1 | ✅ e2e J05 |
