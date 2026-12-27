# Code review guide

This guide walks through the code **one component per file**, in the order that makes each file readable with only the previous ones in mind. For what each component *is* and whether you need it, start with [../components.md](../components.md).

Every file has the same sections:

1. **Role**: what it does for the chaos service, in a few lines.
2. **Read in this order**: the files and line ranges, with links.
3. **How it works**: a diagram and a step-by-step explanation.
4. **Review checklist**: questions to ask while reading.
5. **Open points**: things I noticed while writing this guide. All 12 are now fixed: see [Open points and fixes](#open-points-and-fixes).
6. **Tests that prove it**.
7. **Decision**: keep, defer or drop, and what you lose if you drop it.

## Review order

```mermaid
flowchart LR
    subgraph A["Part A: the core (read first)"]
        direction TB
        R1["01 Experiment model"] --> R2["02 Plugin contract"]
        R2 --> R3["03 Rollback"]
        R3 --> R17["17 Storage"]
        R17 --> R4["04 Safety"]
        R4 --> R5["05 Blast radius"]
        R5 --> R6["06 Runner ★"]
    end
    subgraph B["Part B: adapters"]
        direction TB
        R7["07 Prometheus"] --> R8["08 Toxiproxy"]
        R8 --> R9["09 Docker"]
        R9 --> R10["10 Kubernetes"]
    end
    subgraph C["Part C: edges"]
        direction TB
        R11["11 Report"] --> R12["12 CLI"]
        R12 --> R13["13 Image + Jenkins"]
    end
    subgraph D["Part D: test lab & proof"]
        direction TB
        R14["14 Demo mesh"] --> R15["15 Experiments & config"]
        R15 --> R16["16 E2E suite"]
        R16 --> R18["18 Phase 3 lab"]
    end
    subgraph E["Part E: server mode (Phase 2)"]
        direction TB
        R19["19 Server core"] --> R20["20 HTTP API"]
        R20 --> R21["21 Agent + recovery"]
        R21 --> R22["22 Packaging + e2e"]
        R22 --> R23["23 Web app"]
    end
    subgraph F["Part F: more faults (Phase 3)"]
        direction TB
        R24["24 Chaos Mesh faults"] --> R25["25 Services in the cluster"]
        R25 --> R26["26 Extra traffic"]
        R26 --> R27["27 Traffic limit"]
        R27 --> R28["28 Watchdog"]
    end
    subgraph G["Part G: for a whole group (Phase 2)"]
        direction TB
        R29["29 Teams and approvals"] --> R30["30 Time windows"]
        R30 --> R31["31 Messages"]
        R31 --> R32["32 In a cluster"]
    end
    A --> B --> C --> D --> E --> F --> G
```

**Why this order:** the experiment model (01) is the vocabulary every other package uses. The plugin contract (02) is the boundary between the core and the outside world. Rollback (03) and safety (04) are the two guarantees; storage (17, added later, hence its number) is where both keep their state, so read it between them. The runner (06) ties them together, so reading it last in Part A means every call in it is already familiar. Adapters (Part B) are just implementations of the contract from 02. The CLI (12) is mostly wiring. Part D is the proof that all of it works. Part E is the shared service on top: a server that queues runs and agents that execute them with the same core.

★ **The runner is the heart of the service.** If you only have time for one file, read [06-runner.md](06-runner.md).

| # | File | Component | Category | Code size | Time to review |
|---|---|---|---|---|---|
| 01 | [01-experiment.md](01-experiment.md) | Experiment model | 🟥 Core | 421 lines | 20 min |
| 02 | [02-plugin-contract.md](02-plugin-contract.md) | Plugin contract & registry | 🟥 Core | 189 | 15 min |
| 03 | [03-rollback.md](03-rollback.md) | Rollback record & executor | 🟥 Core | 248 | 30 min |
| 17 | [17-storage.md](17-storage.md) | Storage port, file + SQL Server providers | 🟥 Core + 🟧 Adapters | ~1000 | 40 min |
| 04 | [04-safety.md](04-safety.md) | Config, admission, target lock | 🟥 Core | 387 | 30 min |
| 05 | [05-blast-radius.md](05-blast-radius.md) | Target selection | 🟥 Core | 131 | 15 min |
| 06 | [06-runner.md](06-runner.md) | Run state machine ★ | 🟥 Core | 763 | 60 min |
| 07 | [07-prometheus.md](07-prometheus.md) | Metrics adapter | 🟧 Adapter | 100 | 15 min |
| 08 | [08-toxiproxy-injector.md](08-toxiproxy-injector.md) | Five ways to disturb a connection: slow, no answer, cut, narrow, in pieces | 🟧 Adapter | 535 | 30 min |
| 09 | [09-docker-injector.md](09-docker-injector.md) | Container stop / pause | 🟧 Adapter | 484 | 20 min |
| 10 | [10-kubernetes-injector.md](10-kubernetes-injector.md) | Pod kill | 🟧 Adapter | 365 | 20 min |
| 11 | [11-report.md](11-report.md) | JSON, JUnit, summary | 🟥 Core | 150 | 10 min |
| 12 | [12-cli.md](12-cli.md) | `chaosctl` commands | 🟥 Core | ~1,100 | 40 min |
| 13 | [13-packaging-and-jenkins.md](13-packaging-and-jenkins.md) | Dockerfile, Jenkinsfile | 🟨 Integration | ~100 | 10 min |
| 14 | [14-demo-mesh.md](14-demo-mesh.md) | 4-stack dummy services | 🟦 Test lab | ~900 | 30 min |
| 15 | [15-experiments-and-config.md](15-experiments-and-config.md) | Example YAML | 🟦 Test lab | 19 files | 15 min |
| 16 | [16-e2e-suite.md](16-e2e-suite.md) | End-to-end suite | 🟪 Test code | ~1,500 | 30 min |
| 18 | [18-phase3-lab.md](18-phase3-lab.md) | k6 load profiles, Chaos Mesh on kind | 🟦 Test lab | ~250 (YAML, JS) | 15 min |
| 19 | [19-control.md](19-control.md) | Server core: queue, leases, accounts | 🟥 Core | ~2,000 | 60 min |
| 20 | [20-api.md](20-api.md) | HTTP API | 🟥 Core | ~1,100 | 45 min |
| 21 | [21-agent.md](21-agent.md) | Agent, shared recovery | 🟥 Core | ~700 | 45 min |
| 22 | [22-server-packaging.md](22-server-packaging.md) | Server example, S01–S37 | 🟨 Integration + 🟪 Test code | ~900 | 30 min |
| 23 | [23-web-app.md](23-web-app.md) | Angular app, its image and browser tests | 🟥 Core + 🟨 Integration + 🟪 Test code | ~4,800 | 90 min |
| 24 | [24-chaosmesh-injector.md](24-chaosmesh-injector.md) | Chaos Mesh faults, services and faults per environment, cluster agent | 🟧 Adapter + 🟨 Integration + 🟪 Test code | ~1,300 | 45 min |
| 25 | [25-mesh-on-kind.md](25-mesh-on-kind.md) | The 10 services in the local cluster | 🟦 Test lab + 🟪 Test code | ~600 (mostly manifests) | 20 min |
| 26 | [26-extra-traffic.md](26-extra-traffic.md) | A fault under extra traffic, limits set in the app | 🟥 Core + 🟧 Adapter + 🟨 Integration + 🟪 Test code | ~1,500 | 45 min |
| 27 | [27-traffic-limit.md](27-traffic-limit.md) | How much traffic a service can take: search without a fault | 🟥 Core + 🟨 Integration + 🟪 Test code | ~1,000 | 40 min |
| 28 | [28-watchdog.md](28-watchdog.md) | The watchdog: removes faults when nobody else is left | 🟥 Core + 🟧 Adapters | ~350 | 30 min |
| 29 | [29-teams-and-approvals.md](29-teams-and-approvals.md) | Teams that own services, and the approval of a run | 🟥 Core + 🟨 Integration | ~900 | 40 min |
| 30 | [30-time-windows.md](30-time-windows.md) | When experiments may run | 🟥 Core | ~150 | 15 min |
| 31 | [31-messages.md](31-messages.md) | Messages in Microsoft Teams | 🟥 Core + 🟧 Adapter | ~450 | 30 min |
| 32 | [32-cluster-deployment.md](32-cluster-deployment.md) | The Helm chart | 🟨 Integration + 🟪 Test code | ~450 (mostly manifests) | 30 min |
| 33 | [33-results-and-audit.md](33-results-and-audit.md) | Old results, and who did what | 🟥 Core + 🟨 Integration | ~600 | 30 min |
| 34 | [34-safety-rules.md](34-safety-rules.md) | Safety rules that an administrator sets in the app | 🟥 Core + 🟨 Integration | ~500 | 30 min |
| 35 | [35-schedules.md](35-schedules.md) | Experiments that start by themselves, at a time or at a random moment | 🟥 Core + 🟨 Integration | ~900 | 35 min |
| 36 | [36-several-clusters.md](36-several-clusters.md) | One server, and agents in several clusters | 🟥 Core + 🟨 Integration | ~250 | 30 min |
| 37 | [37-pipelines.md](37-pipelines.md) | Pipelines such as Jenkins start experiments through the server | 🟥 Core + 🟨 Integration | ~700 | 40 min |
| 38 | [38-changes-during-a-run.md](38-changes-during-a-run.md) | What others do to the target during a run: deploys, deletions, evictions | 🟥 Core + 🟧 Adapter | ~350 | 25 min |

About **15 hours** for everything, or **3 hours** for Part A only.

## Open points and fixes

All 12 points raised by this guide were fixed on 2026-12-11. The per-file "Open points" sections keep the original text, so you can see what was wrong, and link back here.

| # | Where | Open point | Fix | Proof |
|---|---|---|---|---|
| 1 | [03](03-rollback.md#open-points), [06](06-runner.md#open-points) | If writing the rollback record failed, the runner only warned and injected anyway | The intent must be **stored** before each injection; if it can't be, that target is not touched and the run ends **Error**. A store that is down at start stops the run before the pre-check. Saves use their own timeout, never the run's context, so Ctrl+C can't stop a record being written | `TestNoInjectionWithoutStoredIntent`, `TestStoreDownAtStartInjectsNothing` |
| 2 | [04](04-safety.md#open-points) | A NeedsManualIntervention run lost its lock once the TTL passed | `safety.AcquireLock` takes over an expired lock only if the holder's record is gone or clean. `MayHaveActiveFault` (pending items, or ended exit 4) or a live heartbeat keeps the target **busy** until `cleanup` succeeds | `TestExpiredLockTakeoverRespectsHolderState` (5 holder states), `TestMayHaveActiveFault` |
| 3 | [04](04-safety.md#open-points) | `maxTargets` was ignored in percent mode | `blast.Select` caps the count by `guardrails.maxTargets` in every mode and says so (`cappedBy` in the report) | `TestMaxTargetsCapsEveryMode`, `TestMaxTargetsCapsPercentMode` |
| 4 | [06](06-runner.md#open-points) | One bad sample failed the run | Optional `for:` on each steady-state check: the value must stay out of bounds that long. Default 0 keeps the strict behaviour. Validation: `for` ≥ 0 and shorter than `duration`. The replica-stop experiments keep 10 %: a `[30s]` rate window already spreads a 3 s blip over ~30 s, so `for` can't remove it ([prometheus.md](../prometheus.md#reading-rate30s)) | `TestSteadyStateForToleratesShortBlip`, `TestCheckForMustBeShorterThanDuration` |
| 5 | [04](04-safety.md#open-points), [13](13-packaging-and-jenkins.md#open-points) | The lock lived in one state dir | **Pluggable storage** ([17](17-storage.md)): with `storage.provider: sqlserver` every agent shares one lock table (and records and reports) | Conformance suite on SQL Server (`ConcurrentTryLockHasOneWinner`…), e2e 17 on SQL Server from two state dirs |
| 6 | [09](09-docker-injector.md#open-points) | Docker faults couldn't be swept | A **marker volume** `chaos-<run>-<container>`, labelled with the run ID, is created before the container is touched and removed after rollback. `Sweep` restores every container of a run from the markers alone; `cleanup --run-id ID --fault docker.container-stop` works with no record | `TestSweepRestoresFromRunIDAlone`, e2e 18, invariant "no markers left" |
| 7 | [09](09-docker-injector.md#open-points) | A crash after rollback's restart gave NeedsManualIntervention | `Verify` says "still faulty" only while our marker exists (or the container is paused). Down after rollback = the service failed to recover → **Failed** | `TestCrashAfterRestartIsNotStillFaulty` |
| 8 | [10](10-kubernetes-injector.md#open-points) | Pod kill never ran on a real cluster | Ran on kind: Passed, not opted in, disallowed context, cleanup after a context switch ([design §32.7](../design.md#327-kubernetes-on-kind)). Also found: a disallowed context was an Error after the pre-check; it is now **Rejected at admission** | `TestAdmitKubeContext`, manual kind runs |
| 9 | [13](13-packaging-and-jenkins.md#open-points) | Image and Jenkinsfile never built or run | Image built. It was distroless (no shell: a Jenkins agent could not run it) → now Alpine, non-root. The Jenkinsfile now uses shared SQL Server storage. Its script ran in the image as a pod with least-privilege RBAC: Passed. A real Jenkins controller is still the pilot's job | kind agent-pod run |
| 10 | [12](12-cli.md#open-points) | `cleanup` used the current kube context | The run resolves its context at start and records it; `cleanup` uses the recorded one | Kind: cleanup with the current context switched to a disallowed one succeeded |
| 11 | [12](12-cli.md#open-points) | `abortContext`'s goroutine leaked | `stop()` closes the channel after `signal.Stop` | Code |
| 12 | [16](16-e2e-suite.md#open-points) | e2e accepted 16 containers | Invariant uses `meshContainers` (exactly 17), and checks no Docker markers are left. New scenarios 17 (TARGET_BUSY) and 18 (lost record) | e2e runs, [docs/reports/](../reports/) |

### Gaps from the scenario catalogue (G1–G4)

Found while writing [scenarios.md](../scenarios.md), and fixed the same day. None left a fault running. Each could let a run go further than intended, or report the wrong result.

| # | Where | Gap | Fix | Proof |
|---|---|---|---|---|
| G1 | [05](05-blast-radius.md#open-points) | `minHealthyRemaining: 0` allowed a full outage of a single-replica service, though `allowFullOutage` is refused | Selection always keeps one target healthy unless `allowFullOutage` (always refused for now). A single replica is now `Skipped`, with a reason that names `allowFullOutage` | `TestZeroMinHealthyIsNotAFullOutage`; live dry run of `payments` with `minHealthyRemaining: 0` → Skipped |
| G2 | [10](10-kubernetes-injector.md#open-points) | A scale-down during a pod-kill run made recovery impossible → false `Failed` | `Resolve` records the workloads behind the pods (Deployment above its ReplicaSet, StatefulSet, DaemonSet) and their desired replicas. `Verify` lowers its bar by however much they were scaled down. Needs `get` on those workloads ([rbac.yaml](../../examples/kubernetes/rbac.yaml)); without it, the old bar stays | `TestScaleDownDuringRunLowersTheBar` |
| G3 | [06](06-runner.md#open-points) | An unreachable Kubernetes API, Docker daemon or Toxiproxy during verification counted as "not recovered" → `Failed` | New `plugins.ErrPlatformUnavailable`. Every plugin's `Verify` returns it when the platform can't be asked (a removed container is still a plain error). The runner treats it like missing metrics → `Inconclusive` | `TestPlatformUnreachableDuringVerifyIsInconclusive`, `TestVerifyUnreachableAPIIsPlatformUnavailable`, `TestVerifyTellsUnreachableFromGone`, `TestCheckActiveNoticesLostToxic` |
| G4 | [02](02-plugin-contract.md#open-points), [06](06-runner.md#open-points) | A fault that vanished mid-run (Toxiproxy restarted, someone started the stopped container) went unnoticed → the run could say `Passed` | New optional `plugins.ActiveChecker`, implemented by Toxiproxy and Docker (pod kill is instant). The runner checks every observation tick; a lost fault ends observation → `Inconclusive`. **Found live:** a Toxiproxy restart also drops every connection, so the error rate broke at the same time and the run said `Failed`. Now a break seen after the fault was last confirmed in place, in a run whose fault was lost, is not evidence | `TestFaultLostMidRunIsInconclusive`, `TestBreakAfterFaultLostIsNotEvidence`, `TestCheckActiveNoticesRestartedContainer`; e2e 19; a live Toxiproxy restart → Inconclusive |

### Code review findings (CR1–CR8)

A high-effort code review of the whole codebase, run after G1–G4, found 8 bugs. All are fixed, each with a test.

| # | Where | Finding | Fix | Proof |
|---|---|---|---|---|
| CR1 | [12](12-cli.md) | `cleanup --run-id … --fault <typo>` printed "✓ clean" while the fault stayed. The saved stand-in record then hid the right `--fault` from every retry | `lostRecord` refuses an unknown fault type (exit 3). The executor's sweep counts an unknown plugin as a sweep error, not as clean | `TestLostRecordRejectsUnknownFault`, `TestSweepOfUnknownFaultIsNotClean`, e2e 18 |
| CR2 | [01](01-experiment.md), [03](03-rollback.md) | An `observation.interval` over 60s made a live run look dead (`StaleAfter`): a Jenkins retry or `cleanup` would roll back its fault mid-run and run the experiment twice | `observation.interval` must be at most 30s (`MaxObservationInterval`). A test keeps it under half of `StaleAfter` | `TestTimingLimits`, `TestHeartbeatIntervalFitsStaleAfter` |
| CR3 | [06](06-runner.md) | G4 missed abort rules: they were checked before the lost-fault check, so a Toxiproxy restart that tripped one ended `Failed` | Each tick checks the fault **before** sampling. A break (hypothesis or abort rule) that began after the last tick that confirmed the fault is not evidence → `Inconclusive`, naming why the fault could not be confirmed | `TestAbortWhileFaultUnconfirmedIsNotEvidence`, `TestBreakAfterFaultLostIsNotEvidence` |
| CR4 | [17](17-storage.md#open-points) | File storage: a takeover that found the lock was not its to take renamed it back over whatever was there, so a lock created in that moment was lost and two runs held one target | The takeover never moves the lock. One taker at a time (a `.takeover` file), and the lock is replaced only if it still names the old holder | `TestTakeOverNeverMovesForeignLockAndRecoversFromCrash` |
| CR5 | [12](12-cli.md) | `cleanup` lifted NeedsManualIntervention (and freed the lock) without looking at the target. Such a run usually has nothing pending | After rolling back, `cleanup` calls `Verify` on each rolled-back item. Still faulty → stays NeedsManualIntervention (exit 4). For a run that was already NeedsManualIntervention, "could not check" also keeps it | `TestCleanupKeepsNMIWhileTargetStillFaulty` (4 cases) |
| CR6 | [17](17-storage.md) | One unreadable run record failed `ListRuns`: with file storage every `run --idempotency-key`, `runs` and `cleanup --all` exited 3 | Both providers skip the damaged record in lists, with a warning. `LoadRun` of that run still reports it | `TestCorruptRecordIsSkipped`, `TestDamagedRowIsSkippedByListRuns` |
| CR7 | [01](01-experiment.md) | An abort rule with `for` ≥ `duration` was accepted but could never fire | Refused, as for steady-state checks | `TestTimingLimits` |
| CR8 | [01](01-experiment.md) | A negative `recovery.within` was accepted: recovery failed at once and the lock TTL shrank | Refused | `TestTimingLimits` |

### Code review findings on the Phase 3 lab (CR9–CR12)

A high-effort review of the k6 and Chaos Mesh change ([review 18](18-phase3-lab.md)), 2026-12-21. No Go code changed, so each fix is proven by reproducing the failure and running it again, not by a unit test. After the fixes, the e2e suite passed 20/20 on [file](../reports/e2e-2026-12-21_165223-file.md) and [SQL Server](../reports/e2e-2026-12-21_171309-sqlserver.md).

| # | Where | Finding | Fix | Proof |
|---|---|---|---|---|
| CR9 | [14](14-demo-mesh.md), [docker-compose.yml](../../examples/mesh/docker-compose.yml#L31) | A plain `up` on a machine without the images tried Docker Hub first for `chaos-mesh/svc-*`, the real Chaos Mesh project's namespace, before building. First seen with `pull_policy: missing`; leaving the policy out did the same | The four builder services have `pull_policy: build`: always build, never pull | All 4 images deleted, then `up -d --wait`: before, 4 "pull access denied"; after, 0 pull attempts, 4 built, 17 healthy |
| CR10 | [18](18-phase3-lab.md) | The `k6` service lived in the mesh project, whose every container the e2e suite requires running (`assertInvariants`); an exited or running k6 container broke that check | k6 has its own compose file and project (`chaos-load`) on the mesh network | During a k6 run: 17 containers in the mesh project, k6 in `chaos-load` ([scenarios LP9](../scenarios.md#142-k6-load-profiles-on-the-mesh)) |
| CR11 | [18](18-phase3-lab.md) | `step` called the stage it aborted in the capacity, but k6 thresholds count from the start of the run, so early stages dilute later failures and the abort lags | Requests are tagged with their stage; each stage has its own threshold; a custom summary prints only the reached stages and the capacity (last stage before the first over 5 %) | `K6_PROFILE=step`: summary table and capacity line ([scenarios LP6](../scenarios.md#142-k6-load-profiles-on-the-mesh)) |
| CR12 | [18](18-phase3-lab.md) | `STEP_INC=0` (or negative) made `stepStages()` loop forever: k6 hung in init | Every number must be a positive whole number and `STEP_DURATION` like 30s/2m/1h, or k6 refuses before any load | `k6 inspect` with `STEP_INC=0`, `-5`, `RAMP_MAX=abc`, `STEP_DURATION=2`, `STEP_START=400`: each refused, exit 107 ([scenarios LP8](../scenarios.md#142-k6-load-profiles-on-the-mesh)) |

### Code review findings on the server and agent (CR13–CR18)

A high-effort review of the Phase 2 backend ([19](19-control.md)–[22](22-server-packaging.md)), 2026-12-22. All are fixed, each with a test. A second high-effort review of the whole change, after the fixes, found no important issues.

| # | Where | Finding | Fix | Proof |
|---|---|---|---|---|
| CR13 | [19](19-control.md) | SQL Server treats `vera`, `VERA` padded with spaces and full-width letters as one name, but the sign-in limit counted each spelling apart: an attacker could guess without end | A name that no account can have is refused before the store is asked; the count ignores case | `TestOtherSpellingsOfANameAreNoAccount` |
| CR14 | [19](19-control.md) | An idempotency key used again for **another** experiment returned the old run, as if the new one had started | 409, naming the run that used the key | `TestStartRules` |
| CR15 | [01](01-experiment.md) | A name longer than the database column, or an infinite limit in YAML (`.inf`), passed validation and then failed as "server unavailable" | Names and teams up to 256 characters, limits must be finite numbers; refused with the reason | `TestNamesAndLimitsAStoreCannotKeepAreRefused` |
| CR16 | [19](19-control.md) | A user change wrote the whole account back: setting a new password could enable an account that an admin disabled at that moment | The store changes only the named fields, in one step | `TestNewPasswordDoesNotEnableAnAccountDisabledMeanwhile`, conformance `Users` |
| CR17 | [19](19-control.md) | The same start request sent twice at once could answer 409 `TARGET_BUSY` to one of them, although its run had started | A busy target makes the server look for the key for half a second first | `TestTheSameStartSentTwiceAtOnceIsOneRun` |
| CR18 | [01](01-experiment.md) | Valid JSON with escapes that YAML doesn't know (such as `\/`) was refused, because the parser reads JSON as YAML | JSON strings are rewritten to a form both read the same way | `TestEveryJSONStringFormIsRead` |

### Code review findings on the web app (CR19–CR36)

A high-effort review of the web app and its packaging ([23](23-web-app.md)), 2026-12-22. All are fixed. CR35 was found by the browser tests, and CR36 by the user, not by the review. Tests are in `web/src` unless named otherwise.

| # | Where | Finding | Fix | Proof |
|---|---|---|---|---|
| CR19 | `live-run.ts` | Six run pages in tabs used up the browser's connections to the server, so **Stop everything** would wait | Only the tab on screen holds a live stream | `live-run.spec.ts`: holds no connection while its tab is hidden |
| CR20 | `dry-run.ts`, `run.ts` | After a short outage the error stayed, and hid the result of a dry run for good | A new connection clears it | `dry-run.spec.ts`: shows the result after a short outage |
| CR21 | `frame.ts`, `login.ts` | Going back in the browser to the sign-in page signed the person out again, because the request to sign out was kept in the history | It is passed as navigation info, which is not kept | Code, and e2e S15 for signing out itself |
| CR22 | `dry-run.ts` | An old dry run still said "this is what a real run would do" after the experiment was changed | A warning when the two differ | `dry-run.spec.ts`: says so when the experiment was changed |
| CR23 | `editor.ts` | What was typed while a save was running got lost | The fields are locked until the answer | `pages.spec.ts`: locks the fields |
| CR24 | `poll.ts` | With answers slower than the interval, pages never got any: each new question cancelled the last | A running question is finished first | `poll.spec.ts`: shows answers that take longer |
| CR25 | `editor.ts` | After a server error the next **Start** used a new key, although the run might exist | The key is dropped only after a clear refusal (4xx) | `pages.spec.ts`: repeats a start with the same key |
| CR26 | `proxy.conf.json` | With `ng serve` the server refused every change, because the address was not its own | The development proxy sends the server's public address | Configuration only |
| CR27 | `editor.ts` | When the session ended, unsaved changes were gone without a question | They wait in memory for the same person | `pages.spec.ts`: gives unsaved changes back |
| CR28 | `experiment-form.ts` | Saving made the dry run look outdated: the server sorts names and writes 60s as 1m0s | Documents are compared by meaning | `experiment-form.spec.ts`: finds a document the same |
| CR29 | `app.config.ts` | After an update of the app, links in an open tab did nothing | The address is loaded anew | `updated.spec.ts` |
| CR30 | `kill-switch.ts` | A late answer could hide the red banner for some seconds right after **Stop everything** | Answers from before the last change are ignored | `kill-switch.spec.ts` |
| CR31 | `editor.ts` | A double click on **Save mine as a copy** made two copies | The button is locked while saving | `pages.spec.ts`: can still save after a failed copy |
| CR32 | `dry-run.spec.ts` | The new unit tests didn't compile, so none ran | Type corrected | `npm --prefix web test` |
| CR33 | `editor.ts` | With several environments, a form brought back after a sign-in (or whose checks failed to load) offered the ready-made checks of another environment, so a run could be judged by the wrong numbers | The checks always belong to the environment on screen; none are offered if they can't be loaded | `pages.spec.ts`: offers the checks of the environment on screen |
| CR34 | `editor.ts` | After a refused **Save and start**, choosing an older version opened an empty form, or left the newest one in place | It goes to the address of the saved experiment, or loads again if that is already open | `pages.spec.ts`: opens the chosen version also after a start was refused |
| CR35 | `editor.ts` | After the first save of a new experiment, "Saved as version 1" vanished at once, because the page moves to its own address | The message goes along to the new page | `pages.spec.ts`: still says that a new experiment was saved; e2e S15 |
| CR36 | `styles.scss` | On a desktop set to dark, the choices of every list were dark text on a dark background | The app is always light | `app.spec.ts`: stays light on a dark desktop (S15) |

### Code review findings on the Chaos Mesh faults (CR37–CR45)

A high-effort review of the Chaos Mesh change ([24](24-chaosmesh-injector.md)), 2026-12-22. All are fixed, each with a test.

| # | Where | Finding | Fix | Proof |
|---|---|---|---|---|
| CR37 | [04](04-safety.md) | `allowedFaults: []` for an environment, meant as "none", allowed every fault of the general list | Only a list that is left out means "all"; an empty one means "none" | `TestEnvironmentCanOnlyNarrowTheAllowedFaults` |
| CR38 | [24](24-chaosmesh-injector.md) | A service listed in a namespace where the agent has no rights made the cleanup after **every** run fail, so each would need attention | The sweep looks only where the run worked | `TestSweepLooksOnlyWhereTheRunWorked` |
| CR39 | [10](10-kubernetes-injector.md) | Choosing pods in a namespace that is not opted in ended in "pods is forbidden", because the agent has no rights there | The answer is "not opted in" | `TestForbiddenPodsOfANamespaceThatIsNotOptedIn`, e2e C15 |
| CR40 | [24](24-chaosmesh-injector.md) | When Chaos Mesh was too slow, the reason was often "deadline exceeded" instead of its own message | The last answer it gave is used | `TestFaultThatIsNotAppliedInTimeIsAnErrorWithTheReason` |
| CR41 | `editor.ts` | The form checked a fault against the general list, not the one of the chosen environment, and kept a fault that the new environment doesn't have | Both use the environment's list; an unusable fault is replaced by the first usable one | `pages.spec.ts`: offers only the faults of the environment |
| CR42 | [24](24-chaosmesh-injector.md) | After the first fix of CR38, a cleanup by run ID alone skipped a namespace it may not read, and could report "nothing left" while the fault was still there | Without a record the whole cluster is searched. If that is forbidden, the result is an error that names where it looked | `TestSweepWithoutARecordIsOnlyCleanAfterSearchingTheWholeCluster` |
| CR43 | [24](24-chaosmesh-injector.md) | The same cleanup never looked in a namespace that no listed service uses, although testers can choose pods there | As CR42 | As CR42 |
| CR44 | [21](21-agent.md), [24](24-chaosmesh-injector.md) | A run whose agent died before the first injection could end as needing attention for good, because the sweep didn't know where it worked | The sweep is told the target from the run record, or from the experiment if there is no record | `TestSweepIsToldWhereTheRunWorked`, `TestRunWithoutARecordIsSweptAtItsTarget` |
| CR45 | `editor.ts` | After a change of environment, a ready-made check kept the query of the other environment if its service doesn't exist in the new one. The run ended in `Error` ("query returned no data") before anything was broken. Found in the run by hand on `mesh` | The check moves to a service of the new environment | `pages.spec.ts`: moves a ready-made check to a service of the chosen environment; e2e C16 |

### Code review findings on the 10 services in the cluster (CR46–CR48)

High-effort review of the manifests, settings, tests and documents. The product's code did not change. The three findings are in the end-to-end suite, where each could have made a run fail, or measure the wrong thing.

| # | Where | Finding | Fix | Proof |
|---|---|---|---|---|
| CR46 | `cluster_test.go`, `started` | The pod with the fault and the others were taken from one list in a single assignment. Go may shorten the list first, so the test measured a healthy copy | Read the pod first, then remove it from the list | e2e C18–C22: failed before, pass now |
| CR47 | `cluster_test.go`, setup | It waited until the deployments were "available". Pods of the version before count too, so after a change the suite could start on old pods | Wait for the rollout, as before | Setup of every cluster run |
| CR48 | `cluster_test.go`, `clusterQuery` | A Prometheus that is still starting answers "Service Unavailable", which stopped the suite instead of making it wait | Such an answer counts as "no value yet" | Setup of every cluster run |

### Code review findings on the extra traffic (CR49–CR52)

A high-effort review of the extra traffic ([26](26-extra-traffic.md)), 2026-12-23. All are fixed. CR51 and CR52 were found by the end-to-end tests.

| # | Where | Problem | Fix | Proof |
|---|---|---|---|---|
| CR49 | `traffic.go`, `startTraffic` | Each start of k6 may take half a minute, and a spike needs two. The run saved nothing meanwhile, so after 60 s it could look dead, and a retry or `cleanup` could take it over | The record is saved before the second start and before the warm-up | No test of its own: it needs a k6 that takes 60 s to start |
| CR50 | `k6.go`, `tail` | When k6 died, the reason shown to testers was its last output: mostly warnings about failed requests, which name the address and push the real cause away | Those lines are left out | `TestReasonLeavesOutFailedRequestsAndTheirAddress`, `TestRealK6KeepsTheAddressOutOfTheReason` |
| CR51 | `script.js` | k6 ends when it has nothing left to send. After a rush the second stream was gone, and the run ended as `Inconclusive` ("stopped by itself"). S18 didn't show it, because `Failed` comes first | A waiting task keeps k6 running for its whole plan | `TestRealK6StaysAfterARush`, browser test in S15 |
| CR52 | `k6.go`, `Stop` | Stopping k6 cut off requests that waited for an answer. Healthy services counted them as errors, and the next run was skipped | k6 is frozen first and killed 5 s later, so open requests are answered | `TestRealK6LetsOpenRequestsFinish`, e2e S21 |

### Code review findings on the traffic limit (CR53–CR56)

A high-effort review of the search for the traffic limit ([27](27-traffic-limit.md)), 2026-12-23. All are fixed.

| # | Where | Problem | Fix | Proof |
|---|---|---|---|---|
| CR53 | `limit.go`, `broke` and `stop` | A step counted as held although its check was already out of its limits, when an abort or an early stop ended the search before that check had decided. A goal could be `Passed` wrongly | Such a step is "not fully measured" | `TestAStepIsNotHeldIfItsCheckWasStillBadWhenTheRunEnded`, `…WhenSomethingElseEndedTheSearch` |
| CR54 | `limit.go`, `run` | The value measured exactly at the end of the last step was ignored: "limit not reached", with a value outside the limit in the chart | Values taken right at the end are judged before the step is closed | `TestTheValueAtTheVeryEndOfTheLastStepCounts` |
| CR55 | `editor.ts`, `searchChanged` | A look at "How much traffic it can take" and back left extra traffic in the fault experiment | The search has a target of its own | `leaves a fault without extra traffic after a look at the search` |
| CR56 | `k6.go`, `Start` | When `chaosctl` was killed outside a container, k6 went on raising the traffic with nobody watching | The system kills k6 with the program that started it, on Linux and Windows. Open: on other systems it goes on until its time limit | `TestK6DiesWithTheProgramThatStartedIt` |

### Code review findings on the watchdog (CR57)

A high-effort review of the end time and the watchdog ([28](28-watchdog.md)), 2026-12-23.

| # | Where | Problem | Fix | Proof |
|---|---|---|---|---|
| CR57 | `docker.go`, `SweepExpired` | The watchdog worked through a list of markers that could be some seconds old. If the run undid its own fault meanwhile, the watchdog still started the container, also one that a person had just stopped, and reported a removal that never happened | It looks at the marker again right before it acts | `TestSweepExpiredSkipsAFaultItsOwnRunJustUndid` |

### Code review findings on teams and approvals (CR58–CR59)

A high-effort review of the owners and the approvals ([29](29-teams-and-approvals.md)), 2026-12-23.

| # | Where | Problem | Fix | Proof |
|---|---|---|---|---|
| CR58 | `teams.go`, `Decide` | If two teams approved at the same moment, neither saw that it was the last. The run was approved, but its target was not locked: somebody else could take the target first, and the approved run was then refused. In the same gap, a late second approval could leave a finished run's target locked | The lock is taken right after the answer is stored, and freed again whenever the run is over | `TestTwoTeamsApprovingAtOnceStillLockTheTarget` |
| CR59 | `GET /api/teams` | It listed every account with its role for viewers too. Until now only administrators could see that | Only administrators | `TestRolesDecideWhatIsAllowed`, `TestTeamManagement` |

### Code review findings on the time windows (CR60–CR62)

A high-effort review of the time windows ([30](30-time-windows.md)), 2026-12-23.

| # | Where | Problem | Fix | Proof |
|---|---|---|---|---|
| CR60 | `windows.go`, `AdmitWindow` | Extra traffic begins up to 70 seconds before the fault, and that time was not counted. A run with extra traffic could end after the window had closed | `Experiment.Longest` counts it, with the same numbers the runner uses | `TestARunMustEndWithItsRecoveryWhileOpen` |
| CR61 | `words.ts`, `windowsText` | The browser changed the opening time into the environment's time zone. A browser that doesn't know the name of the zone, because it is older than the server, would have shown no dashboard and no editor at all | The server sends the time on the clock of the environment | `TestTheAppShowsWhenAnEnvironmentIsOpen`, `words.spec.ts` |
| CR62 | `editor.ts` | Found while following the tester guide: the reason of a refused start is below the long form. Whoever pressed **Start** further up saw nothing happen. This was so for every refusal, not only for the window | The page scrolls to the reason | `pages.spec.ts` |

### Code review findings on the messages (CR63–CR64)

A high-effort review of the messages in Microsoft Teams ([31](31-messages.md)), 2026-12-23.

| # | Where | Problem | Fix | Proof |
|---|---|---|---|---|
| CR63 | `sqlserver/control.go`, `ListJobs` | Every server looks for new runs every 5 seconds, and read **all** runs ever stored to find them: about 80 MB for 20,000 runs, and more each day, because runs are never deleted | The question begins with the runs that can match, each found by an index: 46 pages instead of 10,563 | `TestTheRunsOfTheLastHourAreFoundWithoutReadingAllRuns` |
| CR64 | `cli/notify.go` | `chaosctl notify test --team X` said "sent" also when team X has no channel, for example because its name is misspelled in the settings file. The message was in the common channel | It says which channel the message went to | `TestNotifyTestSaysWhetherAMessageArrives` |

### Code review findings on the deployment (CR65–CR68)

A high-effort review of the tool in a cluster ([32](32-cluster-deployment.md)) and its end-to-end tests, 2026-12-23.

| # | Where | Problem | Fix | Proof |
|---|---|---|---|---|
| CR65 | `agent.go`, `handle` | A run that an update of the agent ended said "aborted by user", although nobody had aborted it. This was so in Docker too | The agent gives its own reason: it was stopped, for example for an update | `TestShutdownRollsBackAndReportsFirst`, e2e S10, D05, D08 |
| CR66 | `server.yaml`, `web.yaml` | While the server was replaced, some requests failed: Kubernetes sends a pod requests for a moment after it told it to stop. The first of two failed at once, the next one after a long wait | The old pod answers for 5 more seconds; nginx gives up on a server that is gone after 5 seconds, not 60 | e2e D04 sends requests all the time and accepts no error; `TestChartPodsAnswerTheLastRequestsBeforeTheyStop` |
| CR67 | `values.yaml` | A comment promised that agents of other clusters can use this server. The network rule and the web app's proxy keep them out | The comment says what is true: one installation, one environment. Since 2026-12-24 agents of other clusters can use the server ([36](36-several-clusters.md)) | e2e D09 |
| CR68 | design §23.1, `deploy/README.md` | The design called `helm uninstall` during a run safe, and nothing warned about taking a namespace off the list. In both cases the agent loses its rights before it can undo the fault | Both documents say what happens and what to do first | [How to remove it](../../deploy/README.md#remove) |

### Code review findings on the results and the audit log (CR69–CR73)

High-effort review of the two pages and their calls, all fixed:

| # | Where | What went wrong | Fix | Proof |
|---|---|---|---|---|
| CR69 | `api.go`, `GET /api/audit` | Only administrators could read the audit log. The design gives it to everybody who is signed in, because auditors are viewers | Every role may read it | `TestWhoIsSignedInReadsTheAuditLog`, e2e S31 |
| CR70 | `history.ts` | The browser reports a date after every digit of the year (0002, 0020, 0202). Each one asked the server and changed the address | Nothing happens until the year is complete | `history.spec.ts` |
| CR71 | `control.go`, `teams.go` | Only "Started" and "Created" named the experiment. Whoever searched the log for a name didn't see who aborted, approved or changed it | Every line about a run or an experiment names it | `TestTheAuditLogNamesTheExperiment`, e2e S31 |
| CR72 | `api.go`, `archive` | The name for the log was read after the change. If that failed, the app reported an error although the experiment was archived, and the log had no line | The name is read first | `TestTheAuditLogNamesTheExperiment` |
| CR73 | `history.ts` | If the server couldn't be reached after the filter changed, the rows of the old filter stayed under the new one | They go away, and the message stays | `history.spec.ts` |

### Code review findings on the safety rules (CR74–CR77)

High-effort review of the page, its calls and the checks, all fixed:

| # | Where | What went wrong | Fix | Proof |
|---|---|---|---|---|
| CR74 | `api.go`, `setRules` | A request with `"rules": null` passed for one without rules, and gave the environment the looser limits of the file back | It is refused with 400 | `TestSafetyRulesThatCantBeSetChangeNothing` |
| CR75 | `rules.go`, `ParseRules` | A limit of 0 counted as "not set". Whoever sent `"maxTargets": 0` to stop all faults got the limit of the file | 0 is refused, and the message says what to do | `TestRulesAreStoredWithoutLosingAnything`, `TestSafetyRulesThatCantBeSetChangeNothing` |
| CR76 | `safety-rules.ts`, opening hours | The fields of the times were named by their position. After **Remove**, the times that moved up could show or change the values of another line | The fields belong to their line, not to a position | `pages.spec.ts` |
| CR77 | `safety-rules.ts`, time zone | A name that doesn't exist, such as "Cairo", was only refused by the server, with a technical message. `UTC` was missing in the list | The page checks the name and says what to do. `UTC` is the first in the list | `safety-rules.spec.ts` |

### Code review findings on the schedules (CR78–CR80)

High-effort review of the scheduler, its calls and the page, all fixed:

| # | Where | What went wrong | Fix | Proof |
|---|---|---|---|---|
| CR78 | `schedules.go`, `startPlanned` | A way around an approval. A member of the team that owns a service plans a mild experiment. Somebody from outside makes it a hard one, and it would have started by itself in the name of the member | If the newest version came after the schedule was saved, its author must be allowed to start it without an approval. Else it is skipped until the schedule is saved again | `TestWhyAPlannedRunDoesNotStart`, `TestAPlannedRunUsesTheNewestVersion` |
| CR79 | `schedules.ts`, search in the form | **Enter** in the search for an experiment saved the schedule | It does nothing | `pages.spec.ts` |
| CR80 | `messages.go`, `planned` | One schedule that can't be read stopped every message, also those about approvals and faults that are still active | It is left out | `TestAScheduleThatCantBeReadHoldsNoMessageBack` |

### Code review findings on several clusters (CR81–CR82)

High-effort review and the end-to-end tests with two clusters, all fixed:

| # | Where | What went wrong | Fix | Proof |
|---|---|---|---|---|
| CR81 | `agent.go`, `stayRegistered` | In an update, a new agent can meet the old server first, which doesn't ask for the cluster yet. The new server then gave this agent no work, until somebody restarted it | With every sign of life the agent compares what the server expects, and looks again where it is | `TestAnAgentThatMetTheOldServerFirstGetsWorkAfterTheUpdate`, e2e D09 |
| CR82 | `agent.go`, `keep` | When the connection to the server was lost during a run, the agent undid the fault but wrote nothing about the reason into its log. The app can't show it either at that moment | One line: "ending the run", with the reason | e2e D11 |

### Code review findings on the pipelines (CR83–CR84)

High-effort review of the command, the calls and the page, and the full suites at the end of the phase, all fixed:

| # | Where | What went wrong | Fix | Proof |
|---|---|---|---|---|
| CR83 | `remote.go`, `abort` | If a build was stopped while the server restarted, `chaosctl` asked for about 5 seconds to end the run and then forgot it. The fault stayed until its planned end. `chaosctl abort` gave up as early | Both ask for as long as they wait for a lost server: 5 minutes | `TestAStopIsNotForgottenWhileTheServerRestarts` |
| CR84 | `sqlserver/control.go`, `ListJobs` | Since the results page (Phase 4). Listing runs held a place in the small index while it waited for a run. An agent that takes a run locks both the other way round. SQL Server ended the list with a deadlock error, and the page of a run said "This run can't be shown". It happened once in the full server suite, in S15 | The list picks the runs first, lets go of the index, and then reads them. If SQL Server still ends it, it is tried again, as every change already was | `TestAListNeverStandsInTheWayOfAChange`, `TestOnlyADeadlockIsTriedAgain`, e2e S15 |

### Code review findings on the changes during a run (CR85–CR86)

High effort, line by line, on 2026-12-24, before the pull request. Both are fixed.

| ID | Finding | Fix | Test |
|---|---|---|---|
| CR85 | The same version is removed and installed again between two looks. Every pod is another one, but the template is the same, so the run went on and blamed the service | A workload is also compared by its ID | `TestTheSameVersionInstalledAgainIsADeploy` |
| CR86 | Somebody deletes the namespace while a Chaos Mesh fault is active. The agent's rights go first, so the rollback failed with "forbidden", and the run asked for a person although the fault went with the namespace. It was so before this change, too | The rollback waits until the namespace is gone. "Forbidden" in a namespace that stays is still an error | `TestRollbackInADeletedNamespace`, e2e C26 |

### Code review findings on the disruption budgets (CR87–CR88)

High effort, line by line, on 2026-12-24, before the pull request. CR88 showed when the tester guide was followed in the app. Both are fixed.

| ID | Finding | Fix | Test |
|---|---|---|---|
| CR87 | A budget protects some copies of a service, and another copy is not ready. The run was skipped with "no opted-in target is ready", so the reader looked for a broken service and never heard of the budget | The reason lists why each target can't be hit | `TestSaysWhyNoTargetCanBeHit` |
| CR88 | A budget lets one of two chosen pods go. The page of the run listed both under **Hit**, and so did the report | A target that was refused, and those after it, are not listed as hit | `TestARefusedTargetIsNotHit`, e2e N07 |

### Code review findings on the disturbed connections (CR89)

High effort, line by line, on 2026-12-24, before the pull request. Fixed.

| ID | Finding | Fix | Test |
|---|---|---|---|
| CR89 | The watchdog now asks one fault per platform to clean up for all of them. Nothing said so, and a later fault with code of its own would never be cleaned up, without a word | The contract says it (`plugins.Expirer`), and a test fails when two different plugins with an end time share a platform | `TestOneFaultCleansUpForItsPlatform` |

### Code review findings on the old runs (CR90–CR94)

High effort, line by line, on 2026-12-24, before the pull request. All fixed.

| ID | Finding | Fix | Test |
|---|---|---|---|
| CR90 | SQL Server: a run that can't be read still counted for the page. The page came back shorter than asked for, so `chaosctl runs` took it for the last one and said nothing about older runs | The provider reads on until the page is full. The contract says that a short page is the last one | `TestDamagedRowIsSkippedByListRuns` |
| CR91 | Since Phase 1: when the connection to SQL Server broke while the list of runs was read, the runs so far were returned without an error. `cleanup --all` could have missed a run and still said that all is clean | The error is returned | By reading: a connection that breaks in this moment can't be made in a test without a driver of our own |
| CR92 | `prune --older-than -200000d` was accepted: the number got too large and turned into 13,503 days | A negative age is refused | `TestAgeInDays` |
| CR93 | `runs` and `prune` only named `chaosctl cleanup --all` for a run that may have left a fault. In the server's container, which can't reach the targets, that is no help | The text also names the page **Needs attention** of the app | `TestRunsShowsPagesAndHidesNothingUrgent` runs through it |
| CR94 | Ctrl+C in the middle of `prune` ended the command at once: the runs removed so far were missing in the audit log | The 100 runs that it is at stay, and the command writes its line for the others before it ends | `TestAStoppedPruneIsInTheAuditLog` |

### Code review findings on the set-up of the tables (CR95–CR96)

High effort, line by line, on 2026-12-24, before the pull request. All fixed.

| ID | Finding | Fix | Test |
|---|---|---|---|
| CR95 | `storage setup --print-sql --provider sqlserver` ignored the config file, also when the file names the same storage. With a schema of your own there, it printed the SQL for the schema `chaos` | The options of the file count, unless `--provider` names another storage | `TestStorageSetup` |
| CR96 | The printed SQL also ran in `master`, where a new window of SQL Server Management Studio starts. The tables would have been created there, and chaosctl would still have found none | In a system database it does nothing and says to choose the right one first | `TestThePrintedSQLDoesNothingInASystemDatabase` |

### Code review findings on the local Jenkins (CR97)

High effort, line by line, on 2026-12-24, before the pull request. Fixed.

| ID | Finding | Fix | Test |
|---|---|---|---|
| CR97 | Jenkins copies its start scripts only into an empty volume. After an update of [examples/jenkins/local](../../examples/jenkins/local), the old `job.groovy` stayed, so the job didn't follow the example | The file has the suffix `.override`, which Jenkins copies at every start | By hand: a changed copy in the volume is replaced at the next start |

### Still open

Not part of the 12, or found while fixing them. Each needs your decision.

| Where | Open point | Severity | Suggestion |
|---|---|---|---|
| [03](03-rollback.md#open-points) | The executor ignores save errors between rollback attempts | Accepted | Keep: stopping a rollback because the store is down would be worse |

Open points of the server and agent are in their own files: [19](19-control.md#open-points), [20](20-api.md#open-points), [21](21-agent.md#open-points), [22](22-server-packaging.md#open-points), [23](23-web-app.md#open-points), those of the Chaos Mesh faults in [24](24-chaosmesh-injector.md#open-points), those of the extra traffic in [26](26-extra-traffic.md#open-points), those of the traffic limit in [27](27-traffic-limit.md#open-points), those of the watchdog in [28](28-watchdog.md#open-points), those of the approvals in [29](29-teams-and-approvals.md#open-points), those of the time windows in [30](30-time-windows.md#open-points), those of the messages in [31](31-messages.md#open-points), those of the deployment in [32](32-cluster-deployment.md#open-points), and those of the results and the audit log in [33](33-results-and-audit.md#open-points).

Also added while fixing them: `chaosctl query` (evaluate an experiment's queries now, [prometheus.md](../prometheus.md)), `chaosctl report RUN_ID`, and the dated e2e reports.
