# 04 · Safety: config, admission and target lock

🟥 Core · Go, YAML · [`internal/safety`](../../internal/safety) · 387 lines · [back to the guide](README.md)

## Role

Everything that must be true **before** anything is touched. Three parts:

- **Config** ([config.go](../../internal/safety/config.go)): `chaosctl.yaml` holds the environments (where Prometheus, Toxiproxy, Docker and Kubernetes are; which kube contexts are allowed) and the **guardrails** (global limits an experiment can only make stricter). It is owned by the platform team, not by service teams.
- **Admission** ([admission.go:72-116](../../internal/safety/admission.go#L72)): static checks of an experiment against the config, run with no access to the target system. A failed check ends the run **Rejected** (exit 2) with a code like `GUARDRAIL_EXCEEDED`.
- **Target lock** ([admission.go:197-248](../../internal/safety/admission.go#L197)): one run per target at a time, so two pipelines can't both kill "1 of 2" replicas of the same service and take it fully down.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [config.go:21-195](../../internal/safety/config.go#L21) | The config schema: environments (with the server's `maxConcurrentRuns` and ready-made checks, and [time windows](30-time-windows.md)), guardrails and `storage` |
| 2 | [config.go:275-347](../../internal/safety/config.go#L275) | Strict load and validation: every guardrail is required |
| 3 | [admission.go:18-67](../../internal/safety/admission.go#L18) | Rejection codes, and [`AdmitKillSwitch`](../../internal/safety/admission.go#L48): no new run while the server's kill switch is on |
| 4 | [admission.go:72-116](../../internal/safety/admission.go#L72) | `Admit`: 8 checks in order |
| 5 | [admission.go:165-183](../../internal/safety/admission.go#L165) | `TargetKey`: what "the same target" means |
| 6 | [admission.go:184-195](../../internal/safety/admission.go#L184) | `AdmitKubeContext`: the kube-context allow-list, checked before any cluster call |
| 7 | [admission.go:197-248](../../internal/safety/admission.go#L197) | `AcquireLock`: `TryLock` in the storage, then the takeover rule (only a gone or clean holder); `Release` |
| 8 | [safety_test.go](../../internal/safety/safety_test.go) | 6 tests |

## How it works

Where safety sits in a run:

```mermaid
flowchart LR
    E["experiment<br/>(01: valid structure)"] --> A{"Admit<br/>+ kube context<br/>+ kill switch"}
    C["chaosctl.yaml<br/>(platform team)"] --> A
    A -- "any check fails" --> RJ["Rejected, exit 2<br/>nothing touched"]
    A -- ok --> L{"AcquireLock<br/>(not in dry run)"}
    L -- "held by another run" --> RB["Rejected TARGET_BUSY"]
    L -- ok --> RUN["runner (06)"]
    RUN --> END{"status"}
    END -- "NeedsManualIntervention" --> KEEP["lock KEPT<br/>until cleanup succeeds"]
    END -- "anything else" --> REL["lock released"]
```

The admission checks, in order ([admission.go:72-116](../../internal/safety/admission.go#L72)):

| # | Check | Rejection code |
|---|---|---|
| 1 | The environment exists in the config | `ENV_NOT_ALLOWED` |
| 2 | The fault type is in `guardrails.allowedFaults` | `FAULT_NOT_ALLOWED` |
| 3 | A plugin exists for the fault type | `INVALID_PARAMS` |
| 4 | The fault's target kind matches `spec.target.kind` | `INVALID_PARAMS` |
| 5 | The plugin accepts the params (`ValidateParams`) | `INVALID_PARAMS` |
| 6 | `duration ≤ maxDuration` | `GUARDRAIL_EXCEEDED` |
| 7 | Blast radius only on multi-target faults; percent ≤ `maxBlastRadiusPercent`; count ≤ `maxTargets` | `INVALID_PARAMS` / `GUARDRAIL_EXCEEDED` |
| 8 | `allowFullOutage` is always refused for now | `GUARDRAIL_EXCEEDED` |

Two more checks run beside `Admit`: the kube context (`AdmitKubeContext`, `ENV_NOT_ALLOWED`) and the kill switch (`AdmitKillSwitch`, `KILL_SWITCH_ACTIVE`). The server runs `Admit` when an experiment is saved and again when a run is started, and the agent runs it once more with its own config.

Opt-in is **not** checked here, because it needs the live system. The adapters report it per target, and [05 blast radius](05-blast-radius.md) turns "none opted in" into Rejected `TARGET_NOT_OPTED_IN`.

The lock:

1. **Key.** `environment/kind/namespace/sorted-selector` (+ `/proxy` for Toxiproxy). Two experiments with the same selector share a lock, even if their faults differ.
2. **Create.** `Store.TryLock`, atomic on every provider ([17](17-storage.md)): one file created with `O_EXCL`, or one database row. It holds the run ID and the expiry time.
3. **TTL.** `duration + recovery + 10 min`. After that the lock *may* be taken over, but only if its run is gone or provably clean. A run whose fault may still be active, or that still sends heartbeats, keeps it.
4. **Release.** Normal end: released. NeedsManualIntervention: **kept**, and only a successful `chaosctl cleanup` (or **Retry rollback** on the server) releases it (`ReleaseLocksHeldBy`). That came out of the code review: otherwise a retry could stack a new fault on one that is still active.

## Review checklist

- [ ] Are guardrails global enough? Today they apply to every environment. Do you need per-environment limits (e.g. staging 50 %, dev 100 %)?
- [ ] Should the config also forbid **environments** by name (e.g. anything called `prod`), on top of the kube-context allow-list?
- [ ] Is the lock key right? Two experiments with different selectors that select the **same pods** get different locks.
- [ ] Does the TTL (`duration + recovery + 10 min`) match how long your runs really take?

## Open points


> **Fixed on 2026-12-11.** Every point below is fixed. How, and the test that proves it: [Open points and fixes](README.md#open-points-and-fixes).

1. **The lock TTL overrides "kept until cleanup".** After NeedsManualIntervention the lock is kept, but [`AcquireLock`](../../internal/safety/admission.go#L206) takes over any lock older than its TTL, so roughly 12–15 minutes later a new run can start on a target whose fault may still be active. **Suggested fix:** before taking over an old lock, load the holder's rollback record; if it is NeedsManualIntervention or still has pending items, refuse. *Severity: medium.*
2. **`maxTargets` is not enforced in percent mode.** [admission.go:109-114](../../internal/safety/admission.go#L109) checks `maxTargets` only when `mode: count`. With `mode: percent, value: 50` on a 20-replica deployment, the blast radius selects 10 targets, while `maxTargets` is 3. **Suggested fix:** also cap the count in [`blast.Select`](../../internal/blast/select.go#L46) at `maxTargets`. *Severity: medium.*
3. **The lock is per state directory.** Two Jenkins agents with separate workspaces don't see each other's locks. That's a known Phase 1 limit; Phase 2 replaces files with `TARGET_LOCK` rows in the database. *Accept for Phase 1 if one agent runs chaos per environment.* **Fixed:** SQL Server storage shares the locks ([17](17-storage.md)), and the chaos server always uses it ([19](19-control.md)).

## Tests that prove it

| Test | Proves |
|---|---|
| `TestAdmit` | Each admission rule rejects with the right code |
| `TestLock` | Second acquire is rejected TARGET_BUSY; release frees it |
| `TestExpiredLockTakeoverRespectsHolderState` | An expired lock is taken over only from a run that is gone or clean (5 holder states) |
| `TestAdmitKubeContext` | A kube context outside the allow-list is refused |
| `TestServerSettingsAreValidated` | Bad ready-made checks or a bad `maxConcurrentRuns` are refused when the config loads |
| `TestExampleConfigsLoad` | The config files in `examples/` are valid |
| Conformance test `ReleaseLocksHeldBy` ([17](17-storage.md)) | Only the named run's locks are removed |
| e2e 11, 12 | Not opted in → Rejected; 1h duration → Rejected by guardrail |

## Decision

**Keep. Mandatory.** This is what makes it safe to give chaos to many teams. All three open points are fixed. Per-environment guardrails can wait until a second real environment exists.
