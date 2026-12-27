# 12 · CLI: `chaosctl`

🟥 Core · Go, `spf13/cobra` · [`cmd/chaosctl`](../../cmd/chaosctl), [`internal/cli`](../../internal/cli) · about 1,100 lines · [back to the guide](README.md)

## Role

The entry point for a person at a terminal, a Jenkins stage, and the server and agent processes: all of them run `chaosctl`. This package is mostly wiring. It loads files, calls safety and the runner, and prints. But it owns four things nothing else does:

- **idempotency keys**: a Jenkins retry never injects twice;
- **signals**: Ctrl+C or Jenkins SIGTERM aborts *and rolls back*; a second signal force-exits;
- **exit codes**: the contract with Jenkins;
- **`cleanup`**: rolls back runs whose process died.

| Command | Does |
|---|---|
| `run EXP.yaml` | Admission → lock → runner → reports. Flags: `--dry-run`, `--idempotency-key`, `--seed`, `--report`, `--junit`, `--kube-context`, `--json-events` |
| `run NAME --server URL`, `abort --server URL` | The same through the chaos server: [37](37-pipelines.md) |
| `validate EXP.yaml…` | Schema + plugin params + guardrails, touching nothing (for pre-merge checks) |
| `cleanup --run-id / --idempotency-key / --all [--force]` | Roll back unfinished runs, then release their locks |
| `query EXP.yaml` | Evaluate every steady-state query now and compare it with its limits ([prometheus.md](../prometheus.md)) |
| `runs [--limit N] [--before ID]` | One page of the runs in the configured storage; flags dead runs "DEAD — run cleanup", and names those outside the page |
| `prune --older-than 90d [--dry-run]` | Remove runs that ended long ago, never one that needs a cleanup ([17](17-storage.md)) |
| `storage setup [--print-sql] [--provider P]` | Create or update the tables with a login that may, or print the SQL for an administrator ([17](17-storage.md)) |
| `report RUN_ID` | Print the stored JSON report of one run |
| `plugins [--json]` | List fault types and their params |
| `notify test [--team X]` | Send a test message to Microsoft Teams ([31](31-messages.md)) |
| `serve`, `agent`, `user add`, `user reset-password` | The chaos server, its agents and its accounts: reviewed in [19](19-control.md)–[22](22-server-packaging.md) |

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [main.go](../../cmd/chaosctl/main.go), [root.go:39-68](../../internal/cli/root.go#L39) | `os.Exit(cli.Execute())`; global flags `--config`, `--state-dir` (or `CHAOSCTL_*` env vars); any unknown error → exit 3 |
| 2 | [wiring.go](../../internal/wiring/wiring.go) | Builds the plugin registry for one environment; Docker and Kubernetes clients are created **lazily** |
| 3 | [run.go:87-133](../../internal/cli/run.go#L87) | Load config and experiment; **idempotency** |
| 4 | [run.go:135-214](../../internal/cli/run.go#L135) | Admission, kube context, kill switch → rejected report; lock |
| 5 | [run.go:219-283](../../internal/cli/run.go#L219) | Run, keep or release the lock, write reports, exit code |
| 6 | [run.go:309-329](../../internal/cli/run.go#L309) | `abortContext`: the signal handling |
| 7 | [commands.go:58](../../internal/cli/commands.go#L58), [recovery.go:44](../../internal/recovery/recovery.go#L44) | `cleanup`, `lostRecord` (sweep by run ID when the record is lost; refuses an unknown `--fault`). The rollback itself is in `internal/recovery`, shared with the agent: it checks the target before calling a run clean |
| 8 | [commands.go:23-54](../../internal/cli/commands.go#L23), [:204-259](../../internal/cli/commands.go#L204), [query.go](../../internal/cli/query.go), [store.go](../../internal/cli/store.go) | `validate`, `plugins`, `report`, `query`; opening the configured storage |
| 9 | [prune.go:27](../../internal/cli/prune.go#L27), [:146](../../internal/cli/prune.go#L146) | `prune` and `runs`: what may go is decided by the storage, the command only says what happened |
| 10 | [storage.go:12](../../internal/cli/storage.go#L12) | `storage setup`: opening the store sets it up, so the command has nothing of its own to do. Only `--print-sql` asks the provider for its script |

## How it works

### `chaosctl run`

```mermaid
flowchart TB
    S["chaosctl run exp.yaml"] --> C["load chaosctl.yaml + experiment<br/>invalid → exit 2 / 3"]
    C --> K{"--idempotency-key<br/>seen before?"}
    K -- "final" --> RET["print the first run's result<br/>exit with ITS code"]
    K -- "alive (saved < 60s ago)" --> BUSY["Rejected TARGET_BUSY, exit 2"]
    K -- "dead mid-run" --> CL["cleanup it first<br/>(fails → exit 4)"]
    K -- new --> AD
    CL --> AD["Admit (04), kube context, kill switch<br/>rejected → JSON report, exit 2"]
    AD --> LK["AcquireLock (not in dry run)"]
    LK --> SIG["abortContext: 1st signal → cancel; 2nd → exit 4"]
    SIG --> RUN["runner.Run (06), events printed live"]
    RUN --> NMI{"NeedsManualIntervention?"}
    NMI -- yes --> KEEP["keep lock<br/>'locked until cleanup succeeds'"]
    NMI -- no --> REL["release lock"]
    KEEP & REL --> REP["write JSON (+ JUnit)<br/>save report path in record<br/>print summary"]
    REP --> EXIT["exit code from status"]
```

### Signals

```mermaid
sequenceDiagram
    participant U as user / Jenkins
    participant C as chaosctl
    participant R as runner
    U->>C: SIGINT / SIGTERM (1st)
    C->>R: cancel ctx
    R->>R: stop observing → roll back (WithoutCancel) → verify
    R-->>C: Inconclusive "aborted by user", exit 2
    Note over U,C: or, if impatient…
    U->>C: SIGINT / SIGTERM (2nd)
    C-->>U: exit 4 now: "run chaosctl cleanup --all"
    Note over C: the stored record lets cleanup finish the job
```

### `chaosctl cleanup`

1. Pick records: one run ID, the newest run with a key, or `--all` (every non-final run, or with pending items).
2. Skip a record saved < 60s ago (a live runner owns it) unless `--force`.
3. Roll it back with the same executor as a normal run ([03](03-rollback.md)).
4. Success: mark it final (Inconclusive, "runner lost mid-run") and **release its target lock**. Failure: NeedsManualIntervention, print manual steps, exit 4.

Jenkins calls it from `post { aborted { … } }` with the build's idempotency key ([13](13-packaging-and-jenkins.md)).

## Review checklist

- [ ] An idempotency key whose first run ended **Error** returns that Error again. A retry after fixing Prometheus would need a new key. Is "same key = same answer, always" what you want?
- [ ] Without `--server`, this process is the runner. With it, the server runs the experiment and this process only watches ([37](37-pipelines.md)).
- [ ] The run ID is `rYYYYMMDD-HHMMSS-xxxx` (2 random bytes). Two runs in the same second on one machine have a 1-in-65,536 chance of a clash. Enough?
- [ ] Dry runs take no lock and write no record. Is that right for you?

## Open points


> **Update 2026-12-11:** points 1 and 2 are fixed.

> **Update 2026-12-24:** point 3 is fixed: [run_test.go](../../internal/cli/run_test.go).

1. **`cleanup` uses the kubeconfig's current context**, not the `--kube-context` the run used: `Registry(env, "")` (now [`Registry(env, rec.KubeContext)`](../../internal/cli/commands.go#L194)). It is harmless for pod-kill today (its rollback is a no-op), but a future Kubernetes fault with a real undo could be rolled back against the wrong cluster, or refused. **Suggested fix:** store the kube context in the rollback record. *Low.*
2. **The signal goroutine leaks.** `stop()` calls `signal.Stop(ch)` but never closes `ch`, so the goroutine in [`abortContext`](../../internal/cli/run.go#L309) waits forever. One goroutine per process, which then exits. *Cosmetic.*
3. **No unit tests of its own** (at review time; now a few, below). Idempotency is covered by e2e only (scenario 16). Do you want unit tests for it?

## Tests that prove it

| e2e scenario | Proves |
|---|---|
| 01 | `--dry-run` injects nothing |
| 11, 12 | Rejections produce exit 2 with the code in the output |
| 15 | `kill -9` mid-run leaves the toxic; `cleanup --idempotency-key --force` removes it; `runs` shows the run as Inconclusive |
| 16 | Same key twice → one run; the second call prints the first run's ID and exit code |
| 28 | `runs` page by page, `prune`, and `cleanup` of the run that `prune` kept |
| 29 | `storage setup`: a login of few rights is told what to do, and works after it |
| 14 | The abort path (in-process, same code as a signal) |
| 18 | Lost record: `cleanup` needs `--fault`, refuses a typo in it, then sweeps by run ID |

| Unit test | Proves |
|---|---|
| `TestLostRecordRejectsUnknownFault` | A typo in `--fault` is refused (code review CR1) |
| `TestCleanupKeepsNMIWhileTargetStillFaulty` | `cleanup` checks the target: still faulty, or an NMI run it cannot check → stays NeedsManualIntervention and keeps the lock; clean → Inconclusive and the lock is freed (code review CR5). In `internal/recovery` |
| `TestKillSwitchStopsTheCLIToo` | `chaosctl run` is refused while the kill switch is on in the same storage |
| `TestARetryGetsTheResultOfTheFirstRun` | Same key, the first run ended: its result, reason and report again, and no second run |
| `TestARetryDoesNotDisturbARunThatIsStillGoing` | Same key, the first run goes on: `TARGET_BUSY`, and nothing about it changes |
| `TestARetryAfterACrashUndoesTheOldFaultAndRunsAgain` | Same key, the first run crashed: its fault is removed first, then a new run starts |
| `TestNoNewRunWhileTheOldFaultCannotBeUndone` | Same key, and the old fault can't be removed: exit code 4, and no new run |
| `TestAgeInDays`, `TestPruneSaysWhatWentAndWhatStays`, `TestAStoppedPruneIsInTheAuditLog` | `prune` refuses less than a day, counts in a dry run, names what it kept, and writes one line into the audit log, also after Ctrl+C |
| `TestStorageSetup` | The SQL for the schema of the config file or without one, never a connection for it, and exit code 3 with a reason otherwise |
| `TestRunsShowsPagesAndHidesNothingUrgent` | `runs` page by page, and a dead run outside the page is named |
| `TestServeAndUserCommands` | An account made with `user add` can sign in to `serve`, which stops cleanly |
| `TestServeRefusesUnsafeSetups` | `serve` refuses to start without an agent token, on file storage, or with plain `http` on a public address |

## Decision

**Keep. Mandatory.** `runs`, `prune` and `plugins` are nice-to-have and could be dropped without loss, but they're small. `storage setup` is needed wherever the login may not create tables. Open points 1 and 2 are fixed.
