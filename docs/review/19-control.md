# 19 · Server core: queue, leases, accounts

🟥 Core · Go, `golang.org/x/crypto/bcrypt` · [`internal/control`](../../internal/control), [`internal/storage/control.go`](../../internal/storage/control.go), [`internal/storage/memory`](../../internal/storage/memory), [`internal/storage/sqlserver/control.go`](../../internal/storage/sqlserver/control.go) · 60 min · [back to the guide](README.md)

## Role

The rules of the chaos server, without HTTP and without a database: what a run must pass before it is queued, who gets it next, when an agent has lost it, who may sign in. It exists so several testers and agents can share one chaos service without two of them touching the same target, and without a fault being forgotten when a process dies.

Two halves:

- **`internal/control`** decides. It holds no state, so several server replicas could share one store.
- **`storage.ControlStore`** remembers, in one transaction where it matters. It is optional for a provider: SQL Server has it, files don't, and `serve` refuses to start without it. The memory provider exists for tests only.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [control.go:27](../../internal/storage/control.go#L27) | The contract. Every method's comment is a rule that the conformance suite checks |
| 2 | [control.go:268](../../internal/storage/control.go#L268) | One queue row. The rollback record stays separate, in `runs` |
| 3 | [control.go:32](../../internal/control/control.go#L32) | Lease 60 s, renew 10 s, self-abort 40 s, longest wait 30 min for a turn and 24 h for an approval |
| 4 | [control.go:230](../../internal/control/control.go#L230) | Key → kill switch → admission → target lock → queue |
| 5 | [control.go:498](../../internal/control/control.go#L498), [control.go:550](../../internal/control/control.go#L550) | Admission **again** when an agent takes the run |
| 6 | [control.go:462](../../internal/storage/sqlserver/control.go#L462), [control.go:503](../../internal/storage/sqlserver/control.go#L503) | The atomic claim; the check that every write of an agent goes through |
| 7 | [control.go:570](../../internal/storage/sqlserver/control.go#L570), [control.go:691](../../internal/storage/sqlserver/control.go#L691), [control.go:732](../../internal/storage/sqlserver/control.go#L732) | Result, report and lock end together; expired leases; stop everything in one transaction |
| 8 | [accounts.go:84](../../internal/control/accounts.go#L84), [accounts.go:163](../../internal/control/accounts.go#L163) | Rate limit counted before the password check |
| 9 | [control.go:19](../../internal/storage/storagetest/control.go#L19) | What "a correct provider" means, as 29 tests |

## How it works

### The life of a queued run

```mermaid
stateDiagram-v2
    [*] --> WaitingApproval: another team's service (29)
    WaitingApproval --> Pending: approved
    WaitingApproval --> Done: declined, aborted, kill switch, 24 h
    [*] --> WaitingApproval: Start on another<br/>team's service (no lock)
    WaitingApproval --> Pending: every team approved<br/>(takes the target lock)
    WaitingApproval --> Done: declined, abort,<br/>kill switch, 24 h
    [*] --> Pending: Start<br/>(takes the target lock)
    Pending --> Running: Claim, token + 1
    Pending --> Done: abort, kill switch, 30 min wait,<br/>or refused when claimed
    Running --> Done: Finish (current token only)
    Running --> RecoveryPending: Reap, lease expired
    RecoveryPending --> Recovering: Claim, token + 1<br/>roll back only
    Recovering --> Done: Finish
    Recovering --> RecoveryPending: Reap, that agent died too
    Done --> RecoveryPending: Retry rollback<br/>(only after exit code 4)
    Done --> [*]
```

### Starting a run

```mermaid
flowchart TB
    S["Start(user, experiment, key)"] --> K{"key used before?"}
    K -- "same experiment" --> P["return that run"]
    K -- "something else" --> C["409 conflict"]
    K -- no --> KS{"kill switch on?"}
    KS -- yes --> R1["423"]
    KS -- no --> AD["parse + safety.Admit<br/>same rules as the CLI"]
    AD -- refused --> R2["422 with every reason"]
    AD --> L["safety.AcquireLock"]
    L -- "busy: the same request sent twice?" --> W["look for the key for 0.5 s"] --> P
    L -- busy --> R3["409 TARGET_BUSY"]
    L -- locked --> Q["Enqueue: checks the switch and the key<br/>again, in one transaction"]
```

### Why a claim can't be won twice

1. The claim takes an application lock per environment (`sp_getapplock`), so claims of one environment run one after another.
2. Inside it, one `UPDATE … OUTPUT` picks the row, raises the token and sets the lease. A run waiting for recovery comes first and ignores the limit, because something may still be broken.
3. From then on every write of the agent names its token. [`held`](../../internal/storage/sqlserver/control.go#L503) locks the row and compares; an old token gets `ErrStaleLease` and nothing is written.
4. Times are the database's (`SYSUTCDATETIME()`), so agents and servers with drifting clocks agree on who owns a run.

## Review checklist

- [ ] Are the four timings right for you? Self-abort (40 s, noticed at most one renewal later) must stay below the lease (60 s): `TestAnAgentLetsGoBeforeItsLeaseEnds`.
- [ ] One run per environment at a time (`maxConcurrentRuns: 1`). Right for the mesh, whose runs share the gateway's metrics. Too strict elsewhere?
- [ ] `control` imports no provider and no `net/http`. Still true?
- [ ] A migration that was released is never edited: the server's tables are migration 2 and later ([migrations.go:114](../../internal/storage/sqlserver/migrations.go#L114)).

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | The failed sign-in counter is in the server's memory. With two replicas an attacker gets twice the tries | **Defer** until there are replicas; bcrypt keeps guessing slow meanwhile |
| 2 | Five wrong passwords a minute keep the owner of a name from signing in too | **Accept** on an internal service: open sessions go on. Company login replaces this later |
| 3 | ~~Runs and events are never deleted~~ | **Built:** `chaosctl prune`, by hand ([17](17-storage.md#open-points)). Audit entries stay, on purpose |
| 4 | ~~No time windows: a run may start at any hour~~ | **Built** ([30](30-time-windows.md)), as are teams and approvals ([29](29-teams-and-approvals.md)) |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestRolesIncludeTheLowerOnes` | An admin can do what an engineer can, an engineer what a viewer can |
| `storagetest.RunControl` (`TestControlConformance`), 36 tests, on memory **and** SQL Server | Both stores behave the same: `ConcurrentClaimsHaveOneWinner`, `ConcurrencyLimitHoldsAcrossClaimers`, `StaleTokenChangesNothing`, `ExpiredLeaseGoesToRecovery`, `RecoveryIsClaimedFirstDespiteTheLimit`, `ManualInterventionKeepsTheLock`, `KillSwitchRacesEnqueue`, `EventsResumeWithoutGapsOrDuplicates`… |
| `TestClaimChecksTheRulesAgain` | A run that the rules no longer allow is refused when it is claimed |
| `TestRunsOfOneEnvironmentTakeTurns` | The second run waits for the first |
| `TestTheSameStartSentTwiceAtOnceIsOneRun` | Two identical requests at the same moment give one run (CR17) |
| `TestOnlyHashesAreStored`, `TestParallelGuessesShareOneLimit`, `TestPasswordLength` | Tokens and passwords are stored as hashes; parallel guesses can't get around the limit |
| `TestOtherSpellingsOfANameAreNoAccount` | `Vera ` or full-width letters are no way around the limit (CR13) |
| `TestNewPasswordDoesNotEnableAnAccountDisabledMeanwhile` | A user change writes only its own fields (CR16) |
| `TestKillSwitchStopsTheCLIToo` | `chaosctl run` on the same storage obeys the switch |

## Decision

**Keep.** Without it there is no shared service: only one person at a terminal. The memory store costs 680 lines and buys agent and API tests that run in seconds without a database.
