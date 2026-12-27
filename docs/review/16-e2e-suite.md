# 16 · End-to-end suite and test strategy

🟪 Test code · Go `testing`, build tag `e2e` · [`test/e2e/e2e_test.go`](../../test/e2e/e2e_test.go) · about 1,500 lines with the server scenarios and the report writer · [back to the guide](README.md)

## Role

The **proof** that the whole thing works against real systems: the real `chaosctl` binary, real Docker, real Toxiproxy, real Prometheus, and four real language stacks. Unit tests (in each component's file) prove each piece alone in seconds. This suite proves they work together, in about 7 minutes plus image builds.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [e2e_test.go:49-57](../../test/e2e/e2e_test.go#L49) | Constants: the gateway error-rate query, the container count |
| 2 | [e2e_test.go:71-146](../../test/e2e/e2e_test.go#L71) | `TestMain`: build the binary → `compose up --build --wait` → wait for baseline < 1 % errors |
| 3 | [e2e_test.go:561-612](../../test/e2e/e2e_test.go#L561) | **`scenario` and `assertInvariants`**: the safety net that runs after every scenario |
| 4 | [e2e_test.go:153-539](../../test/e2e/e2e_test.go#L153) | The 30 scenarios (00–29). Each is a few lines |
| 5 | [e2e_test.go:617-709](../../test/e2e/e2e_test.go#L617) | The polyglot check (00) and `replicaFault` (04–07) |
| 6 | [e2e_test.go:711-950](../../test/e2e/e2e_test.go#L711) | Helpers: run the binary, run it in the background and wait for a line, Prometheus, toxics |

## How it works

```mermaid
flowchart TB
    M["TestMain"] --> B["go build chaosctl"]
    B --> U["docker compose up --build --wait<br/>(skip with E2E_SKIP_UP=1)"]
    U --> BL["wait: gateway errors < 1 %"]
    BL --> S["for each scenario 00…27"]
    S --> F["fn(t): run chaosctl, assert exit code + text"]
    F --> INV["t.Cleanup: assertInvariants<br/>(runs even if the scenario failed)"]
    INV --> I1["no chaos-* toxic and<br/>no Docker marker left"]
    INV --> I2["all 17 containers running and healthy"]
    INV --> I3["gateway back under 1 % errors"]
    I3 --> S
    S -- done --> RP["dated report in docs/reports"] --> D["compose down -v<br/>(keep with E2E_KEEP=1)"]
```

The invariants are the point: **every scenario, pass or fail, must leave the mesh exactly as it found it.** A scenario that passes but leaves a toxic behind fails the suite.

| # | Scenario | Exit | Proves |
|---|---|---|---|
| 00 | Every stack speaks the contract | — | 4 stacks, 14 buckets each, all 12 cross-stack pairs carry calls |
| 01 | Dry run | 0 | Nothing injected |
| 02 | Optional dependency slow | 0 Passed | Hypothesis held |
| 03 | Critical dependency slow | 1 Failed | Abort rule stops the run early |
| 04–06 | Stop 1 of 2 (Java, .NET, Node.js) | 0 Passed | Exactly 1 running during the fault, 2 after |
| 07 | Pause 1 of 2 (Go) | 1 Failed | Pause is caught, then unpaused |
| 08 | Single replica | 2 Skipped | Never takes a service down |
| 09 | Already unhealthy | 2 Skipped | Pre-check refuses to start |
| 10 | Query has no data | 3 Error | Empty is never zero |
| 11 | Not opted in | 2 Rejected | Opt-in enforced |
| 12 | 1 hour duration | 2 Rejected | Guardrail enforced |
| 13 | Prometheus stopped mid-run | 2 Inconclusive | Blind → abort → rollback |
| 14 | User abort | 2 Inconclusive | Ctrl+C path rolls back and stops early |
| 15 | `kill -9` of chaosctl | 0 (cleanup) | The fault leaks, and `cleanup` removes it |
| 16 | Same idempotency key twice | 2 | One run, same answer |
| 17 | Second run on a locked target | 2 Rejected | `TARGET_BUSY`; the lock works between two runs |
| 18 | Rollback record lost | 0 (cleanup) | `cleanup --run-id --fault` restores from the markers alone; a typo in `--fault` is refused |
| 19 | Fault lost mid-run | 2 Inconclusive | A fault that vanished is noticed, not counted as Passed |
| 20 | Extra traffic that is not allowed; k6 missing | 2 Rejected, 3 Error | Nothing is injected without its traffic |
| 21 | How much traffic, without a server | 0 Measured | The search stops at the step that breaks |
| 22 | `kill -9` of two runs, no `cleanup` | 0 (cleanup) | The [watchdog](28-watchdog.md) removes both faults after their end time, and not before |
| 23 | Outside the [time window](30-time-windows.md) | 2 Rejected | Nothing begins; a dry run is allowed |
| 24 | A critical dependency never answers | 1 Failed | Callers wait until their limit; measured while the fault is active, as in 25–27 |
| 25 | Connections to an optional dependency cut | 0 Passed | Callers do without it at once |
| 26 | A narrow line | 0 Passed | A little slower, and still fine |
| 27 | Answers in small pieces | 1 Failed | Too slow without one error |
| 28 | Old runs: `runs`, `prune` | 0 | Runs that ended go; a killed one stays, and its fault can still be undone. SQL Server only: the runs are made older with SQL |
| 29 | A login that may not create tables | 3, then 0 Passed | It is told what an administrator must do; after that it only reads and writes rows. SQL Server only |

How to run it:

```powershell
go test -tags e2e -timeout 40m -count=1 -v ./test/e2e/
```

Last results (2026-12-24, all three full suites, at the end of Phase 5): command line on SQL Server **23/24** ([report](../reports/e2e-2026-12-24_085829-sqlserver.md)), server **35/36** ([report](../reports/e2e-2026-12-24_073529-server.md)), cluster **35/35** ([report](../reports/e2e-2026-12-24_091413-cluster.md)). The two that failed passed after their fix, together with the scenarios related to it ([command line](../reports/e2e-2026-12-24_091214-sqlserver.md), [server](../reports/e2e-2026-12-24_084100-server.md)). Each step has its own reports in the [work log](../progress.md#work-log-the-task-lists-so-far).

**Stop the watchdog of your own local setup first**, because it would clean up the same demo services. The scenarios 22, S25 and S26 refuse to run beside it:

```powershell
docker compose -f examples/server/docker-compose.yml stop watchdog
```

### Run only some scenarios

For a pull request, run the smoke scenarios and the related scenarios of each suite that the change touches. The full suites run at the end of a phase. After a failure, fix it and rerun only the scenarios related to the fix. The [rule](../../CLAUDE.md#shipping-gate) lists the smoke scenarios. `-run` takes the test and the start of the scenario names:

```powershell
# the CLI scenarios 04 and 07 (with E2E_STORAGE and the DSN set as for the full suite)
go test -tags e2e -timeout 40m -count=1 -v -run 'TestMesh/(04|07)' ./test/e2e/
# S03 of the server suite
$env:E2E_SUITE = "server"; go test -tags e2e -timeout 40m -count=1 -v -run 'TestServer/S03' ./test/e2e/
# C05 and C06 of the cluster suite
$env:E2E_SUITE = "cluster"; go test -tags e2e -timeout 60m -count=1 -v -run 'TestCluster/(C05|C06)' ./test/e2e/
# all scenarios of the Helm chart
$env:E2E_SUITE = "cluster"; go test -tags e2e -timeout 60m -count=1 -v -run 'TestDeployment' ./test/e2e/
# a cluster with several nodes, made for the run and thrown away
$env:E2E_SUITE = "nodes"; go test -tags e2e -timeout 30m -count=1 -v -run 'TestNodes' ./test/e2e/
# the basic pod cases on the Kubernetes of Docker Desktop. For kind: $env:E2E_KUBE_CONTEXT = "kind-chaos"
$env:E2E_SUITE = "pods"; go test -tags e2e -timeout 30m -count=1 -v -run 'TestPods' ./test/e2e/
# the stage for pipelines in a real Jenkins
$env:E2E_SUITE = "jenkins"; go test -tags e2e -timeout 40m -count=1 -v -run 'TestJenkins' ./test/e2e/
```

The safety net after each scenario runs as usual, and the run writes its own dated report.

### The overall test strategy

| Layer | Where | Speed | Catches |
|---|---|---|---|
| Unit tests with fakes | `internal/**/*_test.go`, more than 200 tests, plus the storage conformance suites | ~10 s | Logic: every runner path, every adapter edge case |
| `chaosctl validate` | CI, on experiment files | < 1 s | Broken experiments before they run |
| E2E on the mesh | this file, 30 scenarios (00–29) | ~14 min + builds | Integration: real binary, real Docker/Toxiproxy/Prometheus, 4 stacks |
| E2E on one cluster | [pods_test.go](../../test/e2e/pods_test.go), 5 scenarios (P01–P05), `E2E_SUITE=pods` | ~3 min | RBAC, contexts, real pod restarts, a killed `chaosctl`; on the Kubernetes of Docker Desktop or on kind ([design §32.7](../design.md#327-kubernetes-on-kind)) |
| E2E on the local cluster | [cluster_test.go](../../test/e2e/cluster_test.go), 26 scenarios (C01–C26), `E2E_SUITE=cluster` | ~27 min | Chaos Mesh faults, the agent's limited rights, a fault that spreads, a deploy during a run ([24](24-chaosmesh-injector.md), [25](25-mesh-on-kind.md)) |
| E2E of the installation | [deploy_test.go](../../test/e2e/deploy_test.go), 9 scenarios (D01–D08, D12), also in `E2E_SUITE=cluster` | ~20 min | The Helm chart: rights, network, https, updates and removal during a run ([32](32-cluster-deployment.md)) |
| E2E with two clusters | [clusters_test.go](../../test/e2e/clusters_test.go), 3 scenarios (D09–D11), also in `E2E_SUITE=cluster` | ~10 min | Agents of a second cluster: the way in, the wrong cluster, a cut connection ([36](36-several-clusters.md)) |
| E2E on several nodes | [nodes_test.go](../../test/e2e/nodes_test.go), 7 scenarios (N01–N07), `E2E_SUITE=nodes` | ~6 min | `chaosctl` with a pod that belongs to its node, a node that fails or is emptied during a run, a deploy, a deleted namespace and disruption budgets ([10](10-kubernetes-injector.md), [38](38-changes-during-a-run.md)) |
| E2E in a real Jenkins | [jenkins_test.go](../../test/e2e/jenkins_test.go), 5 scenarios (J01–J05), `E2E_SUITE=jenkins` | ~6 min | The stage that people copy: result of the build, test result, a stopped build, a restart of Jenkins ([37](37-pipelines.md)) |

The chaos server has its own scenarios, S01–S37, run with `E2E_SUITE=server` and followed by the same safety check: [22](22-server-packaging.md).

## Review checklist

- [ ] Are the 30 scenarios the right set? Is a scenario missing for a rule you care about? (TARGET_BUSY is now 17, the lost record 18, a fault undone by someone else 19. [scenarios.md](../scenarios.md) marks every case that only has unit tests.)
- [ ] Scenario 14 runs the runner in-process instead of sending a real signal, because Go cannot send SIGINT to another process on Windows. The CLI's signal handling itself is not exercised by e2e. Acceptable?
- [ ] The suite needs Docker and ports 8080, 8474, 9090 free. Will it run in your CI?

## Open points


> **Fixed on 2026-12-11.** Every point below is fixed. How, and the test that proves it: [Open points and fixes](README.md#open-points-and-fixes).

1. **The container-count invariant is looser than it should be.** `assertInvariants` accepts `len(cs) >= 16` (now `== meshContainers`, [e2e_test.go:602](../../test/e2e/e2e_test.go#L602)), but the mesh has 17 containers and the constant `meshContainers = 17` is defined and never used. A scenario that leaves one container permanently missing would still pass the invariant. **Suggested fix:** use `meshContainers`. *Low, but it is the safety net.*
2. **No `TARGET_BUSY` scenario.** The lock is unit-tested only. (Now scenario 17.)

## Tests that prove it

This file *is* the proof. Every run writes a dated report to [docs/reports/](../reports/), failures included; the latest passed 22/22 on [SQL Server](../reports/e2e-2026-12-23_171341-sqlserver.md).

## Decision

**Keep, in the core project**, as the acceptance test (see [components §5](../components.md#5-what-should-become-separate-projects) for why it can't move out). Point it at the lab via an env var once the lab is a separate repository.
