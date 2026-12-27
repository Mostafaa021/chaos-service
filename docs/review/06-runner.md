# 06 · Runner: the run state machine ★

🟥 Core · Go · [`internal/runner`](../../internal/runner) · 763 lines · [back to the guide](README.md)

## Role

**The heart of the chaos service.** One call, `runner.Run(ctx, options)`, takes an admitted experiment and drives it to a verdict:

> is the system healthy? → pick targets → inject → watch the metrics → roll back → wait for recovery → Passed / Failed / Inconclusive / …

Everything else in the repository either feeds the runner (experiment, safety, blast radius, adapters) or presents its result (report, CLI). The runner has no Docker, Kubernetes or HTTP code in it: only the interfaces from [02](02-plugin-contract.md). That's why its unit tests can drive every path, including the ugly ones, in seconds. The CLI and the server's agent both call this one function ([21](21-agent.md)).

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [status.go](../../internal/runner/status.go) | The 6 phases, 9 final statuses, and the **exit-code table** |
| 2 | [runner.go:18-110](../../internal/runner/runner.go#L18) | `Options` (with test tunables), `Event`, `CheckStats`, `Result` |
| 3 | [runner.go:126-169](../../internal/runner/runner.go#L126) | `Run`: create the record, `execute`, finalise and save |
| 4 | [runner.go:204-388](../../internal/runner/runner.go#L204) | **`execute`**: the whole lifecycle on one screen. Read it twice |
| 5 | [runner.go:389-427](../../internal/runner/runner.go#L389) | `precheck`: retries only when Prometheus is unreachable |
| 6 | [runner.go:438-479](../../internal/runner/runner.go#L438) | `inject`: intent → inject with timeout → applied, one target at a time |
| 7 | [runner.go:503-724](../../internal/runner/runner.go#L503) | `observe`: fault check, sampling, gaps, abort rules; `checkActive`, `watchOthers` |
| 8 | [runner.go:725-789](../../internal/runner/runner.go#L725) | `verify`: wait for the targets and the metrics to come back |
| 9 | [runner.go:807-888](../../internal/runner/runner.go#L807) | Helpers: events, stats, saving the record |
| 10 | [runner_test.go](../../internal/runner/runner_test.go) | The fakes and 27 tests: read one test per path |

## How it works

### The state machine

```mermaid
stateDiagram-v2
    [*] --> PreCheck
    PreCheck --> Error: metrics broken / no data
    PreCheck --> Skipped: already unhealthy
    PreCheck --> Cancelled: aborted
    PreCheck --> Resolve
    Resolve --> Error: no targets
    Resolve --> Rejected: none opted in
    Resolve --> Skipped: too few healthy
    Resolve --> DryRun: --dry-run
    Resolve --> Injecting
    Injecting --> RollingBack: partial failure / abort
    Injecting --> Observing
    Observing --> Aborting: abort rule / blind / fault lost / user abort / deploy
    Observing --> TargetGone: target deleted
    TargetGone --> RollingBack
    Observing --> RollingBack: duration over
    Aborting --> RollingBack
    RollingBack --> NeedsManualIntervention: rollback failed
    RollingBack --> Verifying
    Verifying --> NeedsManualIntervention: fault still active
    Verifying --> Verdict
    Verdict --> Passed
    Verdict --> Failed
    Verdict --> Inconclusive
    note right of Injecting
        From here on, EVERY path
        goes through RollingBack
    end note
```

### Step by step

**1. PreCheck** ([:391](../../internal/runner/runner.go#L391)). Every steady-state query is run once before anything is touched.
- Unreachable Prometheus is retried (3 tries, 2s then 4s). Every other error ends the run at once.
- `ErrNoData` ends it with **Error** and a hint: "empty is never treated as zero". A typo in a query must never read as "0 % errors, all good".
- A value already outside its bounds ends **Skipped**: it's unfair to blame a fault for a problem that already existed.

**2. Resolve and blast radius** ([:226-255](../../internal/runner/runner.go#L226)). The adapter lists candidates; [05](05-blast-radius.md) picks. Every excluded target is logged with its reason.

**3. Dry run** stops here: it reports what *would* be hit. No record is written, and no lock is taken (see [12](12-cli.md)).

**4. Inject** ([:440](../../internal/runner/runner.go#L440)). For each selected target:

```mermaid
sequenceDiagram
    participant R as runner
    participant D as stored record
    participant I as injector
    R->>D: AddIntent + Save   (state: intent)
    R->>I: Inject (30s timeout)
    alt ok
        I-->>R: Undo
        R->>D: Save (state: applied, Undo)
    else refused, nothing changed there
        I-->>R: ErrRefused
        R->>D: Save without this target
        R-->>R: stop → Skipped, or Inconclusive if others were hit
    else error or timeout
        R->>D: Save (lastError, stays intent = maybe applied)
        R-->>R: stop injecting → partial injection
    end
```

A failure stops further injections, but the targets already hit (and the failed one, which stays "intent") are all rolled back.

**5. Observe** ([:526](../../internal/runner/runner.go#L526)). On every tick (`observation.interval`):
1. **Save the record.** This is the heartbeat that tells `cleanup` the runner is alive. That is why `observation.interval` is capped at 30s: a longer gap would make a live run look dead.
2. **Did somebody change the target?** `watchOthers` asks plugins that can tell (`ChangeWatcher`). A deploy ends the run `Inconclusive`, a deleted target ends it with `Error`, and the rest is a note in the report ([38](38-changes-during-a-run.md)). It comes first, because a deploy also removes the pod with the fault.
3. **Is the fault still in place?** `checkActive` asks plugins that can tell (`ActiveChecker`). Gone → stop, `Inconclusive`. Can't ask (platform restarting) → warn, and this tick does **not** confirm the fault. It runs before the samples, so a break in this tick's samples counts only if this check confirmed the fault.
4. **Query every check.** An error counts a **gap**. After `maxGaps` consecutive gaps the run is **blind** and stops: "no data" is not evidence of health.
5. **The first value out of bounds** is remembered as `hypothesisBroken`. Observation continues, because the abort rule is what stops early.
6. **Abort rules.** A rule fires when its looser bound has been breached **continuously** for `for`. A gap neither starts nor resets the timer.
7. **Stop** at the deadline, or when the context is cancelled (Ctrl+C, a Jenkins abort, or on the server: Abort, the kill switch, a lost connection). The reason goes into the report.

**6. Roll back, always** ([:297-326](../../internal/runner/runner.go#L297)). The executor from [03](03-rollback.md) runs whatever happened above. If it fails: **NeedsManualIntervention**, plus `ManualSteps` for each item.

**7. Verify** ([:737](../../internal/runner/runner.go#L737)). It loops until `recovery.within`:
- First the targets: each adapter's `Verify` says whether its target is back (container running, pods ready, toxic gone). `ErrStillFaulty` ends **NeedsManualIntervention** at once.
- Then the metrics: every check must be back in bounds.
- It uses `WithoutCancel`, so even after a user abort the report still says whether the system recovered.

**8. Verdict** ([:343-387](../../internal/runner/runner.go#L343)). The rule: **evidence of failure beats "inconclusive", which beats "passed"**. A break is evidence only if it began at a tick that confirmed the fault in place.

| Order | Condition | Status | Exit |
|---|---|---|---|
| 1 | An abort rule fired, and its breach began while the fault was confirmed | Failed | 1 |
| 2 | A check left its bounds during observation, while the fault was confirmed | Failed | 1 |
| 3 | The target was deleted | Error | 3 |
| 4 | A deploy during the run or the recovery (a run that a user had already ended keeps that reason) | Inconclusive | 2 |
| 5 | Didn't recover, and recovery couldn't be measured | Inconclusive | 2 |
| 6 | Didn't recover in time | Failed | 1 |
| 7 | A break (1 or 2) that began after the fault was last confirmed | Inconclusive | 2 |
| 8 | Aborted: by a user, the kill switch or a lost server | Inconclusive | 2 |
| 9 | Blind (metrics lost) | Inconclusive | 2 |
| 10 | The fault disappeared during observation | Inconclusive | 2 |
| 11 | Some gaps during observation | Inconclusive | 2 |
| 12 | Otherwise | **Passed** | 0 |

A run **without a fault**, which looks for the traffic limit, takes another path with its own verdict: [27](27-traffic-limit.md).

### What the exit codes mean for Jenkins

| Exit | Statuses | Means |
|---|---|---|
| 0 | Passed, DryRun | The service tolerated the fault |
| 1 | Failed | **A resilience problem in the service** |
| 2 | Inconclusive, Skipped, Rejected, Cancelled | No verdict; nothing is wrong with the service as far as we know |
| 3 | Error | A tool or infrastructure problem (bad query, unreachable backend) |
| 4 | NeedsManualIntervention | **A fault may still be active: page someone** |

## Review checklist

- [ ] Read `execute` and check: after `Injecting`, is there **any** `return` that skips `RollingBack`? (There shouldn't be.)
- [ ] Is the verdict order right for you? For example, should "user aborted, but an abort rule had already fired" be Failed (as now) or Inconclusive?
- [ ] Verify uses `time.Sleep` ([:803](../../internal/runner/runner.go#L803)), not the context. It ignores Ctrl+C on purpose; a second Ctrl+C force-exits (see [12](12-cli.md)).
- [ ] `Events` are kept in memory for the report. A 10-minute run at a 1s interval with 3 checks is about 2,000 events: fine. Do you expect much longer runs?

## Open points


> **Fixed on 2026-12-11.** Every point below is fixed. How, and the test that proves it: [Open points and fixes](README.md#open-points-and-fixes).

1. **Injection proceeds when the intent can't be saved.** `save` (lines 559–567 at review time; now `trySave`, [:868](../../internal/runner/runner.go#L868)) only emits a warning on error, and `inject` calls `Inject` right after it ([:461-463](../../internal/runner/runner.go#L461)). If the state dir is full or read-only, a fault is applied with no record on disk. If the process then dies, nothing knows about it. **Suggested fix:** make the save before `Inject` mandatory, and end with Error, before touching anything, if it fails. *Severity: high.*
2. **One bad sample fails the run.** A single steady-state sample outside its bounds sets `hypothesisBroken` → Failed ([:598-600](../../internal/runner/runner.go#L598)). That's the strict reading of a hypothesis, and it is predictable. But a one-sample blip in a noisy service fails the run, which is why the replica-stop experiments needed `max: 0.10` instead of `0.05` ([design §32.6](../design.md)). **Options:** keep strict (teams set realistic bounds), or add an optional `for:` to steady-state checks like abort rules have. *A design choice for you.*

## Tests that prove it

The fakes in [runner_test.go](../../internal/runner/runner_test.go) script any behaviour: an injector that fails on the 2nd target, metrics that vanish after N samples, a rollback that fails, a target that stays faulty.

| Test | Path |
|---|---|
| `TestHappyPathPasses` | Full lifecycle → Passed |
| `TestSameSeedSameTargets` | Reproducible selection |
| `TestPrecheckEmptyQueryIsErrorNotZero` | No data → Error, nothing injected |
| `TestPrecheckMetricsDownRetriesThenError` | Retries, then Error |
| `TestPrecheckUnhealthySkips` | Already unhealthy → Skipped |
| `TestBlastRadiusOutcomes` | Each selection outcome → its status |
| `TestDryRunInjectsNothing` | Dry run |
| `TestPartialInjectionRollsBackAppliedOnes` | Partial injection → all rolled back → Error |
| `TestARefusedTargetIsNotHit` | The platform refuses the first target → Skipped; a later one → Inconclusive, the others rolled back |
| `TestAbortRuleFiresAndFails` | Abort rule → stops early → Failed |
| `TestHypothesisBrokenWithoutAbortRuleFails` | One violation → Failed |
| `TestMetricsLostMidRunAbortsInconclusive` | Blind → Inconclusive |
| `TestUserAbortDuringObservationRollsBack` | Ctrl+C → rollback → Inconclusive |
| `TestAbortCauseIsReported` | The report names who or what aborted the run |
| `TestRollbackFailureNeedsManualIntervention` | Rollback fails → exit 4 + manual steps |
| `TestStillFaultyAfterRollbackNeedsManualIntervention` | Verify says still faulty → exit 4 |
| `TestSlowRecoveryFails` | No recovery in time → Failed |
| `TestRecoveryWaitsForTargets` | Metrics fine but target not back → keep waiting |
| `TestRecoveryUnmeasurableIsInconclusive` | No metrics during recovery → Inconclusive |
| `TestExitCodes` | The exit-code table |
| `TestNoInjectionWithoutStoredIntent`, `TestStoreDownAtStartInjectsNothing` | No stored intent → nothing injected (open point 1) |
| `TestMaxTargetsCapsPercentMode` | `maxTargets` caps percent mode |
| `TestSteadyStateForToleratesShortBlip` | `for:` on a check (open point 2) |
| `TestPlatformUnreachableDuringVerifyIsInconclusive` | Platform unreachable during recovery → Inconclusive (G3) |
| `TestFaultLostMidRunIsInconclusive` | Fault vanished mid-run → Inconclusive; a platform that can't be asked only warns (G4) |
| `TestBreakAfterFaultLostIsNotEvidence` | A break after the fault was last confirmed in place → Inconclusive; while it was confirmed → Failed (G4) |
| `TestAbortWhileFaultUnconfirmedIsNotEvidence` | An abort rule that fires while the platform can't confirm the fault → Inconclusive, not Failed (code review CR3) |
| [changes_test.go](../../internal/runner/changes_test.go) | What others do to the target during the run ([38](38-changes-during-a-run.md)) |

Every e2e scenario runs through it against real systems.

## Decision

**Keep. Mandatory: this is the product.** Both open points are fixed: no injection without a stored intent, and an optional `for:` on steady-state checks ([01](01-experiment.md)).
