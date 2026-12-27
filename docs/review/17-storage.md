# 17. Storage: the port and its providers

🟥 Core (the port) + 🟧 Adapters (the providers) · Go · ~1 100 lines + 520 lines of conformance tests · 45 min

Read it between [03 Rollback](03-rollback.md) and [04 Safety](04-safety.md): both keep their state here.

## Role

Everything chaosctl must remember goes through one interface, `storage.Store`:

- the **rollback record** of each run (what was injected, what is rolled back, the verdict);
- the **JSON report** of each run;
- the **target locks** that stop two runs hitting the same target.

The core never names a database. A provider registers itself by name, and `storage.provider` in `chaosctl.yaml` picks one. Two exist: **file** (the default, JSON in `--state-dir`) and **sqlserver** (shared by every agent). A new one (PostgreSQL, MongoDB, a graph database) is one package, one blank import, and a passing conformance suite.

## Read in this order

1. [`internal/storage/storage.go`](../../internal/storage/storage.go): the port.
   - [L38](../../internal/storage/storage.go#L38) `ErrNotFound`, [L41](../../internal/storage/storage.go#L41) `Lock`.
   - [L55](../../internal/storage/storage.go#L55) `Store`: read every method's comment. They are the contract.
   - [L135](../../internal/storage/storage.go#L135) `Config`, [L161](../../internal/storage/storage.go#L161) `Register`, [L205](../../internal/storage/storage.go#L205) `Open` (reads the DSN from the env var named in the config).
2. [`internal/storage/storagetest/storagetest.go`](../../internal/storage/storagetest/storagetest.go): what "a correct provider" means, as 17 tests ([L35](../../internal/storage/storagetest/storagetest.go#L35) `Run`). Read it before any provider.
3. [`internal/safety/admission.go` L206](../../internal/safety/admission.go#L206) `AcquireLock`: the rule for taking over an expired lock. It lives in the core, so every provider gets the same rule.
4. [`internal/storage/file/file.go`](../../internal/storage/file/file.go): the default provider.
   - [L75](../../internal/storage/file/file.go#L75) `SaveRun` → [L372](../../internal/storage/file/file.go#L372) `writeAtomic` (temp file + rename).
   - [L207](../../internal/storage/file/file.go#L207) `TryLock` → [L319](../../internal/storage/file/file.go#L319) `createExclusive` (hard link: the lock file appears complete or not at all).
   - [L237](../../internal/storage/file/file.go#L237) `TakeOverLock`: never moves the lock file. A `.takeover` file, created exclusively, lets one taker in at a time; it replaces the lock only if it still names the old holder. [L99](../../internal/storage/file/file.go#L99) `ListRuns` skips (and warns about) a record it cannot read.
   - [L399](../../internal/storage/file/file.go#L399) `renameRetry`: Windows reports a sharing violation while another process has the file open.
5. [`internal/storage/sqlserver/migrations.go`](../../internal/storage/sqlserver/migrations.go): the tables ([L21](../../internal/storage/sqlserver/migrations.go#L21)) and [L264](../../internal/storage/sqlserver/migrations.go#L264) `migrate`, which only reads if nothing is missing. Else [L315](../../internal/storage/sqlserver/migrations.go#L315) `applyMigrations` (under `sp_getapplock`). [L356](../../internal/storage/sqlserver/migrations.go#L356) `Script` prints the same for an administrator.
6. [`internal/storage/sqlserver/sqlserver.go`](../../internal/storage/sqlserver/sqlserver.go): the shared provider.
   - [L67](../../internal/storage/sqlserver/sqlserver.go#L67) `Open`, [L104](../../internal/storage/sqlserver/sqlserver.go#L104) `describe` (never prints the password).
   - [L123](../../internal/storage/sqlserver/sqlserver.go#L123) `SaveRun`: one transaction, upsert the run, replace its items; retried if chosen as a deadlock victim.
   - [L349](../../internal/storage/sqlserver/sqlserver.go#L349) `query`: `ListRuns` skips (and warns about) a row whose JSON does not decode; `LoadRun` of that run still reports it.
   - [L495](../../internal/storage/sqlserver/sqlserver.go#L495) `TryLock` (INSERT), [L532](../../internal/storage/sqlserver/sqlserver.go#L532) `TakeOverLock` (UPDATE … WHERE run_id = @from).
   - [L573](../../internal/storage/sqlserver/sqlserver.go#L573) `dt`: every time goes in as UTC `datetime2`.
   - [L254](../../internal/storage/sqlserver/sqlserver.go#L254) `ListRuns`: one page, or only what still needs a cleanup. A row that can't be read doesn't make a page shorter.
   - [L280](../../internal/storage/sqlserver/sqlserver.go#L280) `needsCleanup` is the same rule as [`Record.NeedsCleanup`](../../internal/rollback/record.go#L107), in SQL. [L286](../../internal/storage/sqlserver/sqlserver.go#L286) `old` finds what may go, [L296](../../internal/storage/sqlserver/sqlserver.go#L296) `Prune` removes it, 100 runs per transaction.
7. [`internal/cli/prune.go`](../../internal/cli/prune.go): the commands `prune` and `runs`. Compare the safety rule with [`pruneKeeps`](../../internal/storage/storagetest/storagetest.go#L298), which tries a run in each state on every provider.
8. [`internal/cli/store.go`](../../internal/cli/store.go): the blank imports that compile providers in, and [L21](../../internal/cli/store.go#L21) `openStore`.

## How it works

```mermaid
flowchart TB
    subgraph core["core"]
        RUN["runner<br/>SaveRun (intent before inject)"]
        RB["rollback executor<br/>SaveRun (progress)"]
        SAF["safety.AcquireLock<br/>TryLock → rule → TakeOverLock"]
        CLI["cli: run, cleanup, runs, report<br/>FindRunByKey, ListRuns, SaveReport…"]
    end
    PORT["storage.Store"]
    RUN & RB & SAF & CLI --> PORT
    CTL["control (chaos server)<br/>queue, accounts, kill switch"] --> CS["storage.ControlStore<br/>= Store + the server's part"]
    CS -- "includes" --> PORT
    Q -. "implements" .-> CS
    REG["registry<br/>Register(name, factory)"] --> PORT
    F["file"] -- "init: Register(file)" --> REG
    Q["sqlserver"] -- "init: Register(sqlserver)" --> REG
    CFG["chaosctl.yaml<br/>storage.provider"] --> REG
```

### Taking a target lock

```mermaid
sequenceDiagram
    participant R as run B
    participant S as safety.AcquireLock
    participant St as storage
    R->>S: lock target K
    S->>St: TryLock(K, B, ttl)
    alt free
        St-->>S: acquired
    else held by run A
        St-->>S: holder A, expires at T
        alt not expired
            S-->>R: Rejected TARGET_BUSY
        else expired
            S->>St: LoadRun(A)
            alt A may have an active fault (pending items, or ended exit 4)
                S-->>R: Rejected TARGET_BUSY: run cleanup for A first
            else A still heartbeating
                S-->>R: Rejected TARGET_BUSY
            else A gone or clean
                S->>St: TakeOverLock(K, from A, to B)
                St-->>S: won (exactly one taker can win)
            end
        end
    end
```

### The SQL Server tables

The four tables of migration 1. The server's tables (migration 2) are drawn in [design §24](../design.md#24-data-model).

```mermaid
erDiagram
    runs ||--o{ run_items : "has"
    runs {
        nvarchar run_id PK
        nvarchar idempotency_key "filtered index"
        nvarchar status
        bit final
        int exit_code
        nvarchar kube_context
        nvarchar target_json
        datetime2 created_at
        datetime2 updated_at "heartbeat"
    }
    run_items {
        nvarchar run_id PK
        int seq PK
        nvarchar plugin
        nvarchar target_json
        nvarchar undo_json
        nvarchar state
        int attempts
    }
    run_reports {
        nvarchar run_id PK "no FK: rejected runs have a report only"
        nvarchar report_json
    }
    target_locks {
        char key_hash PK "sha256 of the key"
        nvarchar lock_key
        nvarchar run_id
        datetime2 expires_at
    }
```

Step by step, for one run on SQL Server:

1. `chaosctl run` reads `storage` from the config, takes the DSN from the env var, connects, and looks at the version of the tables. If they are older, it updates them, or says that an administrator must.
2. `FindRunByKey`: a retried Jenkins build gets the first build's verdict back.
3. `AcquireLock`: one `INSERT` into `target_locks`. Another agent inserting the same key gets a duplicate-key error and reads who holds it.
4. The runner saves the record at every step, the intent **before** each injection. A failed save there stops the run.
5. At the end: the lock row is deleted (unless the run ended NeedsManualIntervention), and the report goes into `run_reports`.
6. `chaosctl cleanup` on any machine reads the same rows.

The chaos server needs more: accounts, a queue, leases, events, teams, approvals, schedules and sent messages. That is a second, optional interface, `storage.ControlStore`, with its own conformance suite. SQL Server implements it (migrations 2 to 8) and so does the memory provider for tests; files don't. It is reviewed in [19](19-control.md).

## Review checklist

- [ ] Is the `Store` interface small enough to implement on a NoSQL or graph database? (Atomic create-if-absent and compare-and-swap are the only hard parts.)
- [ ] Does any core package import a provider? (It must not; only `internal/cli/store.go` does, and tests.)
- [ ] Is the takeover rule in `safety`, not in a provider? Could a provider bypass it?
- [ ] Do the concurrency tests really race (10 goroutines, `wg.Go`), and do they pass repeatedly? (File: 15/15; SQL Server: 10/10.)
- [ ] Is anything secret printed? (`Describe` shows host, database and schema only. The DSN never appears in logs or reports.)
- [ ] SQL: are all names that are not parameters (the schema) validated? (Yes: an identifier regex in `Open`.)
- [ ] SQL: what happens if two agents start on an empty database at once? (`TestConcurrentFirstMigration`.)
- [ ] What may the login of chaosctl do? (Read and write rows of one schema is enough. The contract runs once with such a login.)
- [ ] A new migration: does it only add something? (The running version must go on with it, and both ways must run it as one batch.)
- [ ] Can `Prune` remove a record that is still needed? (A run that never ended, ended with exit code 4, has a target that was not rolled back, or is still in the queue stays. Each case is a test.)
- [ ] Is one day the right minimum for `--older-than`? A pipeline that repeats a start after that time breaks the service again.

## Open points

These are new, found while building the providers. They are your decisions.

| # | Open point | Severity | Suggestion |
|---|---|---|---|
| 1 | ~~Lock expiry and the "still running" heartbeat use the clocks of the agents~~ **Fixed in Phase 2:** `Store.Now` is the clock that locks and heartbeats are written and judged by. SQL Server uses `SYSUTCDATETIME()`; files keep the machine's clock, which is the only one there | — | Conformance suite; [19](19-control.md) |
| 2 | ~~Nothing deletes old runs and reports~~ **Built:** `chaosctl prune --older-than 90d`, started by hand ([design §33](../design.md#old-runs)) | — | A schedule for it when you know how long results are needed ([scaling decisions](../scaling-decisions.md#6-old-runs-and-events)) |
| 3 | ~~`ListRuns` loads every run~~ **Built:** `runs` shows one page, `cleanup --all` reads only what needs a cleanup. With 20,000 runs each takes about 0.1 s | — | `ListPageByPage`, `ListWhatNeedsCleanup` |
| 4 | ~~The file provider's takeover renames the lock away for a moment~~ **Fixed (code review CR4):** putting it back could overwrite a lock another run created in that moment, so two runs held one target. The takeover no longer moves the lock: one taker at a time holds a `.takeover` file, and the lock is replaced in one atomic rename only if it still names the old holder. A crashed taker's `.takeover` file expires after 30s | — | `TestTakeOverNeverMovesForeignLockAndRecoversFromCrash` |
| 5 | ~~The SQL login needs to create the schema on first use~~ **Built:** an administrator runs `chaosctl storage setup`, or the SQL that it prints. The login of chaosctl then only reads and writes rows ([design §33](../design.md#who-sets-up-the-tables)) | — | Use such a login wherever others can reach the database |

## Tests that prove it

| Test | Proves |
|---|---|
| `storagetest.Run`, called by `TestConformance` of each provider: 17 tests (round trip, items replaced, heartbeat, not found, newest first, page by page, what needs a cleanup, what `Prune` removes and what it keeps, idempotency key, 200 KB report, lock lifecycle, takeover CAS, 10-way TryLock race, 10-way takeover race, release by run, concurrent saves) | Every provider behaves the same |
| `file_test.go` | The file provider passes it (on Windows, where file locking is strictest) |
| `sqlserver_test.go` (`CHAOSCTL_TEST_SQLSERVER_DSN`) + `TestConcurrentFirstMigration` | The SQL Server provider passes it against a real SQL Server 2022 |
| `TestALoginThatOnlyReadsAndWritesRowsIsEnough` | Both conformance suites with a login that has exactly the rights the script names |
| `TestWithoutRightsTheErrorSaysWhatToDo` | Every version in turn is the new one: refused with the command to run, then set up, then fine |
| `TestThePrintedSQLMakesTheSameTables` | Columns, indexes, keys and checks are the same as when chaosctl makes them |
| `TestThePrintedSQLDoesNothingInASystemDatabase` | Run in the wrong window, the SQL changes nothing (code review CR96) |
| `TestExpiredLockTakeoverRespectsHolderState` | The takeover rule, for 5 holder states |
| `TestTakeOverNeverMovesForeignLockAndRecoversFromCrash` | File: a takeover never moves a lock it doesn't own; a crashed taker blocks for 30s at most (code review CR4) |
| `TestCorruptRecordIsSkipped`, `TestDamagedRowIsSkippedByListRuns` | One damaged record doesn't break `ListRuns` or idempotency lookups, in either provider (code review CR6), and doesn't hide the next page (CR90) |
| `TestPruneKeepsTheReportOfADamagedRecord`, `TestPruneRemovesMoreThanOneBatch` | Files: what can't be read stays. SQL: more than 100 runs |
| `TestPruneSaysWhatWentAndWhatStays`, `TestRunsShowsPagesAndHidesNothingUrgent`, `TestAgeInDays` | What the two commands say, the line in the audit log, and the minimum age |
| e2e on `E2E_STORAGE=sqlserver`, scenario 17 from two state dirs | Locks are shared across "agents" |
| e2e 28, S37 ([prune_test.go](../../test/e2e/prune_test.go)) | Old runs are removed on the command line and in the server's container; a run that left a fault stays, and its fault can still be undone |

Run the SQL Server suite locally:

```powershell
docker compose -f examples/storage/sqlserver/docker-compose.yml up -d --wait
$env:CHAOSCTL_TEST_SQLSERVER_DSN = "sqlserver://sa:<url-encoded password from .env>@localhost:14333?database=chaos&encrypt=true&TrustServerCertificate=true"
go test ./internal/storage/...
```

Does a test hang for 30 seconds and end with "connection was forcibly closed"? Docker Desktop can lose new connections in the moment another container starts. Look for a container that restarts again and again (`docker ps`), stop it, and run the test again.

## Decision

| Option | You get | You lose |
|---|---|---|
| **Keep the port + file + SQL Server** (recommended) | Records that survive the agent, one lock for all pipelines, any database later | ~1 100 lines to own |
| Keep only file | Nothing to run | CI agents lose records; two agents can hit one target |
| Drop the port, call SQL Server directly | Fewer lines | Every future database means touching the runner and safety code |
