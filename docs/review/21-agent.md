# 21 · Agent and run recovery

🟥 Core · Go · [`internal/agent`](../../internal/agent), [`internal/recovery`](../../internal/recovery), [`internal/wiring`](../../internal/wiring), [`internal/agentproto`](../../internal/agentproto) · ~700 lines · 45 min · [back to the guide](README.md)

## Role

The agent runs experiments **next to their targets**. It asks the server for work, runs the same `internal/runner` as `chaosctl run`, and reports back. It only makes outbound calls and never opens the database, so it can sit in a cluster or on a machine that the server can't reach.

It is also where the safety promise gets harder: the server, the agent and the network between them can each fail while a fault is active. `internal/recovery` is the shared answer. `chaosctl cleanup` and the agent undo an abandoned run with the same code.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [agent.go:1](../../internal/agent/agent.go#L1) | The three ways to lose a run, and what each does |
| 2 | [agent.go:70](../../internal/agent/agent.go#L70) | Register, then one loop for runs and one for dry runs |
| 3 | [agent.go:182](../../internal/agent/agent.go#L182), [agent.go:209](../../internal/agent/agent.go#L209) | Admission with the agent's **own** config, then the runner |
| 4 | [agent.go:328](../../internal/agent/agent.go#L328) | Heartbeat, abort requests, self-abort after 40 s |
| 5 | [agent.go:364](../../internal/agent/agent.go#L364) | The runner's store is the server: no saved intent, no injection |
| 6 | [agent.go:430](../../internal/agent/agent.go#L430) | Keeps trying to report; gives up after a minute only while shutting down |
| 7 | [agent.go:266](../../internal/agent/agent.go#L266), [recovery.go:44](../../internal/recovery/recovery.go#L44), [recovery.go:108](../../internal/recovery/recovery.go#L108) | Undo from the record, sweep by run ID, then look at the target itself |
| 8 | [wiring.go:30](../../internal/wiring/wiring.go#L30) | The only place that builds the adapters, for the CLI and the agent |

## How it works

```mermaid
flowchart TB
    H["heartbeat every 10 s"] --> A{"answer"}
    A -- "ok" --> OK["lease renewed"]
    A -- "ok, abort" --> C1["cancel: 'aborted by sara: …'<br/>or 'kill switch pressed by …'"]
    A -- "409 STALE_LEASE" --> C2["cancel: lease lost<br/>no more writes to the server"]
    A -- "none for 40 s" --> C3["cancel: lost contact"]
    SIG["SIGTERM"] --> C4["cancel: 'the agent was stopped, …'"]
    C1 & C2 & C3 & C4 --> RB["runner rolls back and verifies"]
    RB --> REP{"lease still ours?"}
    REP -- yes --> FIN["report until the server has it"]
    REP -- no --> END["say nothing: another agent closes the run"]
```

Every way out ends in a rollback. That includes a **lost lease**: this agent may have injected in the last moment, after the agent that took over had looked, so it undoes what it put in place itself. This is safe because rollback and sweep only touch things that carry this run's ID, even if a newer run already has its own fault on the same target. The plan said "touch nothing" after a 409; this is a deliberate change, because a fault that nobody owns is worse.

## Review checklist

- [ ] The agent checks the experiment against its own `chaosctl.yaml` too. A server that was misconfigured, or taken over, can't make it go past its own guardrails.
- [ ] Recovery ignores aborts, a lost server and a shutdown. Rolling back is what all of them ask for.
- [ ] `agent` imports no adapter; `internal/cli` hands it `wiring`.

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | If the **only** agent of an environment dies hard, its fault stays until an agent runs again | **Fixed** (2026-12-23): the [watchdog](28-watchdog.md) removes it after its end time. The run is closed when an agent is back |
| 2 | A stopped agent that still has a run needs up to `stop_grace_period` (5 min) | **Keep**: killing it sooner leaves the rollback to another agent |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestRunPassesAndIsFullyRecorded`, `TestAbortRuleFails`, `TestDryRunShowsTargetsAndInjectsNothing` | The normal paths, over real HTTP |
| `TestAbortNamesWhoAndWhy`, `TestKillSwitchStopsEverything` | The report says who stopped the run |
| `TestDeadAgentIsReplacedAndFenced` | Another agent rolls back; the old one can't write any more |
| `TestServerGoneMakesTheAgentRollBackByItself` | Self-abort before the lease ends |
| `TestFaultInjectedAfterTheLeaseWasLostIsUndone` | The last-moment fault is not forgotten |
| `TestShutdownRollsBackAndReportsFirst` | SIGTERM, and the reason people read: the agent was stopped, not "aborted by user" |
| `TestFailedRollbackNeedsAttentionUntilRetried` | Exit 4 keeps the target locked until a retry succeeds |
| `TestLateRollbackLeavesAnotherRunsFaultAlone`, `TestSweepDoesNotMatchByRunIDPrefix` | A late agent can't undo a newer run's fault (Docker, Toxiproxy) |
| e2e S06, S07, S08, S09, S10, S14 | Killed, frozen, server restarted, server gone, stopped, Toxiproxy gone |

## Decision

**Keep. Mandatory** for the server. The CLI doesn't need it and still works alone.
