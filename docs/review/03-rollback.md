# 03 · Rollback record and executor

🟥 Core · Go · [`internal/rollback`](../../internal/rollback) · 248 lines · [back to the guide](README.md)

## Role

The service's most important promise: **a fault is never left active.** This package keeps that promise in two parts:

- **The record** ([record.go](../../internal/rollback/record.go)): one per run, kept by the storage provider (a JSON file or a database row, [17](17-storage.md)) or, for an agent, by the server. It lists every injection, and it is written **before** each injection ("intent") and again after it ("applied"). Because it is stored outside the process, a crashed CLI, a killed Jenkins pod or `kill -9` can still be cleaned up by another process.
- **The executor** ([executor.go](../../internal/rollback/executor.go)): undoes the record's items in reverse order, retries each with backoff, then **sweeps** for anything tagged with the run ID that the record missed.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [record.go:24-36](../../internal/rollback/record.go#L24) | Item states: `intent` → `applied` → `rolled-back` / `failed`. Which ones still need rollback |
| 2 | [record.go:38-74](../../internal/rollback/record.go#L38) | `Item` and `Record`: everything needed to undo a run without the process that started it |
| 3 | [record.go:76-103](../../internal/rollback/record.go#L76) | `AddIntent`, `Pending`, and `Alive()`: a record saved less than 60s ago means "a runner is still working on it" (heartbeat) |
| 4 | [record.go:18-22](../../internal/rollback/record.go#L18) | `Saver`: the only thing the executor needs from storage. Where records live is [17 Storage](17-storage.md) |
| 5 | [record.go:109-114](../../internal/rollback/record.go#L109) | `MayHaveActiveFault`: decides whether a target lock may be taken over |
| 6 | [executor.go:35-97](../../internal/rollback/executor.go#L35) | `Run`: ignore cancellation, reverse order, retry with doubling backoff, save between attempts |
| 7 | [executor.go:97-127](../../internal/rollback/executor.go#L97) | The sweep |

## How it works

The life of one item:

```mermaid
stateDiagram-v2
    [*] --> intent: AddIntent + Save (BEFORE touching anything)
    intent --> applied: Inject ok → Save Undo
    intent --> intent: Inject error / timeout (maybe applied!)
    applied --> rolled_back: Rollback ok
    intent --> rolled_back: Rollback ok (undo may be nil)
    applied --> failed: 5 attempts failed
    intent --> failed: 5 attempts failed
    failed --> rolled_back: chaosctl cleanup later
    rolled_back --> [*]
    note right of intent
        intent, applied and failed
        all count as "may still be active"
    end note
```

One rollback pass:

```mermaid
flowchart TB
    S["Run(ctx, record)"] --> W["ctx = WithoutCancel(ctx)<br/>an abort never stops a rollback"]
    W --> P["items needing rollback,<br/>newest first (reverse Seq)"]
    P --> L{"for each item"}
    L --> T["Rollback(target, undo)<br/>30s timeout"]
    T -- ok --> OK["state = rolled-back"]
    T -- error --> RT{"attempt < 5?"}
    RT -- yes --> B["Save (heartbeat)<br/>sleep 1s, 2s, 4s, 8s"] --> T
    RT -- no --> F["state = failed"]
    OK & F --> SV["Save"] --> L
    L -- done --> SW["Sweep(runID) for each plugin used<br/>60s timeout"]
    SW --> O["Outcome: rolledBack, failed, swept, sweepError<br/>OK() = nothing failed and sweep ok"]
```

Step by step:

1. **Why "intent" first.** If the process dies between sending the injection and recording it, the record still says "intent". Cleanup then tries to undo it, which is harmless if nothing was applied, because rollback is idempotent. Without intent there would be a window where a fault exists and no record knows about it.
2. **Why reverse order.** If injection B depends on A, undo B first. No current fault depends on another, but the order costs nothing.
3. **Why `WithoutCancel`.** The first Ctrl+C or Jenkins SIGTERM *cancels* the run's context. Rollback must still run to completion, so it keeps the context's values but drops its cancellation.
4. **Heartbeat.** Every save updates `UpdatedAt`. `chaosctl cleanup` refuses to touch a record saved less than 60 seconds ago (unless `--force`), because a live runner owns it.
5. **Sweep.** After per-item rollback, each plugin used gets `Sweep(runID)`. Toxiproxy deletes any toxic named `chaos-<runID>-*`. Docker restores every container that has a marker volume of this run. A killed pod leaves nothing to sweep.
6. **Outcome.** If any item failed or the sweep errored, `OK()` is false. The runner then ends **NeedsManualIntervention** (exit 4) and prints `ManualSteps` for each failed item.

## Review checklist

- [ ] Is 5 attempts with 1+2+4+8 seconds of backoff (plus up to 30s per call) enough? It's up to about 2.5 minutes per item.
- [ ] Is the storage durable wherever chaosctl runs? With SQL Server it is; with files, the state dir must be. (See [components §4](../components.md#4-running-chaos-against-a-real-application): in Jenkins, the workspace.)
- [ ] `StaleAfter = 60s`: the runner saves at least once per observation interval, and the interval is ≥ 1s. Is any phase silent for longer than 60s? (A single 30s rollback call plus backoff is close: check [executor.go:73-92](../../internal/rollback/executor.go#L73).)
- [ ] `chaosctl prune` removes the records of runs that ended long ago, and never one that [`NeedsCleanup`](../../internal/rollback/record.go#L107). Is a state missing in which a fault may still be active?

## Open points


> **Update 2026-12-11:** point 1 is fixed; point 2 is accepted as designed. How, and the test that proves it: [Open points and fixes](README.md#open-points-and-fixes).

1. **The intent save can fail silently.** [`runner.save`](../../internal/runner/runner.go#L860) only logs a warning when `Store.Save` fails, and [`inject`](../../internal/runner/runner.go#L448) goes on to inject anyway. If the disk is full or read-only, a fault can be applied with no record on disk. That breaks the "intent before touching anything" promise exactly when it matters (the process may then crash). **Suggested fix:** if saving the intent fails, don't inject; end with Error. *Severity: high.* Also listed in [06](06-runner.md#open-points).
2. The executor ignores errors from `Save` between attempts ([executor.go:133-141](../../internal/rollback/executor.go#L133)). That's acceptable there: rollback is already happening, and stopping it would be worse.

## Tests that prove it

| Test | Proves |
|---|---|
| `TestReverseOrderRetriesAndSweep` | Newest first, retries until success, sweep runs |
| `TestGivesUpAfterRetries` | After N attempts the item is `failed` and `OK()` is false |
| `TestRollbackIgnoresCancelledContext` | A cancelled context still rolls back |
| `TestMayHaveActiveFault` | Which records keep a target locked: pending items, or an end with exit 4 |
| Conformance tests `RunRoundTrip`, `FindByKey` ([17](17-storage.md)) | Save, load and key lookup, on every storage provider |
| `TestSweepOfUnknownFaultIsNotClean` | A sweep for a fault type no plugin knows is a failure, not "clean" (code review CR1) |
| `TestHeartbeatIntervalFitsStaleAfter` | The longest observation interval stays under half of `StaleAfter`, so a live run never looks dead (code review CR2) |
| e2e 13, 14, 15 | Metrics lost, user abort, and **`kill -9` of the CLI**, all ending with no fault left |

## Decision

**Keep. Mandatory.** Without it, a crash leaves a fault active with nothing to find it by. Open point 1 is fixed. The server and its agents use the same record and executor: the agent sends each save to the server with its fencing token ([19](19-control.md), [21](21-agent.md)).
