# Chaos Service — Detailed Design

> Status: Phase 1, the Phase 2 backend and the web app are built · Working name: **chaosctl** · Owner: _TBD_
>
> This document describes the whole target. Where the code doesn't do something yet, the section starts with a **Built so far** note. The live status is in [progress.md](progress.md).
>
> **Who uses it, entry points and request flows:** see [request-flows.md](request-flows.md).

## Contents
1. [Purpose](#1-purpose)
2. [What it simulates](#2-what-it-simulates)
3. [Tech stack](#3-tech-stack)
4. [Architecture](#4-architecture)
5. [Experiment model](#5-experiment-model)
6. [Run lifecycle (full state machine)](#6-run-lifecycle)
7. [Admission control (can this run start?)](#7-admission-control)
8. [Target resolution & blast radius](#8-target-resolution--blast-radius)
9. [Pre-check, observation & metric edge cases](#9-pre-check-observation--metric-edge-cases)
10. [Injection & partial failure](#10-injection--partial-failure)
11. [Rollback (always, even when things break)](#11-rollback)
12. [Runner crash, leases & fencing](#12-runner-crash-leases--fencing)
13. [Dead-man switch (control plane unreachable)](#13-dead-man-switch)
14. [Kill switch](#14-kill-switch)
15. [Load generation edge cases](#15-load-generation-edge-cases)
16. [Environment changes during a run](#16-environment-changes-during-a-run)
17. [Jenkins integration & its edge cases](#17-jenkins-integration)
18. [Schedules and random experiments](#18-schedules-and-random-experiments)
19. [Plugin design](#19-plugin-design)
20. [Queue abstraction](#20-queue-abstraction)
21. [UI (Angular)](#21-ui-angular)
22. [Configuration layers](#22-configuration-layers)
23. [Several clusters](#23-several-clusters)
24. [Data model](#24-data-model)
25. [API](#25-api)
26. [Auth & security](#26-auth--security)
27. [Failure matrix](#27-failure-matrix)
28. [Scalability](#28-scalability)
29. [Repository layout](#29-repository-layout)
30. [Roadmap](#30-roadmap)
31. [Open questions](#31-open-questions)
32. [Local demo mesh & end-to-end testing](#32-local-demo-mesh--end-to-end-testing)
33. [Storage](#33-storage)

---

## 1. Purpose

An internal service, inspired by Netflix Chaos Monkey, that **deliberately and safely injects failures and load into our microservices** (staging / perf) and measures how they behave.

It answers:
- What happens when a service, database or external API goes down or gets slow?
- Do retries, timeouts, circuit breakers, fallbacks and autoscaling actually work?
- How much traffic can a service take before it breaks its SLOs? (capacity prediction)
- How fast do we recover?

**Design principle:** _the tool must never be the cause of an outage it didn't intend._ Every edge case below resolves toward **stop and roll back**.

Every experiment follows the same loop:

```mermaid
flowchart LR
  H["Hypothesis<br/>'payment-service keeps error rate < 1%<br/>when its DB is 2s slow'"] --> S["Measure steady state<br/>(Prometheus)"]
  S --> L["Apply load<br/>(k6, part of the experiment)"]
  L --> F["Inject fault<br/>small blast radius"]
  F --> O["Observe<br/>abort if thresholds break"]
  O --> R["Roll back<br/>always"]
  R --> V["Verify recovery"]
  V --> REP["Report: Passed / Failed / Inconclusive"]
  REP -- "fix weakness, run again" --> H
```

### Non-goals (v1)
Production experiments · long-term metrics storage · public access.

## 2. What it simulates

> **Built so far:** pod kill, container stop / pause, five ways to disturb the connection to a dependency through Toxiproxy ([§8.2](#82-disturbed-connections)), and on Kubernetes six Chaos Mesh faults: packet loss, network delay, partition, DNS errors, CPU and memory stress ([§32.9](#329-chaos-mesh-through-chaosctl)). Extra traffic from k6 is part of an experiment ([§15](#15-load-generation-edge-cases)): steady, growing or as a rush. The rest is planned.

| Category | Faults | Implemented via |
|---|---|---|
| Service failure | Kill pods, scale to 0, stop / pause container | client-go, Docker SDK |
| Dependency latency | Fixed / jittered latency (DB, cache, HTTP) | Toxiproxy, Chaos Mesh |
| Dependency outage | No answer, connection cut. A refused connection isn't a fault of its own: for the caller it is the same as a cut one, an error at once | Toxiproxy |
| Network | Packet loss, delay, partition, DNS errors | Chaos Mesh `NetworkChaos`, `DNSChaos` |
| Slow line | Little data per second, answers in small pieces | Toxiproxy |
| Resources | CPU / memory pressure | Chaos Mesh `StressChaos` |
| Load | Steady, ramp, spike during a fault; step by step to find the limit ([§15.9](#159-how-much-traffic-it-can-take)); soak by hand in the lab | k6 |

```mermaid
flowchart LR
  subgraph Faults
    F1["Service failure<br/>pod kill · container stop / pause"]
    F2["Dependency latency"]
    F7["Scale to 0"]
    F3["Dependency outage<br/>no answer · connection cut"]
    F4["Network<br/>loss · delay · partition · DNS"]
    F8["Slow line<br/>little data · small pieces"]
    F5["Resources<br/>CPU · memory"]
    F6["Load<br/>steady · ramp · spike"]
  end
  subgraph Tools
    T1[client-go]
    T2[Docker SDK]
    T3[Toxiproxy]
    T4["Chaos Mesh"]
    T5["k6"]
  end
  F1 --> T1 & T2
  F2 --> T3
  F7 -.-> T1
  F3 --> T3
  F4 --> T4
  F8 --> T3
  F5 --> T4
  F6 --> T5
  classDef planned stroke-dasharray:5 5
  class F7 planned
```

## 3. Tech stack

| Area | Built with | Planned |
|---|---|---|
| Backend | Go: `net/http` routing, `cobra`, `slog` | — |
| UI | Angular with Angular Material, ngx-formly and uPlot, served by nginx ([§21](#21-ui-angular)) | — |
| Store | JSON files or SQL Server, behind the `storage.Store` port ([§33](#33-storage)) | Other providers when needed |
| Queue | Tables in the same SQL Server, behind `storage.ControlStore` ([§20](#20-queue-abstraction)) | RabbitMQ only if the volume asks for it |
| Accounts | Own accounts, bcrypt, sessions in the database ([§26](#26-auth--security)) | Company login |
| Faults | client-go, Docker SDK, Toxiproxy, Chaos Mesh | — |
| Load | k6, started by the agent or `chaosctl` ([§15](#15-load-generation-edge-cases)); lab profiles by hand | Traffic from several machines ([scaling decisions](scaling-decisions.md#1-traffic-from-more-than-one-machine)) |
| Metrics | Prometheus | — |
| CI | GitHub Actions for this repo; Jenkins pipelines start runs on the server with `chaosctl run --server` ([§17](#17-jenkins-integration)) | — |
| Deploy | One Docker image for CLI, server and agent, one for the web app; Docker Compose on one machine ([examples/server](../examples/server)) or a Helm chart in a cluster ([§23.1](#231-the-deployment-in-a-cluster)) | — |
| Messages | Microsoft Teams, through a workflow of the channel ([§21.1](#211-messages-in-microsoft-teams)) | — |

The diagram shows the target; dashed boxes don't exist yet.

```mermaid
flowchart TB
  subgraph Presentation
    UI["Angular + ngx-formly<br/>own web image (nginx)"]
    CLI["chaosctl CLI (cobra)"]
    JK["Jenkins stage"]
  end
  subgraph Backend["Go backend — one image, chaosctl"]
    API["serve: net/http · slog"]
    AG["agent"]
    WD["watchdog"]
  end
  subgraph Data
    DB[("SQL Server<br/>data and queue")]
    FI["JSON files<br/>CLI only"]
  end
  subgraph Integrations
    K["client-go · Docker SDK"]
    TC["Toxiproxy"]
    CM["Chaos Mesh"]
    K6[k6]
    P[(Prometheus)]
    T[MS Teams]
  end
  subgraph Deploy
    DC["Docker Compose, one machine"]
    H["Helm chart on Kubernetes"]
  end
  UI --> API
  JK -->|"runs it in a pod"| CLI
  CLI -->|"--server"| API
  CLI -->|"local mode, no server"| K & TC & P & CM
  CLI --> FI & DB
  API --> DB
  AG -->|"outbound"| API
  AG --> K & TC & P & CM
  AG & CLI --> K6
  API & WD --> T
  WD --> K & TC
  DC --> UI & API & AG & WD
  H --> UI & API & AG
```

## 4. Architecture

> **Built so far:** `chaosctl serve` (API, admission, scheduler and reaper in one process), `chaosctl agent` and `chaosctl watchdog`, with SQL Server as store and queue. [§12](#12-runner-crash-leases--fencing) has the diagram of what runs today. Pipelines are clients too, with `chaosctl run --server`; without `--server` it still works alone.

```mermaid
flowchart LR
  subgraph Clients
    UI[Angular app]
    JK["Jenkins, chaosctl run --server"]
  end
  LOCAL["chaosctl run<br/>local mode, no server"]

  subgraph CP["Control plane: chaosctl serve"]
    API[REST API + SSE]
    ADM[Admission / Safety guard]
    REAP["Reaper (expired leases)"]
    SCH["Scheduler"]
  end

  DB[("SQL Server<br/>data and queue")]

  subgraph Cluster["Next to the targets, per environment"]
    AG["Agent / Runner (1..N)"]
    DK["Docker · Kubernetes API"]
    TOX[Toxiproxy]
    WD["Watchdog (dead-man switch)"]
    CM[Chaos Mesh]
    K6["k6, started by the agent"]
    APPS[Opted-in services]
  end

  PROM[("Prometheus")]
  TEAMS[MS Teams]

  UI --> API
  JK -.-> API
  API --> ADM --> DB
  REAP --> DB
  SCH --> ADM
  AG -- "claim / heartbeat (outbound only)" --> API
  AG --> DK & TOX
  AG --> CM & K6
  LOCAL --> DK & TOX & PROM & CM & K6
  DK & TOX --> APPS
  CM & K6 --> APPS
  AG --> PROM
  WD -- "removes faults past their end time" --> DK & TOX
  API & WD -- "messages to people" --> TEAMS
  classDef planned stroke-dasharray:5 5
  class JK planned
```

| Component | Responsibility |
|---|---|
| API | CRUD, start/abort runs, plugin catalog, guardrails, kill switch, SSE live events |
| Admission | Every start request passes the checks in §7 |
| Scheduler | Part of the server: starts experiments at their time, or at a random moment. The database makes sure that each start happens once (§18) |
| Reaper | Finds expired leases, hands runs to rollback recovery (§12) |
| Announcer | Part of the server: tells people in Microsoft Teams when somebody has to act (§21.1) |
| Agent/Runner | Claims runs for its cluster, drives the state machine |
| Watchdog | Independent process next to the targets that removes faults past their end time, when nobody is left to undo them (§13) |

Who the users and clients are, every entry point, and step-by-step flows for each request: [request-flows.md](request-flows.md).

## 5. Experiment model

Experiments are versioned data. **A run is pinned to one experiment version** — editing an experiment never changes a running run.

> **Built so far:** everything below. The sample shows the target format, so today's `chaosctl` refuses it: `load` takes other parameters now ([§15.3](#153-in-the-experiment)), and a Toxiproxy fault needs `target.kind: toxiproxy` and takes no `blastRadius`. Files that run are in [examples/experiments](../examples/experiments).

```yaml
apiVersion: chaos/v1
kind: Experiment
metadata:
  name: payment-db-latency
  team: payments
spec:
  environment: staging
  target:
    kind: kubernetes
    namespace: payments
    selector: { app: payment-service }
  fault:
    type: toxiproxy.latency
    params: { proxy: payment-db, latencyMs: 2000, jitterMs: 200 }
  blastRadius: { mode: percent, value: 50, minHealthyRemaining: 1 }
  duration: 5m
  load:
    type: k6
    params: { target: checkout, pattern: steady, rate: 50 }   # §15.3
  steadyState:
    - name: error-rate
      query: sum(rate(http_requests_total{app="payment-service",code=~"5.."}[1m])) / sum(rate(http_requests_total{app="payment-service"}[1m]))
      max: 0.01
    - name: p99-latency
      query: histogram_quantile(0.99, sum(rate(http_request_duration_seconds_bucket{app="payment-service"}[1m])) by (le))
      max: 1.5
  abortWhen:
    - { ref: error-rate, max: 0.10, for: 30s }
  recovery: { within: 2m }
```

```mermaid
classDiagram
  class Experiment {
    name
    team
    versions
  }
  class ExperimentVersion {
    version
    environment
    duration
    createdBy
  }
  class Target {
    kind: kubernetes | docker | toxiproxy
    namespace
    selector
  }
  class Fault {
    type: plugin name
    params: validated by the plugin
  }
  class BlastRadius {
    mode: count | percent
    value
    minHealthyRemaining
  }
  class Load {
    optional
    type: k6
    params
  }
  class SteadyStateCheck {
    name
    query: PromQL
    min / max
    for: duration, optional
  }
  class AbortRule {
    ref: check name
    max
    for: duration
  }
  class Recovery {
    within: duration
  }
  Experiment "1" --> "many" ExperimentVersion
  ExperimentVersion --> Target
  ExperimentVersion --> "0..1" Fault
  ExperimentVersion --> BlastRadius
  ExperimentVersion --> "0..1" Load
  ExperimentVersion --> "1..*" SteadyStateCheck
  ExperimentVersion --> "0..*" AbortRule
  ExperimentVersion --> Recovery
```

A version must have a fault, load, or both (load-only = performance / capacity test).

## 6. Run lifecycle

```mermaid
stateDiagram-v2
  [*] --> Pending: admitted (§7)
  Pending --> Rejected: re-check failed at claim time
  Pending --> Cancelled: aborted, kill switch, or waited 30 min
  Pending --> Claimed: agent takes the lease

  Claimed --> PreCheck
  PreCheck --> Skipped: already unhealthy / too few targets
  PreCheck --> Rejected: target not opted in
  PreCheck --> Error: metrics unavailable / no targets
  PreCheck --> Cancelled: aborted
  PreCheck --> DryRun: dry run ends here
  PreCheck --> Injecting: healthy
  PreCheck --> Error: extra traffic did not reach its rate (§15.4)

  Injecting --> Observing: all injections OK
  Injecting --> RollingBack: partial / failed injection (§10), abort

  Observing --> RollingBack: duration ended
  Observing --> Aborting: abort rule / kill switch / user abort / metrics lost / fault vanished
  Aborting --> RollingBack

  RollingBack --> Verifying: all rollbacks OK
  RollingBack --> NeedsManualIntervention: rollback failed after retries (§11)

  Verifying --> Passed: hypothesis held, recovered in time
  Verifying --> Failed: hypothesis broken / slow recovery
  Verifying --> Inconclusive: aborted by a person / metric gaps / fault vanished
  Verifying --> Error: partial injection
  Verifying --> NeedsManualIntervention: fault still active

  Passed --> [*]
  Failed --> [*]
  Inconclusive --> [*]
  Skipped --> [*]
  DryRun --> [*]
  Error --> [*]
  Rejected --> [*]
  Cancelled --> [*]
  NeedsManualIntervention --> RollingBack: Retry rollback / cleanup
```

| Final status | Meaning | Jenkins exit |
|---|---|---|
| Passed | Hypothesis held, recovered in time | 0 |
| Failed | Service did not tolerate the fault | 1 |
| Measured | A search for the traffic limit found its answer, and no goal was set ([§15.9](#159-how-much-traffic-it-can-take)) | 0 |
| Inconclusive | Result not trustworthy (env changed, generator saturated, metric gaps) | 2 |
| Skipped | System unhealthy before start — nothing injected | 2 |
| Rejected / Cancelled | Never started | 2 |
| Error | Tool / infra problem | 3 |
| NeedsManualIntervention | Fault may still be active — **page a human** | 4 |

**Invariant:** once `Injecting` is entered, the only way out is through `RollingBack`.

> **Built so far:** everything except the reactions to environment changes. Extra traffic starts and is checked inside `PreCheck` ([§15.4](#154-the-order-of-a-run)). On the server the queue has its own states around this: `Pending` → `Running` → `Done`, or `RecoveryPending` → `Recovering` → `Done` when an agent is lost ([§12](#12-runner-crash-leases--fencing)). A dry run ends as `DryRun` (exit 0). There is no "I fixed it by hand" button yet: **Retry rollback** or `chaosctl cleanup` closes the run once the target is clean.

## 7. Admission control

Runs on `POST /api/runs`, and **again** when a runner claims the run (things can change while queued). `chaosctl run` applies the same rules in its own process.

> **Built so far:** idempotency key, kill switch, environment, parameters, guardrails, target lock, the time window, and the wait for a free slot in the environment. The opt-in is checked when the targets are resolved, just before injecting, because only the agent can see them. A busy target is always refused, never queued. Owners and approvals ([§7.1](#71-teams-and-approvals)) and time windows ([§7.2](#72-time-windows)) are built too, and an administrator can make the rules stricter in the app ([§7.3](#73-safety-rules-in-the-app)). **Not built:** dependency conflicts.

```mermaid
flowchart TD
  S([Start request]) --> I{Idempotency key seen?}
  I -- yes --> RET[Return existing run]
  I -- no --> K{Kill switch active?}
  K -- yes --> R1[Reject: kill switch]
  K -- no --> E{Environment allowed?}
  E -- no --> R2[Reject: env not allowed]
  E -- yes --> G{Fault allowed, params valid,<br/>within guardrails?<br/>max duration, max blast radius}
  G -- no --> R6[Reject: which rule, and why]
  G -- yes --> W{Ends inside the time window?}
  W -- no --> R5[Reject: when it can start]
  W -- yes --> DC{No dependency conflict?}
  DC -.-> R9[Reject]
  DC --> OW{Service of another team?}
  OW -- yes --> AP[Wait for its approval, at most 24 h<br/>target stays free for others]
  AP -- approved --> L
  AP -- "declined, or no answer" --> R8[Cancelled]
  OW -- no --> L{Target already locked?}
  L -- yes --> R7[Reject: target busy]
  L -- no --> P[Create Pending run + target lock]
  P --> C{Free slot in the environment?}
  C -- no --> QW[Wait, at most 30 min] --> C
  C -- yes --> A[An agent claims it:<br/>the same rules are checked again]
  A --> O{Target opted in?}
  O -- no --> R4[Rejected: not opted in<br/>nothing injected]
  O -- yes --> RUN[Run]
  classDef planned stroke-dasharray:5 5
  class DC,R9 planned
```

Edge cases handled:
- **Jenkins retries the same build step** → idempotency key (`<job>:<build>:<experiment>`) returns the existing run.
- **Guardrails changed while queued** → re-check at claim; run becomes `Rejected`.
- **Overlapping experiments** on dependent services would make results meaningless → rejected unless explicitly allowed (GameDay mode).
- **Daylight saving / timezones** → each environment's windows carry an IANA time zone ([§7.2](#72-time-windows)).

### 7.1 Teams and approvals

A service can belong to a team. Whoever starts an experiment on another team's service waits until that team has approved it. **Without teams nothing changes**: a service that belongs to nobody can be tested by every engineer.

```mermaid
stateDiagram-v2
  [*] --> WaitingApproval: another team owns the service
  [*] --> Pending: own team, or no owner
  WaitingApproval --> Pending: every team asked has approved<br/>rules checked again, target locked
  WaitingApproval --> Cancelled: declined, aborted, "Stop everything",<br/>or no answer for 24 h
  Pending --> Running: an agent takes it<br/>owners and rules checked again
  Pending --> Rejected: a team or an owner changed
  Running --> [*]
  Cancelled --> [*]
  Rejected --> [*]
```

**Who is asked**

| The run touches | Asked |
|---|---|
| A service of the own team, or one without an owner | Nobody |
| A service of another team | That team |
| Several services: both ends of a broken connection, or the address that gets extra traffic | Every team that owns one of them |
| Something that is not one known service, while the environment has owners. For example a selector written by hand | The administrators. An administrator who starts such a run needs nobody |

**Who may answer:** an engineer or administrator of the team that was asked. Any administrator may answer for it in an emergency, and the audit log says so. Nobody approves their own run.

| Decision | Why | Not chosen |
|---|---|---|
| Teams, members and owners are in the database, changed by an administrator in the app | The accounts are there too, and a change needs no restart | `chaosctl.yaml` |
| A waiting run doesn't lock its target. The last approval does | A run can wait for hours, and must not keep others off the service. If the target is busy at that moment, the approval answers `409` and can be given later | Lock from the start |
| What was approved is what runs: one version of the experiment, and the owners of that moment. They are checked again when an agent takes the run | Otherwise a service could change hands between approval and start | Trust the approval |
| `chaosctl run` on the same storage is refused for a service that has an owner (`NEEDS_APPROVAL`) | It doesn't know who is asking, so it would be a way around the owner | A flag "approved by" |
| Dry run, abort, rollback and "Stop everything" never need an approval | They break nothing, or make things safe | |

**Limits**

- The server can't see targets. It knows a Kubernetes service by the labels in the settings file, so a pod that carries the labels of two services counts for the one that was picked.
- Owners belong to the name of an environment. A CLI that calls the same place by another name is not stopped by them.
- Without Microsoft Teams messages ([§21.1](#211-messages-in-microsoft-teams)) nobody is told that an approval is waiting; the menu shows the number.

### 7.2 Time windows

An environment can say when experiments may run, for example only while people are at work. **Without windows every hour is allowed.**

```yaml
environments:
  mesh:
    windows:
      timezone: Africa/Cairo
      open:
        - { days: [sun, mon, tue, wed, thu], from: "08:00", to: "18:00" }
```

```mermaid
flowchart LR
  N["Now"] --> F{"Now + traffic before the fault<br/>+ fault + recovery<br/>before the window closes?"}
  F -- yes --> OK["Allowed"]
  F -- no --> R["Refused: OUTSIDE_WINDOW<br/>says when it can start"]
```

| Checked when | If it doesn't fit |
|---|---|
| A run is started, in the app or with `chaosctl run` | Refused, nothing is stored |
| The last team approves | The approval is refused and can be given later. The run goes on waiting |
| An agent takes the run | `Rejected`. It waited in the line until the window was nearly over |
| The agent begins, with its own copy of the file | `Rejected` |

| Decision | Why | Not chosen |
|---|---|---|
| The whole run must fit: extra traffic, fault and the longest allowed recovery | A fault that starts at 17:59 is active when everybody has left | Only the start counts |
| A run outside the window is refused, and says when it can start | A run that starts by itself hours later surprises people. For a planned start there are schedules ([§18](#18-schedules-and-random-experiments)) | Keep it waiting until the window opens |
| Abort, rollback, retry rollback and the watchdog never look at the window | Undoing a fault must always be possible | |
| A dry run is always allowed | It breaks nothing | |
| No exception for administrators | They can change the hours ([§7.3](#73-safety-rules-in-the-app)), and the audit log shows it to everybody | A button "start anyway" |
| The server uses the clock of the database, and the environment's own time zone | All servers agree, and daylight saving time is right | The clock of the browser |

**Details**

- A window whose `to` is not after its `from` closes on the next day: `22:00` to `02:00`. For whole days: `00:00` to `24:00`.
- Windows that touch or overlap count as one, so a run may go on over midnight if both days are open.
- With extra traffic, the time in which it builds up before the fault counts too: at most 70 seconds ([§15.4](#154-the-order-of-a-run)). The time for the first health checks, a few seconds, is not counted.
- In a time zone that changes its clock at midnight, such as Cairo, a window that opens at `00:00` may open an hour early on that one day.
- If the file sets no windows, an administrator can set them in the app ([§7.3](#73-safety-rules-in-the-app)).

### 7.3 Safety rules in the app

An administrator can make an environment stricter in the app, for example for a release week, without changing a file or restarting anything. **The settings file stays the outer limit: the app can only make a rule stricter, never looser.**

| Rule | In the app | Not possible |
|---|---|---|
| Longest run | Any time up to `maxDuration` of the file | Longer |
| Largest share of a service | Any percentage up to `maxBlastRadiusPercent` | More |
| Most targets at once | Any number up to `maxTargets` | More |
| Faults | Switch off faults that the file allows | Add one |
| Opening hours | Set them, if the file has none | Change hours that the file sets |

Addresses, clusters, allowed proxies and tokens stay in the file. Whoever could add an address in the app could aim a fault at any server. (A way to do it safely is designed, not built: [§22.1](#221-services-added-in-the-app).)

```mermaid
flowchart LR
  F["Settings file<br/>outer limit"] --> N["The stricter<br/>of both"]
  A["Rules set in the app<br/>one version per environment"] --> N
  N --> S1["Save an experiment"]
  N --> S2["Start · last approval"]
  N --> S3["An agent takes the run"]
  N --> S4["chaosctl run<br/>on the same database"]
  F --> AG["The agent checks its<br/>own copy of the file too"]
```

| Decision | Why | Not chosen |
|---|---|---|
| Only stricter | A mistake in the app, or a stolen account, can't open an environment further than whoever runs the servers allowed | Everything editable in the app |
| A field left empty means "as in the file" | If the file changes later, the environment follows it | Copy the numbers of the file into the database |
| Faults are switched **off**, not listed as allowed | A fault that is added to the file later works at once, as whoever edits the file expects | A second list of allowed faults |
| Hours in the file can't be changed in the app | One place decides. If the file gets hours later, they replace those of the app | Combine both: nobody could say any more why it is closed |
| Rules are read from the database at every check | A new rule counts for everything that has not started, on every server at once | Keep them in memory and tell the other servers |
| A running experiment keeps its rules | Stopping it is a decision of its own: **Abort** or **Stop everything** | End it at once |
| The server tells the agent the most targets | How many targets there are is only known next to them. The agent takes the smaller number of the file and the server | |

A run that waits when a rule changes is checked again when an agent takes it. If it no longer fits, it ends as `Rejected` with the reason. Every change is in the [audit log](#212-results-and-audit-log), with the old and the new value.

## 8. Target resolution & blast radius

```mermaid
flowchart TD
  A[Resolve selector] --> B{Any targets found?}
  B -- no --> E1[Error: no targets — nothing injected]
  B -- yes --> O{Any opted in?}
  O -- no --> E0[Rejected: not opted in]
  O -- yes --> D{Any of them Ready,<br/>and not protected?}
  D -- no --> E2[Skipped: none can be hit]
  D -- yes --> F["count = value, or ceil(total × percent)<br/>capped by maxTargets"]
  F --> G{"total − count ≥ minHealthyRemaining?<br/>(always at least 1)"}
  G -- no --> I[Reduce count to keep the minimum healthy]
  I --> J{count ≥ 1?}
  J -- no --> E3[Skipped: too few replicas for a safe blast radius]
  J -- yes --> K
  G -- yes --> K[Pick targets randomly, seed stored in the report]
  K --> L[Each target goes into the rollback record<br/>before it is injected]
```

| Edge case | Behaviour |
|---|---|
| Selector matches 0 pods | `Error`, nothing injected |
| Selector matches pods in a non-opted-in namespace | Filtered out; never touched |
| 50% of 1 replica | `ceil` → 1, but `minHealthyRemaining: 1` → reduced to 0 → `Skipped` (unless full outage allowed) |
| `minHealthyRemaining: 0` | Still keeps **one** target healthy: leaving none is a full outage, and only `allowFullOutage` may ask for that (refused today). A single replica → `Skipped` |
| Owner scales down during a pod-kill run | Verification lowers its bar by the scale-down (desired replicas of the Deployment / StatefulSet / DaemonSet are recorded at start) |
| Pods not Ready | Not chosen; if too few Ready pods → `Skipped` |
| Pods whose disruption budget allows no removal now | Not chosen by a pod kill; if all are protected → `Skipped` ([§8.1](#81-disruption-budgets)) |
| HPA adds pods during run | New pods are **not** targeted (snapshot at start); noted in the report ([§16](#16-environment-changes-during-a-run)) |
| Random selection | Seed saved → the run can be reproduced |
| Docker targets | Same flow; selection by Compose project/service labels |
| Chaos Mesh faults | Same flow: chaosctl picks the pods and creates one object per pod, by exact name. Chaos Mesh never picks |
| Memory stress on a pod without a memory limit, or with one no larger than the stress | Not eligible: it could take down the node, or only kill the container |

### 8.1 Disruption budgets

With a `PodDisruptionBudget` the owner of a service tells Kubernetes how many of its pods must stay healthy whenever somebody removes pods on purpose. The pod kill respects it: it asks for an **eviction**, as `kubectl drain` does, instead of deleting the pod. A deletion passes over every budget.

```mermaid
flowchart TD
  R["Before the run: read the budgets of the namespace"] --> P{"Does the budget of a pod<br/>allow a removal now?"}
  P -- no --> X["This pod is no target"]
  X --> N{"Any other pod?"}
  N -- no --> S1["Skipped: names the budget"]
  N -- yes --> C
  P -- "yes, or it has none" --> C["Choose the targets (§8)"]
  C --> E["Evict one pod after the other"]
  E --> K{"Kubernetes agrees?"}
  K -- "yes, every time" --> O["Observe as usual"]
  K -- "no, at the first pod" --> S2["Skipped: nothing was killed"]
  K -- "no, after some pods" --> I["Inconclusive: fewer were hit than planned"]
```

| Question | Answer |
|---|---|
| Why look first, if Kubernetes decides anyway? | The answer comes before anything is touched, also in a dry run. Kubernetes still has the last word, because a budget can change between the look and the kill |
| Why is a refusal no `Error`? | Nothing is wrong with the tool or the service. The owner said no, as with `minHealthyRemaining` |
| Why no verdict if some pods were killed? | The experiment asks what happens when *two* pods go. One pod doesn't answer that. The killed pod comes back by itself |
| A pod with two budgets | Kubernetes evicts no such pod, so it is no target |
| Is it still a crash? | Yes. With `gracePeriodSeconds: 0`, the default, the pod is gone at once, as before |
| Rights | `create` on `pods/eviction` and `list` on `poddisruptionbudgets`, in the opted-in namespaces. The right to delete pods is gone, so nobody can use the agent's account to pass over a budget. Without the right to read budgets, only Kubernetes decides |
| The Chaos Mesh faults | They remove no pod, so a budget doesn't count for them |

There is no switch to pass over a budget. A real crash doesn't ask, but on a shared cluster the word of the owner counts more. Whoever wants to test it anyway asks the owner to lower the budget for that time.

### 8.2 Disturbed connections

A dependency can fail in more ways than "slow", and callers react differently to each one. Where the calls go through Toxiproxy, chaosctl can disturb the connection in five ways. All of them are the same plugin with other data: name, parameters, limits, and what to ask of Toxiproxy.

```mermaid
flowchart TD
  Q{"What does the caller get?"} -->|"an answer, but late"| L{"Why late?"}
  Q -->|"no answer"| T["toxiproxy.timeout<br/>it waits until its own limit"]
  Q -->|"an error at once"| R["toxiproxy.reset-peer<br/>the connection is cut"]
  L -->|"every answer waits"| LA["toxiproxy.latency"]
  L -->|"a large answer needs longer"| B["toxiproxy.bandwidth<br/>so many KB per second"]
  L -->|"it arrives in drops"| S["toxiproxy.slicer<br/>small pieces with pauses"]
```

What a caller sees, measured with one request through the real Toxiproxy (2.12) on 2026-12-24. Without a fault it took less than 0.01 s:

| Fault | Setting | The caller |
|---|---|---|
| `toxiproxy.timeout` | the request is lost (`stream: upstream`, the default) | Still waits after 3 s, when it gave up |
| | the same, `closeAfterMs: 700` | Connection closed after 0.70 s |
| | the answer is lost (`stream: downstream`) | **An error at once.** The service closes its connection after the answer, and Toxiproxy passes that on |
| `toxiproxy.reset-peer` | `afterMs: 0` | "Connection reset by peer" at once |
| | `afterMs: 300` | The same after 0.30 s |
| `toxiproxy.bandwidth` | `rateKBps: 1` | The answer after 0.12 s: it is only about 120 bytes long |
| `toxiproxy.slicer` | pieces of 10 bytes, 40 ms pause | The answer after 0.6 s |

| Decision | Why |
|---|---|
| The timeout loses the request, not the answer | With the answer lost, a caller of a service without keep-alive doesn't wait at all (third row). It would be a second `reset-peer` under a wrong name |
| Our own parameter names (`closeAfterMs`, `pauseMs`) | Toxiproxy calls two different things `timeout`, and counts one pause in microseconds. The app shows our names with their unit |
| No bandwidth of 0 | Nothing would get through. That is `toxiproxy.timeout` |
| One name pattern for all | `chaos-<runID>-<fault>-until-<end time>`: `cleanup`, the sweep and the watchdog find each kind without knowing which one it was |
| The watchdog looks once per platform | Any of the five faults finds the toxics of all five. With one look per fault, five loops would do the same work and log the same line five times |

## 9. Pre-check, observation & metric edge cases

> **Built so far:** all of it except the check for stale samples. While observing there is no separate retry: an unreachable Prometheus counts as a gap, like an empty result, and `maxGaps` gaps in a row (default 3) abort the run.

```mermaid
flowchart TD
  A[Query each steady-state metric] --> P{Phase?}
  P -- PreCheck --> Q1{A usable value?}
  Q1 -- "Prometheus unreachable" --> R{Retry with backoff}
  R -- "still failing" --> X1[Error: metrics unavailable<br/>nothing injected]
  R -- ok --> Q1
  Q1 -- "empty, NaN or Inf" --> X3[Error: bad query or no traffic<br/>nothing injected]
  Q1 -- yes --> U{Within its limits?}
  U -- no --> SK[Skipped: already unhealthy]
  U -- yes --> GO[Inject]

  P -- Observing --> Q2{A usable value?}
  Q2 -- "unreachable, empty, NaN or Inf" --> G1["Count as a gap"]
  G1 --> G2{"maxGaps in a row?<br/>(default 3)"}
  G2 -- yes --> X2["Abort (fail-safe): we are blind"]
  G2 -- no --> A
  Q2 -- yes --> F{"Sample stale?"}
  F -.-> G1
  F --> H{Threshold breached?}
  H -- no --> OK[Healthy sample]
  H -- yes --> I{"Breached continuously<br/>for the 'for:' duration?"}
  I -- no --> PEND[Pending breach — keep watching]
  I -- yes --> AB[Hypothesis broken,<br/>or an abort rule stops the run]
  classDef planned stroke-dasharray:5 5
  class F planned
```

Rules:
- **Empty is never zero.** An empty error-rate result usually means no traffic or a typo — treating it as 0% would make every run pass.
- **Blind = abort.** If metrics disappear mid-run we cannot see damage, so we stop.
- **`for:` duration** prevents aborting on one noisy sample (flapping).
- **Pre-check with no traffic** → suggest enabling load in the experiment.
- **Metric gaps** in the observation window → final status at best `Inconclusive`.

## 10. Injection & partial failure

```mermaid
sequenceDiagram
  participant R as Runner
  participant DB as Store
  participant I as Injector

  R->>DB: save intent A
  R->>I: Inject(A)
  I-->>R: ok
  R->>DB: A applied + undo data
  R->>DB: save intent B
  R->>I: Inject(B)
  I-->>R: ok
  R->>DB: B applied + undo data
  R->>DB: save intent C
  R->>I: Inject(C)
  I-->>R: error (pod gone / API 500)
  Note over R: Partial injection = unsafe, unclear result.<br/>C may have been hit: it stays "intent"
  R->>I: Rollback(C), Rollback(B), Rollback(A)
  R->>I: Sweep by run ID, then verify
  R->>DB: final = Error
```

- Rollback record is written **before** each injection (intent) and updated **after** (applied). A crash between the two is covered because rollbacks are **idempotent** (removing a toxic that doesn't exist = success).
- A platform may **refuse** a target, for example because of a disruption budget ([§8.1](#81-disruption-budgets)). Nothing was changed there, so its intent is taken out of the record again. At the first target the run is `Skipped`, later it is `Inconclusive`.
- Inject timeout per target (default 30s). A timeout is treated as "maybe applied" → rollback is attempted anyway.
- Everything a fault leaves behind **carries the run ID**, so it can be found and cleaned even if the record is lost: a toxic has it in its name (`chaos-<run>-latency-until-<end time>`), a stopped container has a marker volume labelled `chaos.company/run-id` and `chaos.company/until`. A killed pod leaves nothing behind.

## 11. Rollback

```mermaid
flowchart TD
  A[Start rollback] --> B[Load rollback record]
  B --> C["For each item that may still be active<br/>(intent, applied, failed), newest first"]
  C --> D[Call plugin Rollback — idempotent]
  D --> E{Success?}
  E -- yes --> F[Mark item done]
  E -- no --> G{Retries left?<br/>exponential backoff, max 5}
  G -- yes --> D
  G -- no --> H[Mark item failed]
  F --> I{More items?}
  H --> I
  I -- yes --> C
  I -- no --> J[Sweep: find anything still tagged<br/>with this run ID → remove]
  J --> K{Any item failed, or sweep error?}
  K -- no --> L[Verifying: is each target back?<br/>containers running, pods ready, no toxics]
  L --> M{Fault still active?}
  M -- no --> N[Wait for steady state → verdict]
  M -- yes --> O
  K -- yes --> O[NeedsManualIntervention<br/>exit 4, target stays locked<br/>report and web app show the undo steps]
  O --> T["On the server: a message<br/>in Microsoft Teams, if set up"]
```

Plugin-specific rollback (scale to 0 is planned):

| Fault | Rollback | Verification |
|---|---|---|
| Pod kill | Nothing to undo (controller recreates) | Ready replicas back to snapshot count within `recovery.within` |
| Scale to 0 | Restore replicas from snapshot (not current spec — HPA may have changed it) | Ready replicas = snapshot |
| Container stop/pause | Start / unpause, then remove the run's marker volume | Container running + healthy |
| Toxiproxy | Delete toxic by name | Proxy has no toxics with run-id |
| Chaos Mesh | Delete the object and wait until it is gone: its finalizer goes only after Chaos Mesh undid the fault. Still there after the retries → `NeedsManualIntervention`. The finalizer is **never** removed by force: that would leave the fault with nothing pointing to it | Object gone, ready replicas back |

**Safety net:** a Chaos Mesh object carries its own **TTL** (`duration` = `guardrails.maxDuration` + 5 min), so the fault ends even if the agent, the server and the database are all gone. Toxiproxy and Docker have no TTL of their own, so those faults carry an **end time** and the watchdog in §13 removes them.

## 12. Runner crash, leases & fencing

Built in Phase 2: `chaosctl serve` (the control plane) and `chaosctl agent` (runs experiments next to their targets). `chaosctl run` still works alone, without either.

```mermaid
flowchart LR
  B["Browser or script"] -->|"/api, session cookie"| S["chaosctl serve<br/>rules, queue, accounts"]
  S --> DB[("SQL Server<br/>queue, leases, records, events")]
  A["chaosctl agent<br/>one or more per environment"] -->|"/agent, outbound only, agent token"| S
  A --> T["Docker, Toxiproxy, Kubernetes"]
  A --> P["Prometheus"]
```

An agent holds a **lease** on a run: 60 s, renewed every 10 s. Each claim raises the run's **fencing token**, and every write of an agent carries it. A write with an old token gets 409 and changes nothing on the server, so a "zombie" agent can't overwrite the state.

```mermaid
sequenceDiagram
  participant A1 as Agent 1
  participant S as Server
  participant RP as Reaper (in the server)
  participant A2 as Agent 2

  A1->>S: claim → run 42, token 7
  loop every 10s
    A1->>S: heartbeat(42, token 7)
  end
  Note over A1: Agent 1 dies while the fault is active
  RP->>S: lease of run 42 expired → RecoveryPending
  A2->>S: claim → run 42 (Recovering), token 8, rollback record
  A2->>A2: roll back from the record, sweep by run ID, verify
  A2->>S: report Inconclusive (or NeedsManualIntervention)
  Note over A1: Agent 1 comes back
  A1->>S: heartbeat(42, token 7)
  S-->>A1: 409 STALE_LEASE → undo only what it injected itself, report nothing
```

Rules:
- A recovered run **never resumes injecting or observing**. It is only rolled back.
- **Self-abort comes before takeover.** An agent that can't renew for 40 s rolls back by itself. Its lease lasts 60 s, so it has let go before another agent may claim the run.
- **After a 409 the old agent still undoes its own fault.** It could have injected in the last moment before it lost the lease, after the other agent had looked. Rollback and sweep only touch things tagged with this run's ID, so a newer run on the same target is not disturbed (`TestLateRollbackLeavesAnotherRunsFaultAlone`, `TestSweepDoesNotMatchByRunIDPrefix`, e2e S07).
- Leases, lock expiry and heartbeats use the **database clock**, never an agent's.
- The intent is saved on the server before anything is injected. If that save fails, nothing is injected.
- After a restart the server waits 20 s before it takes runs away, so agents that kept their runs safe can report first.
- One run per environment at a time by default (`maxConcurrentRuns`), because runs that share a gateway's metrics spoil each other's verdict. Others wait in order; after 30 minutes a waiting run is cancelled.
- The target lock is taken when the run is queued and ends with the run. Its expiry covers the longest wait plus the run, so a lost run can't lock a service forever.

## 13. Dead-man switch

> **Built.** The agent rolls back by itself after 40 s without the server, from the record in its memory. If nobody is left to roll back, the watchdog removes the fault after its end time. Code: [review 28](review/28-watchdog.md).

**Goal:** no fault stays in a service for good, even if the agent, the server and the database are all gone.

**Chosen on 2026-12-23: an end time on the fault itself.** Each fault carries the time after which nobody can still need it. A small separate program, the watchdog, removes every fault past that time.

```mermaid
flowchart TD
  A[Agent gets no answer from the server] --> B{For longer than 40 s?}
  B -- no --> C[Keep running, keep retrying]
  B -- yes --> D[Agent aborts by itself:<br/>rolls back from the record in its memory]
  D --> F[Report when the server is back]

  I["Agent or chaosctl run injects a fault"] --> T["The fault carries its end time"]
  T --> N["Normal case: rolled back by the run itself"]
  T --> W["Watchdog looks every 15 s"]
  W --> X{"Past its end time?"}
  X -- no --> W
  X -- yes --> Y["Remove the fault, write it to the log"]
  Y --> W
```

### 13.1 Ways considered

| Way | Fault gone after | Why (not) |
|---|---|---|
| **End time on the fault** (chosen) | Planned end plus 2 to 3 minutes at most | Needs no server, no database and no guess whether an agent is alive. Also covers a killed `chaosctl run` |
| Sign of life: the agent reports to the watchdog | About 90 s | Needs a shared place for the reports. A cut network looks like a dead agent. No help for a killed `chaosctl run` |
| A second agent per environment | About 60 s | Works today, but needs the server and the database, and one wrong setting can stop both agents. Can be added on top |

### 13.2 The end time

- **How it is calculated:** time of the injection + 30 s for each target not yet injected (the longest an injection may take) + `duration` + 1 minute. A run that still works never reaches it: its own rollback starts right at the end of `duration`.
- **Where it is kept:**

| Fault | Where |
|---|---|
| A disturbed connection (Toxiproxy) | In the name: `chaos-<run ID>-<fault>-until-<unix seconds>`. A toxic has no other free field |
| Stop or pause a container (Docker) | Label `chaos.company/until` on the marker volume, which is created before the container is touched |
| Chaos Mesh faults | Nothing new: Chaos Mesh ends them by itself after `maxDuration` + 5 minutes |
| Kill a pod | Nothing stays behind |

- **For the code:** an optional interface next to `plugins.Injector`, `Expirer`: a plugin accepts the end time before it injects, and removes every fault past its end time when asked. The runner still imports no adapter.
- **Rollback without the undo data** (an injection that timed out) finds the toxic by the start of its name, because the end is not known then.

### 13.3 The watchdog

- `chaosctl watchdog`: one per place where agents work, with the same configuration file. It gets the Toxiproxy address and the Docker socket, and **no** server address, token or database.
- Every 15 s it asks each plugin to remove the faults past their end time. Each kind of fault has a loop of its own, so a Docker that hangs doesn't keep it from cleaning up on Toxiproxy.
- It decides from the target alone and needs no memory between two looks, so restarting it is harmless.
- It watches each platform (Docker, Toxiproxy) on which `chaosctl.yaml` allows a fault in an environment that would stay by itself. The others need no watchdog.
- If a removal fails, it goes on with the other faults, logs the reason and tries again at the next look.
- `GET /healthz` answers 200 only if every kind of fault had a look without an error within the last minute. Docker shows the container as unhealthy otherwise.

### 13.4 Edge cases

| Case | What happens |
|---|---|
| The agent comes back before the end time | It recovers the run as today. The watchdog has nothing to do |
| The agent comes back after the watchdog cleaned up | It finds nothing left, and closes the run as `Inconclusive`, never `Passed`. The target is free again |
| Watchdog and agent undo at the same moment | Harmless: undoing twice changes nothing |
| Another run already holds the same container | Only the old marker is removed. The container belongs to the newer run |
| The container was removed meanwhile | Only the marker is removed: there is nothing to start |
| Several faults, and one can't be removed | The others are removed. That one is tried again every 15 s, and the watchdog is unhealthy until it works |
| Rollback failed, run needs attention | The watchdog goes on trying after the end time. The run still waits for **Retry rollback**, which then finds nothing left |
| A fault without an end time (made by an older version) | Not touched, only logged: nobody knows if it is still wanted |
| Clocks of two computers differ | Up to a minute is covered. More could end a fault early: the run is then `Inconclusive` ("fault lost"), as for any fault undone by someone else |
| **Stop everything** while the only agent is gone | The fault stays until its end time. The watchdog can't know about it |
| The watchdog is down too | The fault stays until an agent or the watchdog is back. Docker restarts it after a crash |

### 13.5 What people see

- **Testers:** nothing new during a normal run. If the agent is gone, the run waits for an agent as today; the [tester guide](tester-guide.md) explains that the fault itself ends at the latest 2 to 3 minutes after its planned end.
- **Administrators:** a line in the watchdog's log for each fault removed: run ID, target, and how late it was. The same as a message, if Microsoft Teams is set up ([§21.1](#211-messages-in-microsoft-teams)).

### 13.6 Not included

The watchdog's own page or status in the app; a shorter time limit for Chaos Mesh faults; running it in a cluster, where it would find nothing to do ([§23.1](#231-the-deployment-in-a-cluster)).

### 13.7 How it is proven

- **Unit tests** on the test clock, with fakes: each row of §13.4, and that a fault before its end time is never touched.
- **End to end:**
  - every agent killed during a slow connection (S25): still there before the end time, gone after it;
  - agents, server and database killed during a paused container (S26);
  - the agent back afterwards: the run is closed as `Inconclusive` and the target is free;
  - `chaosctl run` killed twice, with a stopped container and a cut connection, and only the watchdog left (22);
  - a normal run with the watchdog present is not disturbed.
- Every case with its result: [scenarios §19](scenarios.md#19-the-watchdog).

## 14. Kill switch

```mermaid
sequenceDiagram
  actor U as Any signed-in user
  actor AD as Admin
  participant S as Server
  participant DB
  participant AG as Agents

  U->>S: POST /api/killswitch {reason}
  S->>DB: one transaction: switch ON (who, when, why),<br/>waiting runs → Cancelled, active runs → abort requested
  S-->>U: 202
  AG->>S: next heartbeat (≤ 10s)
  S-->>AG: abort "kill switch pressed by U: reason"
  AG->>AG: roll back
  AG->>S: report Inconclusive
  Note over S: new runs and dry runs → 423
  AD->>S: DELETE /api/killswitch
  alt a run is still rolling back
    S-->>AD: 409
  else nothing is running
    S-->>AD: 200
  end
```

Edge cases:
- The agent can't reach the server → it rolls back by itself after 40 s (§13).
- Pressed twice → the first person and reason stay.
- A run queued at the same moment → the switch is checked again inside the queueing transaction.
- Rolling back is never blocked: recovery and **Retry rollback** work while the switch is on.
- `chaosctl run` on the same storage refuses to start as well (`KILL_SWITCH_ACTIVE`). A CLI run already in progress is **not** stopped: it needs Ctrl+C.
- Reset needs the **admin** role and is written to the audit log.
- A message goes to Microsoft Teams, if it is set up ([§21.1](#211-messages-in-microsoft-teams)).

## 15. Load generation edge cases

> **Built:** a fault under extra traffic (A), as described here, and finding how much traffic a service can take (B), in [§15.9](#159-how-much-traffic-it-can-take). The lab profiles ([§32.8](#328-phase-3-lab-k6-and-chaos-mesh)) are still started by hand.

### 15.1 Why, and what a tester gets

The demo services get a steady 30 requests per second. Many problems only show under a rush: a slow `payments` that nobody notices at 30 requests per second can fill up `orders` at 100. A tester should be able to add that traffic to any experiment, without k6 knowledge or a command line.

| | |
|---|---|
| **Goals** | Add traffic to an experiment in the app and in `chaosctl`. The same verdicts as today. No traffic left behind, whatever dies. An administrator sets the traffic limit of each environment in the app |
| **Not included** | Finding the limit, which came later ([§15.9](#159-how-much-traffic-it-can-take)); own k6 scripts, requests other than `GET`, sign-in to the target, traffic from several machines |
| **Would make it a failure** | Traffic to an address nobody allowed; a `Passed` although the traffic never arrived; an aborted run whose traffic goes on |

```
Traffic   (•) Only the normal traffic   ( ) Add more
          Send to            [ gateway ▾ ]
          Pattern            [ Spike ▾ ]
          Requests/second    [ 50  ]
          At the peak        [ 100 ]   for [ 30s ]
```

### 15.2 Who runs k6

| Way | Good | Bad |
|---|---|---|
| **1. The agent runs k6 as its own process (chosen 2026-12-23)** | No new permissions. One version for Docker and Kubernetes. If the agent's container dies, the traffic dies with it | k6 shares CPU and memory with the agent |
| 2. A container or Kubernetes Job per run (the earlier plan) | Can grow over several machines | The cluster agent needs the right to create Jobs; two versions; traffic goes on when the agent dies, until its time limit |
| 3. A separate traffic service, always on | The agent stays small | A new service to protect and look after; uses memory when idle |

The k6 program is copied from the official image into the agent's image. It is a single file that needs nothing else. Measured on 2026-12-23 with the agent's restrictions (no root, read-only, no capabilities):

| Traffic | CPU, share of one core | Memory | Stops within |
|---|---|---|---|
| 100 requests/s to the gateway | 12 % | 117 MB | 1.6 s |
| 125 requests/s to a service that needs 4.5 s per answer | 14 % | 141 MB | 1.5 s |
| 500 requests/s to a small test server | 27 % | 458 MB | not measured |
| 1,000 requests/s to the same server | 62 % | 855 MB | not measured |
| 2,000 requests/s to the same server | 78 % | 1.7 GB | not measured |

k6 sent the full rate each time. At 2,000 requests/s 18 % of the requests failed; whether k6, Docker's network or the small test server caused that was not examined. So **one agent is good for about 1,000 requests per second, with 1 GB of memory free for it**.

The runner only knows a port, `plugins.LoadGenerator` (start, read the numbers, stop). k6 is its first adapter, in `internal/plugins/load/k6`. Way 2 can be added behind the same port: see [scaling decisions](scaling-decisions.md#1-traffic-from-more-than-one-machine).

```mermaid
flowchart LR
  subgraph agent["Agent container"]
    R["runner"] -- "LoadGenerator port" --> A["k6 adapter"]
    A -- "starts and stops" --> K["k6 process"]
    A -- "reads the numbers<br/>127.0.0.1 only" --> K
  end
  K -- "GET, no redirects" --> GW["address the administrator allowed"]
  GW --> S["the other services"]
  R -- "fault" --> S
  R -- "health checks" --> P["Prometheus"]
  P -- "scrape" --> GW & S
```

### 15.3 In the experiment

```yaml
spec:
  load:
    type: k6
    params:
      target: gateway     # a name from the environment's list, never an address
      pattern: spike      # steady | ramp | spike
      rate: 50            # requests per second
      peak: 100           # ramp and spike only
      peakFor: 30s        # spike only
```

| Pattern | Before the fault | While the fault is in place | During the recovery |
|---|---|---|---|
| Steady | `rate` | `rate` | `rate` |
| Ramp up | `rate` | grows evenly from `rate` to `peak` | `peak` |
| Spike | `rate` | `rate`, and `peak` for `peakFor`, starting after a third of the time | `rate` |

`peak` must be higher than `rate`, and `peakFor` at most two thirds of `duration`, so the spike ends before the fault does.

A rush has to meet the fault, but how long the health checks before it take is not known in advance. So the runner starts the part above `rate` as a **second k6 process** at the moment the fault is in place.

### 15.4 The order of a run

```mermaid
flowchart TD
  A["Health checks, normal traffic"] -- unhealthy --> S1["Skipped"]
  A --> B["Start k6 with rate"]
  B --> C{"Rate reached within 40 s?"}
  C -- no --> E1["Error: k6 could not send this traffic"]
  C -- yes --> D["Hold for 30 s, health checks again"]
  D -- unhealthy --> S2["Skipped: not healthy under this traffic,<br/>even without a fault"]
  D --> F["Inject the fault, then start the peak part"]
  F --> G["Observe"]
  G --> H["Roll back"]
  H --> I["Wait for recovery, traffic still on"]
  I --> J["Stop k6"] --> V["Verdict"]
  E1 & S1 & S2 --> N["Nothing injected, k6 stopped"]
```

- **30 s hold:** the ready-made checks look back 30 seconds. Checking earlier would judge the time before the traffic. An own query that looks back further still sees some of that time.
- The run keeps writing its record while it warms up, so nobody takes it for dead.
- **40 s to reach the rate:** k6 grows to it during the first 10 s, then has 30 s left.
- A **dry run** sends nothing. It shows the target, the pattern and the highest rate.

### 15.5 When something goes wrong

| What happens | What the run does | Result |
|---|---|---|
| k6 is missing or doesn't start | Nothing injected | `Error` |
| k6 stops by itself during the fault | Roll back at once | `Inconclusive`, unless a check had already failed while the traffic was on |
| k6 stops by itself during the recovery | Finish the recovery | `Inconclusive`: it was not measured under the traffic |
| k6 sent more than 1 % less than asked | Go on | `Passed` becomes `Inconclusive`. `Failed` stays: the service failed under even less traffic |
| An abort rule fires | End the peak part, roll back, keep `rate` for the recovery | `Failed` |
| Someone aborts, "Stop everything", or the server is lost for 40 s | **Stop all traffic first**, then roll back | As today |
| The agent's container dies | The traffic dies with it. The next agent rolls the fault back | As today |
| `chaosctl` is killed outside a container | The traffic dies with it, on Linux and Windows. On other systems k6 goes on until its time limit | `chaosctl cleanup`, as today |

**A slow service must not look like a weak k6.** k6 needs one worker per waiting request and gives up on a request after 5 s, so it starts with a little more than five workers per request per second. It then only sends too little when it runs out of CPU itself.

**Stopping the traffic must not look like an outage.** Killing k6 cuts off the requests that still wait for an answer. The gateway counted them as errors: up to 90 in 10 seconds, enough to skip the next run as "unhealthy". k6 has no way to stop sending and still take the answers. So the agent freezes the process, which sends nothing from that moment while its connections stay open, and kills it 5 seconds later. A run ends those 5 seconds later; a rollback doesn't wait for them. Windows can't freeze a process, so there k6 is killed at once.

**After a rush, k6 has to stay.** It ends when nothing is left to send, even if the last part of its plan has time left. A second task in the script, which only waits, keeps it running.

**Every k6 process has a time limit of its own:** the longest time the run can need, plus five minutes.

### 15.6 Limits and safety

```yaml
environments:
  mesh:
    load:
      startLimit: 125       # requests per second, until an administrator sets another limit in the app
      hardLimit: 1000       # the most the app accepts
      targets:
        - { name: gateway, url: "http://gateway:8080/work" }
```

**Three numbers, three people:**

| Number | Who sets it | Where |
|---|---|---|
| Requests per second of an experiment, and its peak | Tester (engineer role) | The experiment form, up to the limit |
| **Limit** of the environment | Administrator | The app, page **Traffic limits**. Works for the next run, without a restart |
| Hard limit | Whoever installs the agent | The settings file. Protects the servers from a typing mistake or a stolen administrator account |

```
Traffic limits
Environment   Limit (requests/second)   Hard limit   Last change
mesh          [ 125  ]  Save            1000         -
cluster       [ 125  ]  Save            1000         sara, 24 Dec, was 100
```

- 0 switches extra traffic off in that environment.
- Every change is written to the audit log with the old and the new value. Two administrators can't overwrite each other unnoticed: the second one is asked to reload.
- A waiting run is checked again when it starts, so a lowered limit counts for it. A run that has started keeps its rate; "Stop everything" ends it.
- The agent checks the hard limit in its own file, so not even the server can go past it.
- `chaosctl run` without the server uses `startLimit`.
- The addresses stay in the settings file: whoever could add one in the app could aim the traffic at any server. (A way to do it safely is designed, not built: [§22.1](#221-services-added-in-the-app).)
- For real servers, give the environment its own numbers. Raise the limit in steps, and only with the agreement of whoever runs those servers.
- **No `load` in an environment means no extra traffic there.** The server and the agent both check the name and the limit; the app only offers what is allowed.
- The app gets the names and the limit, never the addresses.
- k6 doesn't follow redirects, so an allowed address can't send the traffic elsewhere.
- The script is part of `chaosctl`. Nobody can upload one.
- k6 gets only its own settings, never the agent's token or the database password.
- k6 names the address in its warnings about failed requests. They are left out of the reason a tester sees.
- k6's anonymous usage reports and its automatic download of extensions are switched off.
- 125 is what the Docker services took without errors, on top of their normal 30. The cluster took more: 60, 125, 200 and 300 requests per second through the gateway's port, 15 s each, all without an error and with the same 94 ms on average (2026-12-23). Its limit was not reached. It starts with 125 too, so an experiment works in both environments.
- The limit is per run. Both demo environments allow one run at a time, so it is also the limit of the environment ([scaling decision 3](scaling-decisions.md#3-several-runs-at-once-in-one-environment)).

### 15.7 What the tester sees

- **Live view:** traffic asked for and really sent, share of failed requests and average response time, next to the health checks.
- **Report:** the same numbers for the whole run. They are information: the verdict still comes from the health checks.

### 15.8 What changes where

| Part | Change |
|---|---|
| `internal/experiment` | `load` is accepted and checked. A fault stays required, except for the pattern `steps` ([§15.9](#159-how-much-traffic-it-can-take)) |
| `internal/plugins`, `internal/plugins/load/k6` | The port and the k6 adapter with its built-in script |
| `internal/runner` | The order in §15.4 and the results in §15.5 |
| `internal/safety` | `load` per environment; the limit in force, checked at admission |
| `internal/api`, web app | Names and limit per environment; the Traffic section; the page Traffic limits (administrators only); the numbers in the live view and the report |
| `Dockerfile` | The k6 program, about 66 MB |
| `examples/kubernetes/mesh/edge.yaml` | The gateway gets a port on the cluster's Docker network, as Prometheus has, because the agent runs outside the cluster |
| `internal/storage` | The limit per environment with a version, in `ControlStore`: the next SQL Server migration, the memory store and the conformance suite |

**Tests:** unit tests with a fake traffic generator for every row of §15.5. End to end, on the Docker services and on the cluster: each pattern measured at the gateway, `payments` slow under a rush, too much traffic refused, an unknown target refused, a limit changed in the app that counts for the next run, a limit above the hard limit refused, a tester who can't change it, k6 killed during a run, abort and agent killed with the traffic gone within seconds. The runner changes, so all three suites run. What was built and how it is proven: [review 26](review/26-extra-traffic.md).

### 15.9 How much traffic it can take

> **Built** 2026-12-23. How to use it: [guide for testers](tester-guide.md#find-the-traffic-limit). What was built and how it is proven: [review 27](review/27-traffic-limit.md).

**What a tester gets.** Pick an address, press Start, and read: "holds 125 extra requests per second, breaks at 150: too many errors". Nothing is broken on purpose; only the traffic grows.

| | |
|---|---|
| **Goals** | A number a tester can repeat and compare. The service is overloaded once, and only briefly. An honest answer when the limit was not found |
| **Not included** | Searching while a fault is active, narrowing down automatically, comparing runs in the app, traffic from several machines |
| **Would make it a failure** | A number that is too high, or one that shows the limit of k6 instead of the service; traffic that goes on after the break |

#### How it searches

| Way | Good | Bad |
|---|---|---|
| **1. Steps, stop at the first one that breaks (chosen)** | Easy to read and to repeat. One overload | Only as exact as the step |
| 2. Steps, then values in between | More exact | Much longer, several overloads |
| 3. Grow without a pause | Fastest | Reads too high: the checks look back 30 s |

For a more exact number, run it again with smaller steps near the break.

```yaml
spec:
  environment: mesh
  load:
    type: k6
    params:
      target: gateway
      pattern: steps
      rate: 25          # the first step, requests per second
      step: 25          # added each time
      peak: 200         # the last step
      stepFor: 60s      # how long each step lasts
      goal: 100         # optional: it must hold at least this much
  steadyState: [ ... ]  # what "holds" means, as in every experiment
  abortWhen: [ ... ]    # optional: stop at once when it gets much worse
```

- No `fault`, `target` or `blastRadius`: they are refused with this pattern. The other patterns still need a fault.
- `duration` is calculated: number of steps × `stepFor`. The example takes 8 minutes. The guardrail `maxDuration` (10 minutes) counts for it.
- 2 to 20 steps. `peak` and `goal` must each be one of the steps.
- `stepFor` is at least 40 s, because the first 30 s of a step don't count (below). A check's `for` must be shorter than the part that counts.

#### One step

| Part | What happens |
|---|---|
| First 5 s | The traffic rises to the new rate |
| Until 30 s | **Settling.** The ready-made checks look back 30 s, so they still see the step before. Values are shown but don't decide. Abort rules already count |
| 30 s to the end | **Counts.** A check out of its limits, for as long as its `for` says, breaks the step |

- A check that goes bad just before a step ends still belongs to that step, even if its `for` runs out in the next one. After the last step the traffic stays on until such a check has decided.
- 30 s of settling fits the ready-made checks. An own query that looks back further still sees part of the step before, and the form says so.
- More checks give a better answer: with one for `gateway` and one for `orders`, the report shows which one gave way first.

```mermaid
flowchart TD
  A["Health checks, normal traffic"] -- unhealthy --> S["Skipped, no traffic sent"]
  A -- healthy --> B["Start k6 at the first step"]
  B --> C["Settle 30 s, then the checks count"]
  C -- "all within limits" --> D{"Last step?"}
  D -- no --> E["Next step"] --> C
  D -- yes --> G["Not reached: at least this much"]
  C -- "a check or abort rule breaks" --> H["Breaks here. Held: the step before"]
  C -- "k6 can't send enough" --> K["Stop: the service was not the limit"]
  G & H & K --> T["Stop all traffic"]
  T --> V["Wait for recovery, without extra traffic"]
  V --> R["Result"]
```

#### The result

| What happened | Status, no goal | Status, with a goal | The number |
|---|---|---|---|
| A step broke | `Measured` | `Passed` if the goal's step held, `Failed` if that step or a lower one broke, `Inconclusive` if it was not fully measured | Highest step that held, and the one that broke with its reason |
| The first step broke | `Measured` | `Failed` | "Less than 25" |
| No step broke | `Measured` | `Passed`, or `Inconclusive` if the goal's step and all above it were not fully measured | "At least 200, limit not reached" |
| k6 sent more than 1 % too little, nothing broke | `Inconclusive` | `Passed` if the goal's step held, else `Inconclusive` | "At least 100; k6 could not send more" |
| k6 ended by itself, or the measurements were lost | `Inconclusive` | `Inconclusive` | What had held until then |
| Someone aborted, "Stop everything", the server was lost | `Inconclusive` | `Inconclusive` | What had held until then |
| The services did not recover in time | `Failed` | `Failed` | The number is still shown |

- **`Measured` is a new status, exit code 0.** Without a goal nothing was tested, so `Passed` would claim too much.
- **A step with a missing measurement doesn't count as held** by itself. If a higher step holds, it doesn't matter. If not, the report says that the step was not fully measured. The same goes for a step whose check was still out of its limits when the search ended.
- **A break counts even if k6 sent too little:** the service gave way under less than asked. The report shows what was really sent.
- The number is **extra** traffic. The demo services get their usual 30 requests per second on top, and the report says "extra".
- It is true for this computer at this moment. The report shows the date, the steps and the checks, so two runs can be compared fairly.

#### In the app

```
What do you want to test?   ( ) What happens when something breaks
                            (•) How much traffic it can take

Send to [ gateway ▾ ]   From [ 25 ]  in steps of [ 25 ]  up to [ 200 ]
Each step lasts [ 60s ]                8 steps, 8 minutes
Must hold at least [      ]  (optional)
```

The form refuses a last step above the limit in force. The live view and the report show the steps:

```
Holds 125 extra requests/s · breaks at 150

Extra/s   Sent    Failed   Average   Result
   25      25       0 %      95 ms   held
   ...
  125     125       0 %     110 ms   held
  150     149      31 %    2400 ms   broke: Error rate of gateway 0.24 (max 0.01)
```

These numbers are an example, not a measurement.

#### Safety

- The environment's limit and the hard limit ([§15.6](#156-limits-and-safety)) count for the last step, checked when saving, starting and claiming, and by the agent.
- A break ends the traffic at once. The bad state lasts at most the settling time plus the check's own time. The form suggests an abort rule, which also works while settling.
- A run without a fault has nothing to roll back. If the agent dies, its traffic dies with it, and the next agent closes the run.
- The lock is on the environment and the traffic target. The demo environments allow one run at a time, so no fault runs next to it there. Where `maxConcurrentRuns` is higher, a fault could spoil the number: [scaling decision 3](scaling-decisions.md#3-several-runs-at-once-in-one-environment).

#### What changes where

| Part | Change |
|---|---|
| `internal/experiment` | The pattern `steps` with `step`, `stepFor` and `goal`; a fault is optional only with it; the calculated `duration`. Saved experiments carry it, so a `duration` that matches is accepted |
| `internal/runner` | A separate path for runs without a fault, sharing the health check, the watching of traffic and the recovery. One k6 stream holds all steps. The status `Measured` |
| `internal/plugins/load/k6` | It can already send a plan with many stages. New: k6 is killed with the program that started it, or a climb would go on with nobody watching |
| `internal/safety`, `internal/control`, `internal/agent`, `internal/cli` | Accept a run without a fault: no injector, own lock key, empty fault name |
| `internal/storage` | Nothing: the fault name may be empty, and the steps are part of the stored result |
| `internal/report`, web app | The choice at the top of the form, the table of steps, the new status, the name "Traffic limit" where a list shows the fault |

#### How it is proven

- **Unit tests** with a fake traffic generator and fake measurements: every row of the result table, a check that goes bad at the edge of two steps, a missing measurement, the first and the last step.
- **End to end**, on the Docker services and the cluster. The real limit differs per computer, so these scenarios use a check that must break at a known step: "at most 90 requests per second arrive at the gateway".

| Scenario | Expected |
|---|---|
| Breaks at a known step, no goal | `Measured`, the right step, traffic gone, healthy again |
| The same with a goal below, and one above | `Passed`, `Failed` |
| Nothing breaks | `Measured`, "at least" |
| Last step above the limit | Refused, nothing sent |
| Abort, and agent killed during a step | Traffic gone within seconds, the run is closed |
| k6 killed during a step | `Inconclusive` |
| In a real browser | Form, live steps and report |
| `chaosctl run`, SQL Server storage | The same result from the command line |
| In the cluster | `Measured` through the gateway's port |

- **By hand:** one search with the real checks on the Docker services, with the limit raised for it. In the lab they held 125 and broke at 150 ([§32.8](#328-phase-3-lab-k6-and-chaos-mesh)), so the answer should be close to that.

The runner changes, so all three suites are touched: each gets its smoke run and the scenarios of this feature ([rule](../CLAUDE.md#shipping-gate)).

## 16. Environment changes during a run

A test environment is shared. While an experiment runs, somebody may deploy a new version, delete the namespace or empty a node. What is measured then doesn't come from the fault alone, so the run must not blame the service for it, and must not praise it either.

At every observation tick, and once more after the recovery, the run compares the target with how it was before the fault:

```mermaid
flowchart TD
  S["Before the fault: remember the pods of the target,<br/>the workloads behind them and how a new pod looks"] --> A
  A[Each observation tick] --> C{"Namespace or<br/>every workload deleted?"}
  C -- yes --> Y["Stop → Error: the target was deleted<br/>undo what still exists, don't wait for a recovery"]
  C -- no --> B{"New version, restart, or another<br/>version next to the old one?"}
  B -- yes --> X["Stop → Inconclusive:<br/>a deploy happened during the run"]
  B -- no --> D{"Scaled, or a pod removed<br/>that the run didn't choose?"}
  D -- yes --> Z["Write it into the report,<br/>go on: the health checks decide"]
  D -- no --> E["Is the fault still in place?<br/>Then measure"]
  Z --> E
```

| What changes | How the run notices it | Result |
|---|---|---|
| A new image, a changed setting, `kubectl rollout restart` | The pod template of the Deployment, StatefulSet, DaemonSet or ReplicaSet is another one. That is known before the first pod is replaced | `Inconclusive`, at the next tick |
| Another version is started next to the old one (canary, blue-green) | A pod of the target belongs to a workload that wasn't there before | `Inconclusive` |
| A rollout that began before the run goes on | Pods of the old version are still there at the start, and one of them goes. As long as none goes, nothing happens: a rollout can be stuck for days | `Inconclusive` |
| The same version is removed and installed again | The workload has another ID | `Inconclusive` |
| One of several workloads is deleted | It isn't found any more | `Inconclusive` |
| The namespace or all workloads are deleted | The same; a namespace counts from the moment its deletion starts | `Error` |
| Scaled up or down, also by an autoscaler | Another number of replicas. The pods that go because of it are not reported one by one | Note, the run goes on |
| A pod is evicted, for example because its node is emptied | A pod that the run did not choose goes away. "Evicted" if it is still shutting down at a tick, otherwise "removed by somebody else" | Note, the run goes on |
| The pod with the fault goes away | The check of the fault itself ([§27](#27-failure-matrix)) | `Inconclusive` |

- **A break before the change stays a break.** If a health check already failed while the fault was confirmed, the run is `Failed`, and the change is a note.
- **Why not the generation of the Deployment:** scaling raises it too, and scaling is no reason to stop.
- **Rights:** none that the tool didn't have ([rbac.yaml](../examples/kubernetes/rbac.yaml)). Without the right to read a workload, its deploys can't be noticed, and the run goes on as before.
- **A pipeline has to wait for its own rollout** (`kubectl rollout status`) before it starts an experiment. Otherwise its run ends without a verdict.
- **If the cluster doesn't answer,** the run warns once and goes on. The check of the fault decides what the measurements are worth.
- **A deleted namespace takes the agent's rights with it,** before Chaos Mesh has undone the fault there. The rollback then waits until the namespace is gone, which means that the fault is gone too, instead of asking a person for help. If the namespace stays and only the rights are missing, it is still `NeedsManualIntervention`. So it is if the namespace needs more than about 90 seconds to go, for example because its pods stop slowly; **Retry rollback** then ends the run properly.
- **Where:** pods in Kubernetes, for pod kill and the Chaos Mesh faults. Containers and Toxiproxy have the check of the fault itself. A search for the traffic limit ([§15.9](#159-how-much-traffic-it-can-take)) has no target whose pods it could watch.
- **The other way round,** a deploy that waits for a run, is optional and not built: [request flow 5.15](request-flows.md#515-deploy-pipeline-checks-the-target-lock).

## 17. Jenkins integration

A pipeline runs an experiment after it deployed a service to the test environment, and stops the release if the service doesn't tolerate the fault. The experiment is one that a tester made in the app. The server runs it, so Jenkins needs no access to the cluster and no database address.

```mermaid
flowchart LR
  subgraph J["Jenkins"]
    D["Deploy to test"] --> C["Chaos stage<br/>chaosctl run NAME --server"] --> G{"exit code"}
    G -- "0" --> P["Production"]
    G -- "1 · 4" --> X["Build fails"]
    G -- "2 · 3" --> U["Unstable: no verdict"]
  end
  C -->|"https, token of the pipeline"| S["Chaos server"]
  S -->|"live events, result"| C
  S --> A["Agent"] --> T["Services under test"]
```

```groovy
sh '''chaosctl run payment-latency --server "$CHAOS_SERVER" \
      --idempotency-key "$JOB_NAME:$BUILD_NUMBER:payment-latency" \
      --junit reports/chaos.xml --report reports/chaos.json'''
```

The complete stage is in [examples/jenkins/Jenkinsfile](../examples/jenkins/Jenkinsfile).

### 17.1 The account of a pipeline

An administrator adds an account with the role `pipeline` on the page **Users**, puts it into the team whose services it tests, and creates its token. The token is shown once and goes into Jenkins as a secret.

| Decision | Why | Not chosen |
|---|---|---|
| **A role of its own**, for machines only | Everything is forbidden to it, except a short list: find an experiment, start it, watch it, abort **its own** runs. It can't sign in, so there is no password that could leak | Tokens for people: a stolen one could do everything that person may |
| **Only saved experiments** | A stolen token can't make up a fault. What Jenkins may break is what people made and can see in the app | Send the file from the service's repository. It can be imported in the app once, or run in [local mode](#174-without-the-server) |
| **One token for each account, and it ends** after 90 days or a year | A new one replaces the old one at once. To take it away, disable the account | Tokens without an end |
| **Only its hash is stored**, like a session | Whoever reads the database can't use it | — |
| **No waiting for an approval** | A build would hang until somebody answers. If the service belongs to another team, the run is refused, and the message says which team | Ask the team at every build |
| **The last person who changed the experiment must be allowed to start it too** | Otherwise somebody from outside the team could make it harder, and the pipeline would start it for them. Schedules have the same rule ([§18](#18-schedules-and-random-experiments)) | — |

All other rules are the same as for a person: safety rules, opening hours, one run for each target, **Stop everything**.

### 17.2 What happens during a build

```mermaid
flowchart TD
  A["chaosctl run NAME --server"] --> B{"Server answers?"}
  B -- "no, after 3 tries" --> E3["exit 3: no verdict"]
  B -- "refused by a rule" --> E2["exit 2: skipped, with the reason"]
  B -- "yes" --> C["The run is in the queue.<br/>The same key gives the same run"]
  C --> D["Show its events live"]
  D --> F{"What happens?"}
  F -- "the run ends" --> R["Write the reports,<br/>exit with its code"]
  F -- "the build is stopped" --> G["Ask the server to abort,<br/>show the rollback"] --> R
  F -- "connection lost" --> H{"Back within 5 minutes?"}
  H -- "yes: go on where it stopped" --> D
  H -- "no" --> E3
```

- **The server owns the run, not Jenkins.** If the Jenkins agent is killed, the run ends as planned and its fault is undone.
- **A build that is stopped stops its run.** `chaosctl` asks the server for it at once. But Jenkins gives it only a few seconds (5 when we measured) and then ends it, while undoing the fault can take longer. So the last block of the stage calls `chaosctl abort` with the same key, which waits until the fault is undone. Don't leave that block out.
- **A restart of Jenkins loses the build, not the run.** The server ends the run as planned. Jenkins notices after some minutes that `chaosctl` is gone, and marks the build as unstable, so nothing goes to production.
- **A stage that Jenkins repeats doesn't break anything twice.** The key names the build, so the second call gets the first run and its result.
- **The run links to its build**, and the test result in Jenkins links to the run.

### 17.3 Results

| Result of the run | Exit code | Build | Why |
|---|---|---|---|
| `Passed`, `Measured` | 0 | Goes on | The service tolerates the fault |
| `Failed` | 1 | **Fails** | A weakness, found before production |
| `Inconclusive`, `Skipped`, `Rejected`, `Cancelled` | 2 | Unstable | No verdict: a rule, a closed time window, or somebody stopped it |
| `Error`, server not reachable, wrong token | 3 | Unstable | The tool has a problem, not the service |
| `NeedsManualIntervention` | 4 | **Fails** | A fault may still be active |

The sample stops before production in every case but the first.

### 17.4 Without the server

`chaosctl run FILE` still works in a pipeline, as in Phase 1. Then the pod of Jenkins is the runner. It needs access to the cluster and the shared SQL Server, and its `post` block runs `chaosctl cleanup`. The stage for it is [examples/jenkins/Jenkinsfile.local](../examples/jenkins/Jenkinsfile.local).

### 17.5 Proven in a real Jenkins

`E2E_SUITE=jenkins` starts a real Jenkins ([examples/jenkins/local](../examples/jenkins/local)) next to the packaged app and lets it run the committed [Jenkinsfile](../examples/jenkins/Jenkinsfile): J01–J05 in [scenarios §28](scenarios.md#28-pipelines).

| Differs from your Jenkins | Why |
|---|---|
| The stage runs in the container of Jenkins, not in a pod of its own | The plugin for pods needs a cluster. `chaosctl` comes from the same image |
| The experiment is chosen when a build starts | One job is enough to try every experiment |
| The two deploy stages only print a line | They are yours |

[job.groovy](../examples/jenkins/local/job.groovy) makes these changes when Jenkins starts. If the Jenkinsfile no longer has the lines that it replaces, Jenkins starts without the job, and its log says which line is missing. The token is a Jenkins credential, as in a real setup. The image and all 64 plugins are pinned.

## 18. Schedules and random experiments

A schedule starts saved experiments by itself: a health check of the same weakness every week, or a surprise that nobody prepared for. An engineer sets it on the page **Schedules**.

| What to set | Meaning |
|---|---|
| Experiments | One, or several. Of several, one is picked at random each time ("monkey mode") |
| Days | On each chosen day it starts once |
| Time | Exactly at a time, or at a **random moment** between two times of the day |
| Time zone | The time follows daylight saving time |
| On / Off | Off: nothing starts, the settings stay |

```mermaid
flowchart TD
  A["Every 10 s, on every server:<br/>which schedules are due?"] --> B{"Did this server get it?<br/>one update in the database"}
  B -- no --> Z["Another server does it"]
  B -- yes --> C{"More than 10 min late?"}
  C -- "yes, the server was off" --> N["Not started.<br/>Reason on the schedule,<br/>audit log, message"]
  C -- no --> D{"Its last run still going on?"}
  D -- yes --> N
  D -- no --> E{"Is the person who saved it<br/>still allowed to start?"}
  E -- no --> N
  E -- yes --> F["Pick one of its experiments"]
  F --> G{"The same checks as<br/>a start by hand (§7)"}
  G -- refused --> N
  G -- ok --> R["Run in the waiting line"]
  N & R --> X["Set the next time"]
```

| Decision | Why | Not chosen |
|---|---|---|
| Random means: one of the **saved experiments that somebody chose**, at a random moment | Every experiment has health checks and limits that a person thought about. The surprise is when, and which one | A random fault on a random service: without checks that fit, the result says nothing, and nobody agreed to it |
| Days and a time | Testers understand it without help | Cron expressions |
| The database decides which server starts it | It works with one server and with several, on Docker and in a cluster, like the messages ([§21.1](#211-messages-in-microsoft-teams)) | A leader election with a Kubernetes Lease |
| A due time can start one run at most, also if the server dies in between | The run carries the schedule and the time as its idempotency key ([§7](#7-admission-control)). A second try finds the run | — |
| It starts in the name of the person who saved the schedule last | Somebody answers for it. If the account is switched off or may only read, nothing starts | An account that belongs to nobody |
| A service of another team is refused | An approval is for one run, now ([§7.1](#71-teams-and-approvals)). A schedule would ask at a time when nobody expects it | Wait for an approval every week |
| No second try when it was refused, or when the server was off | A test that comes hours late surprises people | Catch up |
| Always the newest version of the experiment | Whoever improves an experiment expects the schedule to use it | Fix the version |
| Somebody outside the team that owns the service changed it after it was planned: refused | Else a schedule would be a way around the approval ([§7.1](#71-teams-and-approvals)): a member of the team plans a mild experiment, and somebody else makes it a hard one. Saving the schedule again means "I have seen it" | Trust every engineer |
| An experiment that a schedule uses can't be archived | Else the schedule would fail without anybody noticing | Drop it from the schedule |
| The random moment is not shown, only the time span | Else it is no surprise. The message shortly before tells everybody in time | Show it |

**Safety.** A scheduled run passes the same checks as any other run: safety rules, opening hours, **Stop everything**, one run per target. When a schedule is saved, its times are checked against the opening hours of that moment too. People get a message 10 minutes before a start, and when a planned start didn't happen.

## 19. Plugin design

The contract as it is in [plugin.go](../internal/plugins/plugin.go). An injector finds its own targets, so there is no separate resolver.

```mermaid
classDiagram
  class Injector {
    <<interface>>
    +Info() Info
    +ValidateParams(params) error
    +Resolve(ctx, target, params) []Target
    +Inject(ctx, runID, target, params) Undo
    +Rollback(ctx, runID, target, undo) error
    +Verify(ctx, runID, target, undo) error
    +Sweep(ctx, runID) []string
    +ManualSteps(runID, target, undo) string
  }
  class ActiveChecker {
    <<interface, optional>>
    +CheckActive(ctx, runID, target, undo) error
  }
  class Expirer {
    <<interface, optional>>
    +ExpireAt(time)
    +SweepExpired(ctx, now) removed, undated
  }
  class MetricSource {
    <<interface>>
    +Query(ctx, expr) float64
  }
  class Registry {
    +Get(faultType) Injector
    +All() []Injector
  }
  Registry o-- Injector
  Injector <|.. PodKill
  Injector <|.. ContainerStop
  Injector <|.. ToxiproxyLatency
  Injector <|.. ChaosMeshFault
  ActiveChecker <|.. ChaosMeshFault
  ActiveChecker <|.. ContainerStop
  ActiveChecker <|.. ToxiproxyLatency
  Expirer <|.. ContainerStop
  Expirer <|.. ToxiproxyLatency
  MetricSource <|.. Prometheus
```

Plugin contract (tested for every plugin):
- `Rollback` is **idempotent** and works from the saved `Undo` data alone, or without it (no in-memory state).
- Everything `Inject` leaves behind carries the run ID, so `Sweep` finds it by run ID alone, and never touches another run's fault.
- `Info().Params` documents the parameters for `chaosctl plugins` and `/api/plugins`; `ValidateParams` enforces them.
- `Verify` separates three answers: our fault is still active (`ErrStillFaulty`), the platform can't be asked (`ErrPlatformUnavailable`), and "not recovered yet" (anything else).

**Extra traffic** has an interface of its own, `LoadGenerator`, with k6 as its only adapter ([§15.2](#152-who-runs-k6)).

**Planned plugin:** scale to 0. Messages to people are no plugin: they have a port of their own ([§21.1](#211-messages-in-microsoft-teams)).

## 20. Queue abstraction

The queue is part of the `storage.ControlStore` port, next to accounts, saved experiments, run events, the kill switch and the audit log. A provider that can't offer it (files) doesn't implement the port, and `serve` refuses to start on it.

```mermaid
classDiagram
  class Store {
    <<interface>>
    SaveRun, LoadRun, ListRuns, FindRunByKey
    SaveReport, LoadReport
    TryLock, TakeOverLock, ReleaseLock
    Now
  }
  class ControlStore {
    <<interface>>
    Enqueue, Claim, Renew, Finish
    RequestAbort, RequestRecovery, Reap
    SaveRunFenced, AppendEvents, Events
    ActivateKillSwitch, ResetKillSwitch
    users, sessions, experiments, agents, audit
  }
  Store <|-- ControlStore
  Store <|.. file
  ControlStore <|.. sqlserver
  ControlStore <|.. memory
```

`memory` is for unit tests only and is not registered as a provider. Both control stores pass the same conformance suite (`storagetest.RunControl`), which includes 20 agents claiming one run at once with exactly one winner.

| Option | Claim mechanism | When |
|---|---|---|
| **SQL Server** (built) | One transaction per claim, serialised per environment, so the concurrency limit holds too | Default, no new infrastructure |
| PostgreSQL | `SELECT ... FOR UPDATE SKIP LOCKED` | If Postgres becomes the main store |
| RabbitMQ | Durable queue per environment, manual ack | Many clusters or high volume |

Even with a message broker, **run state and leases stay in the database**: the queue would only deliver "there is work".

## 21. UI (Angular)

> **Built so far:** the pages of the first table. A page of targets has no phase yet.

The app is a client like any other: it has no rights and no data of its own. Everything goes through `/api`, and the server checks every rule again. Its container serves the files and forwards `/api`, so the browser knows one address and no cross-site setup is needed. In a cluster this container becomes the web pod.

```mermaid
flowchart LR
  B["Browser"] -->|"one address"| N["web container<br/>nginx, not root, read-only"]
  N -->|"files of the app"| B
  N -->|"/api, live events unbuffered"| S["server container"]
  AG["Agents"] -->|"/agent, directly"| S
  N -.-x|"/agent: 404"| S
```

Building an experiment:

```mermaid
flowchart TD
  A["New experiment"] --> B["GET /api/plugins · environments · check-templates"]
  B --> C["Form: fields of the fault come from its parameters<br/>(type, options, limits, default)"]
  C --> D["Dry run: POST /api/experiments/dry-run"]
  D --> E{"Good?<br/>targets found, checks have values"}
  E -- no --> C
  E -- yes --> F["Save → new version"]
  F --> G["Start → live view of the run"]
```

| Page | Purpose |
|---|---|
| Sign in, change password | Accounts of the app ([§26](#26-auth--security)) |
| Dashboard | What runs or waits, recent results, whether an agent is connected |
| Experiments | Search, copy, archive, import and export YAML |
| Experiment editor | Fault, target, limits, health checks (ready-made or an own query), early stops; dry run, save, start; older versions |
| Run | State, time left, each check against its limit as a chart, timeline, verdict; abort |
| Results | Every run that has ended, also old ones: find it by experiment, result, environment, person or day; download ([§21.2](#212-results-and-audit-log)) |
| Audit log | Who did what, and when ([§21.2](#212-results-and-audit-log)) |
| Schedules | Experiments that start by themselves: when, which one, and what happened last time ([§18](#18-schedules-and-random-experiments)) |
| Needs attention | Runs whose fault may still be active, with undo steps and **Retry rollback** |
| Approvals | Runs that wait for a team; approve or decline. The menu shows how many wait for you ([§7.1](#71-teams-and-approvals)) |
| Users (admin) | Add, change role, disable, new password |
| Teams (admin) | Teams, their members, and the services they own |
| Traffic limits (admin) | The most extra traffic per environment ([§15.6](#156-limits-and-safety)) |
| Safety rules (admin) | Longest run, most targets, faults and opening hours per environment, never looser than the settings file ([§7.3](#73-safety-rules-in-the-app)) |

**Stop everything** is on every page. While it is on, a red banner says who pressed it and why.

| Later page | Purpose |
|---|---|
| Targets | Opted-in services per env |

Decisions:

- **The form of a fault is built from the plugin.** `Info().Params` carries type, options, limits and default, so a new plugin appears in the app without a change to it. `ValidateParams` on the server stays the only judge; a test keeps the two in line ([wiring_test.go](../internal/wiring/wiring_test.go)).
- **Buttons a role can't use are hidden**, but only the server enforces the role.
- **Nothing depends on the browser.** A run lives on the server. The live view reads the events again from the last one it has. Only the tab on screen holds a live connection, because a browser allows six per address.
- **Work is not lost.** Leaving with unsaved changes asks first. If someone else saved first, both versions stay (`409` → open the newest, or save mine as a copy). If the session ends, the changes are back after the same person signs in again in that tab.
- **A lost answer doesn't start a run twice:** the next try sends the same `Idempotency-Key`.
- **Status is a sign and a word**, never colour alone. The pages work with the keyboard and on a phone.
- **Always light**, also when the desktop is set to dark: the lists of Angular Material can't be read in a dark browser. A dark mode would need its own colours for them.
- **Strict content policy:** scripts only from the own address, no inline scripts, no framing.

**Not in the UI, on purpose:** new plugin code, Kubernetes RBAC and cluster credentials (Helm / GitOps).

### 21.1 Messages in Microsoft Teams

Nobody looks at the app all day. A message says when somebody has to do something, or should know something. It is off until an address is set.

| Message | When | Goes to |
|---|---|---|
| **Approval needed** | A run waits for a team ([§7.1](#71-teams-and-approvals)) | The channel of that team, else the common channel |
| **Needs attention** | A run ended and its fault may still be active (exit code 4) | The common channel |
| **Weakness found** | A run ended `Failed` | The common channel |
| **Everything was stopped** | Somebody pressed **Stop everything** | The common channel |
| **Starts soon** | A schedule starts an experiment within 10 minutes ([§18](#18-schedules-and-random-experiments)) | The common channel |
| **Did not start** | A schedule should have started one and could not. Nobody was there to see it | The common channel |
| **Forgotten fault removed** | The watchdog removed a fault ([§13](#13-dead-man-switch)) | The common channel, sent by the watchdog itself |

Everything else stays in the app: a message for every run would soon be ignored.

```mermaid
flowchart LR
  subgraph S["Server, every 5 s"]
    L["Look at the runs of the last hour,<br/>the kill switch and the schedules"] --> K{"Is this message<br/>already sent, or taken<br/>by another server?"}
    K -- yes --> N["Nothing"]
    K -- no --> P["Take it for 1 minute"] --> T["Send"]
    T -- accepted --> D["Mark as sent"]
    T -- failed --> R["Log it; after 1 minute<br/>any server tries again"]
  end
  DB[("Database<br/>runs · messages")] --- L
  D --> DB
  T -->|"HTTPS"| W["Teams workflow<br/>of the channel"]
  WD["Watchdog"] -->|"HTTPS, 3 tries"| W
```

**The server looks at what is stored, instead of sending at the moment something happens.** A run can end in many ways: its agent reports, the queue gives up, a team declines. Looking at the result covers all of them in one place. A message also survives a restart of the server, and a slow Teams never holds back a request, a run or a rollback.

| Way considered | Why not |
|---|---|
| Send inside the request that changes something | Teams would slow it down, and a message is lost when the server stops at that moment |
| Store each message together with the change | Every write of every provider would need to know about messages |
| **Look at the runs, remember what was sent** | Chosen. One small table, two methods |

```mermaid
sequenceDiagram
  participant S1 as Server 1
  participant DB as Database
  participant S2 as Server 2
  participant T as Teams
  S1->>DB: take "run r1, approval, team Shop" for 1 minute
  DB-->>S1: yours
  S2->>DB: take the same
  DB-->>S2: no
  S1->>T: card
  T-->>S1: 202 accepted
  S1->>DB: sent
```

**Edge cases**

| Case | What happens |
|---|---|
| Teams can't be reached, or refuses | Logged. The next try is a minute later, for up to an hour after the event. The app shows everything anyway |
| The server stops between sending and "sent" | The message comes twice. Better than never |
| Two servers | Only one of them can take a message |
| Messages are switched on later | Only events of the last hour are sent, no flood of old ones |
| The run is approved within seconds | No message: nobody has to act any more |
| Another rollback of the same run fails too | A new message |
| Two teams are asked | One message for each |
| Somebody names an experiment `[click](http://bad.example)` | It stays plain text: names and reasons are sent as text that Teams doesn't interpret |
| Very long reason | Cut after 500 characters. Teams accepts at most 28 KB |
| Many messages at once | One after another, at most 3 a second. Teams slows down senders above 4 |

**The address is a secret.** Whoever has it can post into the channel. The settings file only names the environment variable that holds it, and no log or error message contains it. An empty variable means no messages; the server says so when it starts.

```yaml
notify:
  msteams:
    webhookEnv: CHAOS_MSTEAMS_WEBHOOK        # the common channel
    teams:
      Shop: CHAOS_MSTEAMS_WEBHOOK_SHOP       # optional: a team with its own channel
```

`chaosctl notify test` sends a test message, so nobody has to wait for a real problem to find out that the address is wrong.

**Workflows, not connectors.** Microsoft switched off the older "Incoming Webhook" connectors in May 2026. The address comes from a workflow in Teams (template "Send webhook alerts to a channel"), which accepts an [Adaptive Card](https://learn.microsoft.com/en-us/microsoftteams/platform/webhooks-and-connectors/how-to/add-incoming-webhook).

**A port of its own.** The rules know `notify.Sender` only. Slack or e-mail would be another package behind it, chosen in `internal/wiring`.

**Not included:** answering an approval inside Teams (the app must know who answers), messages to one person, and a message when runs are allowed again.

### 21.2 Results and audit log

Two questions about the past: "What did we find last month?" and "Who did that?" Both pages are for everyone who is signed in, because auditors and managers are viewers ([permissions](request-flows.md#3-identity--permissions)).

| Page | Filter | One row |
|---|---|---|
| **Results** | Part of the experiment's name, result, environment, who started it, from and to (days) | Experiment, result, fault, environment, who, when |
| **Audit log** | Who, what, a part of what it was about, from and to (days) | When, who, what, about, details |

```mermaid
flowchart LR
  F["Filter<br/>part of the page's address"] --> Q["GET, 50 rows, newest first"]
  Q --> L["List"]
  L -->|"Show older:<br/>before = last row"| Q
  F --> X["Download: 500 rows a call,<br/>at most 10,000"]
  X --> C["CSV file for Excel,<br/>made in the browser"]
```

Decisions:

- **The filter is in the address.** "Back" and a link in a chat show the same list.
- **"Older than this row", not "page 3".** New runs arrive all the time. With page numbers, rows would move to the next page while somebody reads.
- **The browser makes the file**, from the same calls as the list. So there is no second way to the data that needs its own rules. If one call fails, there is no file: half a file looks like a whole one.
- **A cell can't be a formula.** Excel runs a cell that begins with `=`, `+`, `-` or `@`, and any engineer can name an experiment that way. Such a cell gets a `'` in front.
- **Days are those of the reader's clock.** The server gets exact times.
- **The log is only written by the server**, together with the change it describes. No call changes or deletes an entry. It holds names, never passwords or tokens.
- **Every line about a run or an experiment names the experiment.** People remember its name, not the ID of a run, so one search shows its whole story.
- **Words, not codes:** the page says "Started an experiment", not `run.start`. A test compares the actions in the code with the words of the app.

| Way considered | Why not |
|---|---|
| Load everything and filter in the browser | Slow after a few months, and it loads the database |
| A reporting tool on top of the database | One more program to run and to protect, for two lists |
| **Filter in the database, small pages** | Chosen. One index for the results, and the log is read by its own number |

## 22. Configuration layers

> **Built so far:** one `chaosctl.yaml` with the global guardrails and the environments, and the experiment itself. The opt-in is a label on the target, or the environment's proxy list. A service can have an owner, set in the app ([§7.1](#71-teams-and-approvals)). An environment can have time windows ([§7.2](#72-time-windows)). An administrator can make an environment stricter in the app ([§7.3](#73-safety-rules-in-the-app)); addresses and clusters stay in the file; adding services there is designed ([§22.1](#221-services-added-in-the-app)). A team can have a Teams channel of its own ([§21.1](#211-messages-in-microsoft-teams)). Thresholds per team, and a stored effective config, are **not built**. The server and each agent read their own copy of the file, and both must allow a run.

```mermaid
flowchart TB
  G["Global guardrails<br/>max blast radius · max duration<br/>max targets · allowed faults"]
  E["Environment<br/>Prometheus URL · allowed kube contexts · proxies<br/>allowed faults (fewer than the global list) · services to pick<br/>concurrency limit · time windows · ready-made checks"]
  AP["Set in the app, per environment<br/>stricter limits · fewer faults · hours<br/>most extra traffic"]
  O["Team / service<br/>owner, whose approval is needed<br/>Teams channel of the team"]
  T["Team / service<br/>default thresholds"]
  X["Experiment<br/>target · fault · params · checks · abort rules"]
  G --> E --> AP --> O --> X
  E -.-> T -.-> X
  classDef planned stroke-dasharray:5 5
  class T planned
```

- Lower layers may only be **stricter** (e.g. experiment can't set duration above env max).
- Effective config is computed and **stored on the run** (what was actually applied, for audit).

### 22.1 Services added in the app

> **Designed on 2026-12-24, not built.** It waits for a decision: [progress](progress.md#waiting-for-your-decision).

**Why.** With real services instead of the 10 demo services, every new service means that somebody edits the settings file and restarts the server and the agents. Testers can already aim at any pods with **Other pods, by namespace and labels**, but they must know the labels, and extra traffic to an address that isn't in the file isn't possible at all.

**Goal.** An administrator adds a service on a page: its pods, its name in Prometheus, and its URL. Testers then pick it by name. No file, no restart.

**What must not happen.** A typing mistake or a stolen administrator account reaches a system that its owner didn't agree to, or that whoever runs the cluster didn't allow.

```
Services                                    Environment [ test ▾ ]   [ Add a service ]

Name       Pods                    Extra traffic              From            Changed
orders     shop · app=orders       http://orders.shop:8080/   the app         sara, 24 Dec   Edit  Remove
payments   shop · app=payments     -                          settings file

Add a service
  Namespace           [ shop ▾ ]
  Found there         (•) orders     3 copies, all healthy
                      ( ) invoices   1 copy, so it can't be killed
  Name                [ orders ]
  Labels              [ app ] = [ orders ]
  Name in Prometheus  [ orders ]
  URL for traffic     [ http://orders.shop:8080/ ]     optional
                                                                   [ Check ]  [ Save ]
  ✅ The owner opted in: namespace shop
  ✅ 3 pods, all healthy, and something replaces a killed one
  ✅ Error rate: 0.002     ✅ Requests per second: 14
  ❌ The URL answers with 404: is the path right?
```

#### Who decides what

Being on the list is no permission, today and with this page. It only gives a name to some pods.

```mermaid
flowchart TB
  D["DevOps, in the Helm values<br/>namespaces that the agent may touch<br/>other hosts that may get traffic<br/>address of Prometheus · hard limit"]
  O["Owner of the service<br/>opt-in label on the namespace"]
  A["Administrator, in the app: NEW<br/>name · labels · name in Prometheus · URL"]
  T["Tester, in the app<br/>picks the service by name"]
  R{"The agent checks<br/>each run itself"}
  D --> R
  O --> R
  A --> T --> R
  R -->|"all of them agree"| G["The run starts"]
  R -->|"one doesn't"| N["Rejected, with the reason"]
  classDef planned stroke-dasharray:5 5
  class A planned
```

| Part of a service | Rule | Checked by |
|---|---|---|
| Name | Letters, digits, `_`, `.` and `-`, as today. Not a name that the settings file has: there the file decides | Server |
| Namespace and labels | At least one label. Kubernetes gives the agent rights only in `agent.namespaces`, and the namespace needs the opt-in, as today | Agent, Kubernetes |
| Name in Prometheus | The same characters as a name, so that it can't change a query. It replaces `$service` in the ready-made checks. Empty: the service isn't offered there | Server |
| URL | `http` or `https`, no user name, no redirects, and one of these two hosts:<br/>**1.** a service in a namespace **that opted in**: `NAME.NAMESPACE`, also with `.svc` or the full name;<br/>**2.** a host, with its port, that the settings file lists under the new setting `load.hosts` | Server: the form of it. Agent: everything, for each run, with its own file |

**The agent always looks up the full name.** It turns `orders.shop` into `orders.shop.svc.cluster.local.`, with the dot at the end. With the short name, a service that doesn't exist would be looked up on the internet, where `.shop` is a real ending, and somebody else's website would get the traffic. The request itself names the host without that last dot, because some gateways refuse it. This is the first thing to try out in step 1.

`load.hosts` is for an address outside of those namespaces, for example the common gateway:

```yaml
load:
  startLimit: 50
  hardLimit: 200
  hosts: ["gateway.edge.svc.cluster.local:8080"]   # new, optional
                                                   # `targets` is mandatory today, and becomes optional
```

An environment without `load` still allows no extra traffic at all.

#### How a run uses it

```mermaid
sequenceDiagram
  actor A as Administrator
  participant S as Chaos server
  participant DB as SQL Server
  participant G as Agent
  actor T as Tester
  A->>S: save the service "orders"
  S->>S: check name, labels and the form of the URL
  S->>DB: next version of it, and a line in the audit log
  T->>S: start an experiment on "orders"
  S->>DB: settings file + rules + services = what counts now
  S-->>T: waiting for its turn
  G->>S: any work for me?
  S-->>G: this run, and the services of the app
  G->>G: add them to its own file, where a name exists in both the file counts
  G->>G: opted in? host allowed? below the hard limit?
  G->>S: Rejected with the reason, or the run begins
```

The labels are part of the experiment already, so a pod fault needs nothing new. The agent needs the list for three things: the URL, the other side of a cut connection (`otherService`), and the namespaces to search when a lost run is cleaned up.

#### Finding and checking a service

The server never touches a cluster, and nobody can call an agent. So the page asks a question, and an agent of that environment answers it. It asks for questions every 2 seconds, as it does for runs.

```mermaid
sequenceDiagram
  actor A as Administrator
  participant S as Chaos server
  participant G as Agent
  participant K as Kubernetes API
  participant P as Prometheus
  A->>S: what runs in "shop"?
  G->>S: any question for me?
  S-->>G: list "shop"
  G->>K: pods, and the workload behind each one
  G->>S: name, labels, copies, ports
  S-->>A: a list to choose from
  A->>S: check "orders"
  S-->>G: check "orders"
  G->>K: opted in? pods? how many healthy?
  G->>P: every ready-made check, once
  G->>G: if the host is allowed: one GET to the URL
  G->>S: one answer for each line
  S-->>A: ✅ or ❌, and what to do
```

- **No new rights in the cluster.** Listing pods and reading the workload behind them is what the pod kill does today. The agent can't read Kubernetes `Service` objects, so the page fills in a URL from the name and port of the workload, and the administrator corrects it if needed.
- **No list of all namespaces** for the same reason. The chart tells the agent the names in `agent.namespaces`, and the page offers those. Without the chart, the administrator types it. The agent sends them only to a server that asks for them, as with `cluster`: an older server refuses a field that it doesn't know.
- **Nothing is broken**, so a question needs no turn in the waiting line, no lock and no opening hours. The only thing that a service notices is one request to its URL.
- **No answer within 30 seconds:** the page says that no agent answered, and saving still works.
- **A failed check doesn't prevent saving.** The service may be deployed tomorrow. A run checks everything again.

#### Two steps

| Step | What it brings | Without the next step |
|---|---|---|
| **1. The page** | Add, change and remove services by typing the values; testers pick them; the rules for the URL | Useful by itself. Whether the values are right shows in a dry run |
| **2. Find and check** | The list of what runs in a namespace, and the button **Check** | |

#### What changes in the code

| Part | Change |
|---|---|
| `internal/storage` | Three calls in `ControlStore`: read all, save with a version, remove. Conformance tests for every provider. In step 2 also questions: ask, take, answer |
| SQL Server | One new migration with the table `services`: environment, name, version, namespace, labels, name in Prometheus, URL, who and when. In step 2 another one with `lookups`, whose rows are removed after a day |
| `internal/safety` | `InForce` adds the services to the config, next to the rules. Starting a run, schedules and `chaosctl run` on the same database use it already. The check of the host |
| `internal/control` | These read the settings file directly today and must use `InForce` too: the check when an experiment is saved (`CheckDocument`, `Plugins`), who must approve (`Approvers`), and the list of services on the page **Teams** (`Services`, `SetOwner`) |
| `internal/agentproto`, `internal/agent` | An assignment carries the services, also for undoing a lost run. In step 2: take a question, answer it |
| `internal/api` | `GET /api/services`, `PUT` and `DELETE /api/environments/{name}/services/{service}`, all for administrators. The lists for the form (`environments`, `checkTemplates`) include the services of the app. Everybody else gets the names as today, never a URL |
| `internal/cli` | `chaosctl cleanup` uses the services of the database too |
| Web app | The page **Services** next to **Traffic limits**. The form of an experiment needs no change: the services are in the lists it has |
| `internal/plugins/load/k6` | Look up one name and send another as the host of the request |
| Helm chart | `load.hosts` in the example, and the namespaces and the domain of the cluster as variables of the agent. No new right |
| Documents | When it is built: request flows, scenarios, the tester guide, the DevOps guide, and the sentences in [§7.3](#73-safety-rules-in-the-app) and [§15.6](#156-limits-and-safety) that say that addresses stay in the file |

**Update the server first, then the agents**, as always. An agent of an older version ignores the list. Pod faults still work there; traffic to a new service is refused, because the agent doesn't know the name.

#### Special cases

| Case | What happens |
|---|---|
| Two administrators change the same service | The second one is asked to reload, as with the traffic limits |
| The settings file gets a name that the app has too | The file counts. The page shows the entry of the app as "not used" |
| Its name is wrong | It can't be changed, because owners and saved experiments refer to it. Remove the service and add it again |
| Its labels are changed | Saved experiments keep their own labels, because a version of an experiment never changes. The page says so before saving, and the audit log has the old labels |
| Its labels also match pods of another service | Saved, with a warning that names the other one. Owners of both must approve, as today |
| It is removed, and experiments use it | Pod faults still work as "other pods"; if services of this environment have owners, an administrator must approve, as today for unknown pods. Extra traffic to it is refused at the start, and a schedule says why it started nothing |
| It is removed during a run | The run goes on and undoes its fault: its record knows the namespace |
| It has an owner ([§7.1](#71-teams-and-approvals)) and is removed, then added again | The team is still its owner. So nobody gets around an approval this way |
| The namespace didn't opt in | It can be saved. Every run is refused, as today |
| The agent has no rights there | **Check** says "forbidden", and which Helm value is missing |
| The agent runs outside of the cluster, as on one computer | It can't reach `NAME.NAMESPACE`. The address that works from there must be in `load.hosts`, for example `localhost:8080`. **Check** shows it |
| A network rule of the service blocks the agent | **Check** says that the URL doesn't answer. The owner allows the pods of the agent |
| The URL points to the chaos service itself, to `kube-system` or to an IP address | Refused: those namespaces have no opt-in, and an address must be listed in `load.hosts` |
| A `Service` of the type `ExternalName` points out of the cluster | Allowed: only somebody with rights in the opted-in namespace can create one |
| An environment with Docker, without a cluster | The page shows the services of the file and changes nothing. Containers and Toxiproxy stay in the file |

#### Decisions

| Decision | Why | Not chosen |
|---|---|---|
| Only administrators add services | A URL aims traffic at a system. Testers only pick | Everybody with the role `engineer` |
| The agent checks the host with its own file and the opt-in | A mistake on the server, or a stolen account, can't widen anything. The same rule as for the hard limit | The server alone decides |
| The owner's opt-in also counts for traffic | One yes of the owner for everything. No second list to maintain | A list of all allowed addresses in the file |
| The file and the app together | What exists goes on working, and DevOps can still set services that nobody changes in the app | Move everything into the database |
| Queries of the ready-made checks stay in the file | They depend on how your services name their numbers, and are written once by somebody who knows Prometheus. Testers have **Own query** | An editor for queries |

#### Ways to build it

| | How | Good | Bad |
|---|---|---|---|
| **A** | Leave it in the file | Nothing to build | A restart and somebody from DevOps for every service |
| **B** | A page where everything is typed (step 1) | Small. No restart | Labels and URL must be known, mistakes show late |
| **C, suggested** | B, then find and check in the cluster (steps 1 and 2) | Hard to get wrong | Questions to the agent are a new path |
| **D** | No list at all: offer everything in opted-in namespaces | Nothing to maintain | No URL and no name in Prometheus, and owners need names that don't change by themselves |

**Not included:** the address of Prometheus, clusters, namespaces of the agent, tokens, and the hard limit. They stay with DevOps. Also not included: a URL that needs a sign-in ([scaling decision 2](scaling-decisions.md#2-own-traffic-scripts)).

#### Questions to decide

| # | Question | Suggested | The other way |
|---|---|---|---|
| 1 | Does the opt-in of a namespace also allow extra traffic to its services? | **Yes**, in an environment whose file has `load`. Tell the owners: until now their yes only meant faults | Only the hosts in the file. Safer, but DevOps edits the file for every new URL |
| 2 | Who may add services? | **Administrators** | Also engineers. Then every tester can aim traffic at a new URL |
| 3 | One step or both? | **Step 1 first.** Step 2 when the first real cluster is connected: only there it shows how your services are labelled | Both at once |

#### How it will be proven

- **Unit tests:** every row of the special cases; hosts that must be refused, such as `orders.shop.evil.com`, `10.0.0.1`, a user name in the URL, and a namespace without the opt-in; file and app with the same name; an old agent with a new server.
- **Conformance tests** for the new calls, also with the login that may only read and write rows.
- **End to end, in the cluster:** a service that isn't in the file is added in the browser; a tester picks it, kills a pod and sends traffic to its URL; the same without the opt-in is refused; the agent is killed during such a run, and the other one undoes the fault.
- **By hand:** the tester guide and the DevOps guide, followed step by step.

## 23. Several clusters

> **Status:** built. One server, one web app and one database serve experiments in any number of clusters. Each further cluster gets only agents.

```mermaid
flowchart LR
  subgraph C1["Cluster staging: the whole tool"]
    I["Ingress, https"] --> W["web"] --> CP["server"]
    I -->|"/agent/ only"| CP
    A1["agent ×2"] --> CP
    A1 --> N1["opted-in namespaces"]
  end
  CP --> DB[("SQL Server")]
  subgraph C2["Cluster perf: agents only"]
    A2["agent ×2"] --> N2["opted-in namespaces"]
  end
  A2 -- "https, token of the environment perf" --> I
```

**An environment belongs to one cluster.** Testers choose the environment, and with it the cluster. A cluster may hold several environments, each with namespaces and agents of its own.

| Decision | Why |
|---|---|
| **Agents call the server, never the other way round** | The server needs no access to any cluster, and nothing has to be opened in the clusters under test |
| **The way in for outside agents is closed until you open it** (`ingress.agents.enabled`) | Then the Ingress also passes `/agent/` on to the server, and nothing else. Only the token of an environment gets an answer there. It is an Ingress object of its own, so you can allow the addresses of the other clusters only |
| **Only https between clusters** | The token and the results leave the cluster. The chart refuses `http` |
| **One block of settings for each environment, given to both installations** | The server checks every experiment against it, and the agent checks it again. Two copies would drift apart |
| **Runs of different environments don't wait for each other** | "One run at a time" counts for each environment ([§12](#12-runner-crash-leases--fencing)) |
| **Stop everything** stops all clusters | In an emergency nobody should have to choose |

### Is this the right cluster?

Inside a pod every cluster has the same address, so the agents of all clusters use the same name for theirs, `in-cluster`. The allow-list of clusters ([§7](#7-admission-control)) can't tell them apart. An agent that was installed with the token of another environment would do harm in two ways:

- It breaks services in the wrong cluster, and measures the other one.
- It takes over a run whose agent is lost, looks for the fault in its own cluster, finds none, and reports it as undone. The fault stays active in the other cluster.

So each environment names its cluster, by the ID of the namespace `kube-system`. Every cluster has that namespace, and it never gets another ID.

```mermaid
sequenceDiagram
  participant A as Agent
  participant S as Server
  participant K as Kubernetes API
  A->>S: register {name, version}
  S-->>A: environment perf, belongs to cluster 7c1e…
  Note over S: not shown as connected yet
  A->>K: ID of the namespace kube-system
  alt the same
    A->>S: register {…, cluster 7c1e…}
    S-->>A: connected, may ask for work
  else another one
    A->>A: stops, and says why in its log
  end
```

| Where it is checked | What it stops |
|---|---|
| The agent, when it starts | A wrong installation, before it can do anything |
| The agent, with every sign of life (10 seconds) | A server that names the cluster later than the agent started, for example during an update |
| The server, at every register and claim | An agent that doesn't check, for example an older version |
| The connection to the cluster, before it is used the first time | `chaosctl run` and `chaosctl cleanup` with a wrong context, on any computer |

The chart asks for the ID (`clusterId`) as soon as there is more than one environment, or only agents are installed. With one cluster it is optional.

### The connection between the clusters is lost

| How long | What happens |
|---|---|
| Less than 40 seconds | Nothing. The agent keeps the events and sends them later |
| Longer, during a run | The agent undoes its fault by itself and ends the run ([§12](#12-runner-crash-leases--fencing)). When the connection is back, an agent of the same cluster checks once more that nothing is left. The run ends `Inconclusive` |
| No run is active | The dashboard says that no agent is connected. New runs wait up to 30 minutes |

**Not included:** one experiment that breaks something in two clusters at once, and moving the server to another cluster by itself.

### 23.1 The deployment in a cluster

One Helm chart, [`deploy/helm/chaos`](../deploy/helm/chaos), installs the whole tool. The database stays outside: it holds the results and the accounts, and must outlive the cluster's pods.

```mermaid
flowchart LR
  U["Tester's browser"] -->|"https"| I["Ingress<br/>TLS ends here"]
  subgraph NS["Namespace chaos"]
    I --> W["web<br/>the app, forwards /api"]
    W --> S["server<br/>rules, queue, accounts"]
    A["agent ×2<br/>one works, one takes over"] -->|"asks for work"| S
  end
  S --> DB[("SQL Server<br/>outside the cluster")]
  S -->|"messages"| T["Microsoft Teams"]
  subgraph M["Namespace of the services, opted in"]
    P["pods"]
  end
  A -->|"its own account:<br/>only these namespaces"| K["Kubernetes API"] --> P
  A --> PR["Prometheus"]
```

| Decision | Why |
|---|---|
| **Web app and server in pods of their own** | Your decision of 2026-12-21. The web pod has no secret and can't reach the database |
| **Two agents** | If one is lost during a run, the other rolls back. That is the agents' normal way ([§12](#12-runner-crash-leases--fencing)) |
| **One server at first** | A restart loses nothing: runs, leases and sessions are in the database. More are possible with `server.replicas`; what to look at then is in the [scaling decisions](scaling-decisions.md#4-more-than-one-server) |
| **No watchdog** | It removes Toxiproxy and Docker faults. In a cluster only pod kill and Chaos Mesh are used: a killed pod comes back by itself, and Chaos Mesh ends its faults by itself |
| **The database is not in the chart** | A database in a pod without backups would be the wrong place for results. You give the address of an existing SQL Server. An administrator sets up its tables, and the server's login only reads and writes rows ([§33](#who-sets-up-the-tables)) |
| **Secrets are never values** | The chart names a Secret that you create. Values end up in Git and in Helm's history |

**What each pod may do**

| | web | server | agent |
|---|---|---|---|
| Secrets | none | database address, agent tokens, Teams address | its own agent token |
| Kubernetes account | none | none | reads namespaces; reads and evicts pods, and makes Chaos Mesh objects, **only in the namespaces you list** |
| Who can reach it | the Ingress | web and agents | nobody |

All of them run without root, without Linux capabilities, with a read-only file system. The rule "who can reach it" is a NetworkPolicy: it needs a cluster network that enforces them, as most do.

**The agent uses its pod's own account.** Kubernetes puts a short-lived token into the pod and renews it. The chart adds a small kubeconfig that points to it, so the allow-list of clusters ([§7](#7-admission-control)) works as everywhere: the only entry is `in-cluster`.

**What is safe during an update**

| You do | A run that is active |
|---|---|
| `helm upgrade` with a new server or web app | Goes on, and nobody gets an error: the new pod is ready first, and the old one still answers for 5 seconds after it was told to stop, because Kubernetes sends it requests for a moment longer |
| `helm upgrade` with a new agent, or a node is drained | The agent undoes the fault before it stops (up to 5 minutes), and the run ends without a verdict |
| `helm uninstall`, with the agents stopped first | The same as with a new agent. The database keeps everything |
| `helm uninstall` alone, or a namespace is taken off the list | The agent loses its rights at that moment and can't undo the fault. Chaos Mesh ends it by its time limit |
| A pod is killed hard | Another agent undoes the fault, at most about a minute later |

A changed setting restarts the pods that read it by itself.

## 24. Data model

**Built (SQL Server, migrations 1 to 8):** `users`, `sessions`, `experiments`, `experiment_versions`, `run_queue`, `run_events`, `kill_switch`, `agents`, `audit_log`, next to the Phase 1 tables `runs`, `run_items`, `run_reports` and `target_locks`, and the later `traffic_limits`, `teams`, `service_owners`, `notices` (which messages were sent), `environment_rules` (safety rules set in the app) and `schedules` (what starts by itself, its next time, and which server handles it). `run_queue` holds the lease (owner, token, `lease_until`) and the result; `runs` stays the rollback record. Versions of an experiment never change, and a run names the version it used. The diagram shows the tables that exist, with their main columns, and how their rows belong together (not every line is a foreign key); targets and metric samples are later phases.

```mermaid
erDiagram
  users ||--o{ sessions : "signs in"
  experiments ||--|{ experiment_versions : has
  experiment_versions ||--o{ run_queue : "started as"
  run_queue ||--o{ run_events : logs
  run_queue ||--o| runs : "rollback record"
  runs ||--o{ run_items : has
  run_queue ||--o| run_reports : "ends with"
  run_queue ||--o| target_locks : holds
  users ||--o{ audit_log : "acts in"
  teams |o--o{ users : "has members"
  teams ||--o{ service_owners : owns
  schedules ||--o{ run_queue : starts

  run_queue {
    bigint seq PK
    nvarchar run_id UK
    nvarchar kind "run or dryrun"
    nvarchar state "WaitingApproval, Pending, Running, Done…"
    nvarchar status "Passed, Failed…"
    nvarchar experiment_id
    int experiment_version
    nvarchar environment
    nvarchar idempotency_key UK
    bigint seed
    nvarchar requested_by
    nvarchar schedule_name "empty: started by hand"
    nvarchar owner "agent that holds the lease"
    bigint token "fencing token"
    datetime2 lease_until
    bit abort_requested
    nvarchar approvals "JSON: team, answer, who, why, when"
    datetime2 approved_at "the wait for a turn starts here"
  }
  schedules {
    nvarchar schedule_id PK
    int version
    nvarchar plan_json "experiments, days, times, time zone"
    nvarchar saved_by "runs start in this name"
    datetime2 next_at "empty: switched off"
    datetime2 claimed_until "a server is starting it"
    nvarchar last_run
    nvarchar last_note "why nothing started"
  }
  teams {
    nvarchar name PK
  }
  service_owners {
    nvarchar environment PK
    nvarchar service PK
    nvarchar team FK
  }
  runs {
    nvarchar run_id PK
    nvarchar status
    bit final
    datetime2 updated_at "heartbeat"
  }
  run_items {
    nvarchar run_id PK
    int seq PK
    nvarchar plugin
    nvarchar undo_json
    nvarchar state
    int attempts
  }
  target_locks {
    char key_hash PK
    nvarchar run_id
    datetime2 expires_at
  }
  agents {
    nvarchar name PK
    nvarchar environment
    datetime2 last_seen
  }
  kill_switch {
    int id PK "always one row"
    bit is_on
    nvarchar pressed_by
    nvarchar reason
  }
```

Target locks also have `expires_at` (= max run duration + rollback margin) so a lost run can't lock a service forever.

## 25. API

Errors are `application/problem+json` with a stable `code` and a `requestId` that is also in the server's log. "Role" is the least role that may call it. **P** marks what a pipeline may call too ([§17.1](#171-the-account-of-a-pipeline)): everything else is forbidden to it.

| Method | Path | Role | Purpose |
|---|---|---|---|
| POST | `/api/login`, `/api/logout` | — | Session cookie |
| GET | `/api/me` | viewer | Who am I |
| POST | `/api/me/password` | viewer | Change the own password; ends all own sessions |
| GET/POST | `/api/users` | admin | List, create |
| PATCH | `/api/users/{name}` | admin | Role, disable, new password |
| POST | `/api/users/{name}/token` | admin | New token for a pipeline, `{days}` 1 to 366; replaces the one before. The answer is the only time it is shown |
| GET | `/api/teams` | admin | Teams, their members, and every service with its owner |
| POST, DELETE | `/api/teams`, `/api/teams/{name}` | admin | Add; delete one without members and services (else 409) |
| PUT | `/api/users/{name}/team` | admin | Put an account into a team |
| PUT | `/api/owners` | admin | Give a service to a team; 409 if someone else changed it first |
| GET | `/api/plugins` | viewer | Faults, their parameter schemas, and whether they are allowed |
| GET | `/api/environments` | viewer | Environments with the limits that count now, connected agents (no addresses) |
| GET | `/api/rules` | admin | Safety rules per environment: those of the file, and what was made stricter in the app |
| PUT | `/api/environments/{name}/rules` | admin | Make them stricter; 422 if looser than the file, 409 if someone else changed them first |
| GET | `/api/check-templates?environment=` | viewer | Ready-made health checks with the query filled in per service |
| GET/POST | `/api/experiments` | viewer (P) / engineer | List; create from JSON, or import YAML |
| GET/PUT | `/api/experiments/{id}` | viewer / engineer | Read (`?version=`); save the next version, 409 if someone else did |
| POST | `/api/experiments/{id}/clone`, `/archive`, `/restore` | engineer | 409 `IN_USE` for the archive if a schedule uses the experiment |
| GET | `/api/experiments/{id}/export` | viewer | YAML that `chaosctl run` accepts |
| POST | `/api/experiments/dry-run` | engineer | 202 + a run of kind `dryrun`: real targets and values, nothing injected |
| POST | `/api/experiments/approvers` | engineer | Which teams a start of this document would ask |
| GET/POST | `/api/schedules` | viewer / engineer | List; create. 403, 409 or 422 if it could not start as planned |
| PUT/DELETE | `/api/schedules/{id}` | engineer | Change or switch on and off, 409 if someone else did; delete |
| GET | `/api/runs?state=` | viewer (P) | List, newest first; `state=approval` for those that wait for a team, `finished` for results. Filters: `name` (a part), `status`, `environment`, `by`, `from`, `to`, `before` (a run), `limit`. `key=` gives the run of one `Idempotency-Key`, whatever the other filters say |
| GET | `/api/audit` | viewer | Who did what, newest first. Filters: `user`, `action`, `about` (a part), `from`, `to`, `before` (an entry), `limit` |
| POST | `/api/runs/{id}/approval` | engineer | Approve, or decline with a reason |
| POST | `/api/runs` | engineer (P) | Start; `Idempotency-Key` header (409 if the key was used for something else); `buildUrl` links to a build |
| GET | `/api/runs/{id}`, `/{id}/report` | viewer (P) | State, queue position, manual undo steps; full report |
| GET | `/api/runs/{id}/events` | viewer (P) | Live events (SSE), resumes from `Last-Event-ID` |
| POST | `/api/runs/{id}/abort` | engineer (P) | 202. A pipeline only ends what it started |
| POST | `/api/runs/{id}/retry-rollback` | engineer | For `NeedsManualIntervention` |
| GET/POST | `/api/killswitch` | viewer | Read; activate (needs a reason) |
| DELETE | `/api/killswitch` | admin | Reset |
| POST | `/agent/register`, `/agent/claim` | agent token | |
| POST | `/agent/runs/{id}/heartbeat`, `/record`, `/events`, `/report` | agent token | Each carries the fencing token |
| GET | `/healthz`, `/readyz` | — | Process is up; database answers |

Later: `/api/runs/{id}/resolve`, `/api/targets`, `/api/locks`.

```mermaid
flowchart LR
  UI["Angular app"]
  SC["Scripts, chaosctl in a pipeline"]
  AG["Agents"]
  subgraph Catalog
    P["/api/plugins · environments · check-templates"]
  end
  subgraph Exp["Experiments"]
    EX["/api/experiments · dry-run · export"]
  end
  subgraph Runs
    RN["/api/runs · events · abort · retry-rollback"]
  end
  subgraph Safety
    KS["/api/killswitch"]
  end
  subgraph Agent["Agent protocol"]
    AP["/agent/register · claim · runs/{id}/*"]
  end
  UI --> Catalog & Exp & Runs & Safety
  SC --> Exp & Runs
  AG --> AP
```

Step-by-step behaviour, status codes and side effects of each call: [request-flows.md §5–§6](request-flows.md#5-request-flows).

## 26. Auth & security

The tool **can break services**, so:

- **Accounts** in the app, with a role: **viewer** (read), **engineer** (create and run), **admin** (users, teams, limits, kill-switch reset). **pipeline** is for a machine: a token instead of a password, and a short list of calls ([§17.1](#171-the-account-of-a-pipeline)). Anyone signed in can **activate** the kill switch. Company login comes later.
- **Teams:** an engineer of one team needs the approval of another to run something on its service ([§7.1](#71-teams-and-approvals)).
- Every permission: [request-flows.md §3](request-flows.md#3-identity--permissions).
- **Passwords:** bcrypt, 12 to 72 characters. After 5 failed sign-ins in a minute an account waits out that minute, right password or not. That lets someone who knows a name keep its owner out for as long as they keep trying; open sessions go on, and the service is internal.
- **Sessions:** 12 hours. The database has only the hash of the token. The cookie is `HttpOnly`, `SameSite=Strict`, and `Secure` whenever the public address is https.
- **Other sites can't write:** a changing request must come from the server's own address (`Origin`, `Sec-Fetch-Site`) and be JSON or YAML.
- **Encryption:** `serve` accepts a plain `http` public address only for localhost. Everywhere else TLS ends at the Ingress. Between the pods of the tool the traffic is plain http, inside the cluster's network.
- **First admin:** `chaosctl user add NAME --role admin` on the server. The password comes from the prompt or stdin, never from an argument.
- **Agent token:** at least 32 characters, from an environment variable, valid for one environment only.
- **The server never touches a target.** Only the agent has the Docker socket, which makes its holder root on that machine.
- Prometheus is queried only at the address in the config, so an experiment can't make the agent call another one.
- Every change is written to the audit log, which everybody who is signed in can read ([§21.2](#212-results-and-audit-log)).

```mermaid
flowchart LR
  U["Browser"] -->|"session cookie<br/>https, or localhost"| API["serve: same site → who → role → handler → audit"]
  API --> DB[("SQL Server<br/>password and token hashes")]
  AG["agent, next to the targets"] -->|"agent token<br/>one environment, outbound only"| API
  AG -->|"config address only"| PROM[(Prometheus)]
  AG -->|"Docker socket"| D["Docker"]
  AG -->|"opted-in proxies"| X["Toxiproxy"]
  AG -->|"labelled namespaces"| K["Kubernetes API"]
```

## 27. Failure matrix

The proof of each row is in the [scenario catalogue](scenarios.md).

```mermaid
flowchart LR
  subgraph Before["Before injection — nothing to undo"]
    B1["Prometheus down / empty query"] --> BE[Error]
    B2["Unhealthy already"] --> BS[Skipped]
    B3["Rules changed while queued"] --> BR[Rejected]
    B4["k6 can't start / reach its rate"] --> BE
    B5["Duplicate trigger"] --> BD[Same run returned]
    B6["Aborted or waited over 30 min"] --> BC[Cancelled]
  end
  subgraph During["During injection / observation — always roll back"]
    D1["Threshold breached"] --> DF[Failed]
    D2["Partial injection"] --> DE[Error]
    D3["Metrics lost · fault vanished<br/>user abort · kill switch"] --> DI[Inconclusive]
    D4["Server down for 40 s"] -- "the agent rolls back" --> DI
    D5["Agent down"] -- "another agent rolls back" --> DI
    D6["CLI killed"] -- "chaosctl cleanup" --> DI
    D7["Deploy during the run"] --> DI
    D10["Target deleted"] --> DE
    D9["k6 died or sent too little"] --> DI
    D8["The only agent down"] -- "the watchdog removes the fault" --> DI
  end
  subgraph After["Rollback itself fails"]
    A1["API errors after 5 tries"] --> NMI["NeedsManualIntervention<br/>fault may be active, target stays locked"]
  end
```

| Failure | Detected by | Result | Fault left active? |
|---|---|---|---|
| Prometheus down before start | Pre-check | `Error`, nothing injected | No |
| Prometheus down mid-run | Observation (N failures) | Abort → rollback | No |
| Query returns empty | Pre-check | `Error` (bad query / no traffic) | No |
| Threshold breached | Observation + `for:` | Abort → `Failed` | No |
| Partial injection | Injector error | Rollback applied ones → `Error` | No |
| Rollback API error | Rollback retries | Retry ×5 → `NeedsManualIntervention` | **Possibly** — humans paged |
| Platform unreachable while verifying recovery (Kubernetes API, Docker daemon, Toxiproxy) | `Verify` returns `ErrPlatformUnavailable` | `Inconclusive` (recovery unmeasured), not `Failed` | No (already rolled back) |
| Fault vanished mid-run (Toxiproxy restarted, container started by someone) | `CheckActive` at the start of every observation tick | Stop observing → rollback → `Inconclusive`. A break (hypothesis or abort rule) that began after the fault was last confirmed in place is not evidence → `Inconclusive` | No |
| Platform can't confirm the fault while an abort rule fires (Toxiproxy restarting) | `CheckActive` returns `ErrPlatformUnavailable` | `Inconclusive`, naming why the fault couldn't be confirmed, not `Failed` | No |
| `cleanup` of a NeedsManualIntervention run whose target is still faulty | `Verify` on each rolled-back item | Stays `NeedsManualIntervention` (exit 4), lock kept | **Yes** — humans paged |
| Typo in `cleanup --fault` (lost record) | Plugin registry | Refused, exit 3; nothing swept or saved | Until rerun correctly |
| One run record damaged (disk, hand edit) | `ListRuns` | Skipped with a warning; every other run, `runs` and `cleanup --all` still work | Only that run's, if any |
| `observation.interval` longer than the heartbeat allows | Validation | Refused (max 30s): a live run must never look dead to a retry or `cleanup` | — |
| Chaos Mesh doesn't answer during the rollback | The object is still there after 5 tries | `NeedsManualIntervention` with the steps; **Retry rollback** once it is back. The finalizer is never removed | **Until Chaos Mesh is back**, or until the pod is replaced |
| Chaos Mesh fault whose pod was replaced mid-run | The pod's UID, because Chaos Mesh goes on saying "injected" | `Inconclusive` | No: the fault went with the pod |
| Runner crash | Lease expiry (Reaper) | Another runner rolls back → `Inconclusive` | No |
| Zombie runner returns | Fencing token | Its writes rejected | No |
| Control plane / DB down | Agent heartbeat fails for 40 s | The agent rolls back by itself | No |
| Agent + control plane down | Watchdog, from the end time on the fault | Fault removed at most 2 to 3 minutes after its planned end; `Inconclusive` once an agent is back | No, unless the watchdog is down too |
| Kill switch | Heartbeat response | Abort all → rollback | No |
| Deploy during the run | The pod template of the workload, at every tick ([§16](#16-environment-changes-during-a-run)) | Abort → `Inconclusive` | No |
| Namespace or workload deleted | The same look | Abort → `Error`, no wait for the recovery | No: it goes with the target |
| The agent's rights go with the namespace | "Forbidden", and the namespace is being deleted | The rollback waits until the namespace is gone | No |
| Pod evicted, or scaled | The same look | A note in the report; the health checks decide | No |
| k6 is missing, or can't reach its rate | Before the injection | `Error`, nothing injected | No |
| Unhealthy under the extra traffic, without a fault | Second pre-check | `Skipped`, nothing injected | No |
| k6 dies, or sends more than 1 % less than asked | Read at every observation tick, and before the rollback | `Inconclusive`; a `Failed` stays | No |
| A build is stopped | SIGTERM to `chaosctl`; `post aborted` in case it was killed | The server aborts the run and undoes the fault | No |
| The Jenkins agent dies | — | The run goes on and ends as planned | No |
| The server is off while a build waits | `chaosctl` tries again for 5 minutes | It shows the rest, or exits 3: no verdict | No |
| Duplicate trigger | Idempotency key | Same run returned | — |
| Guardrails tightened while queued | Re-admission at claim | `Rejected` | — |
| The server is off at a planned time | Scheduler | Up to 10 minutes late it still starts, once. Later: skipped, no catch-up, and a message ([§18](#18-schedules-and-random-experiments)) | — |
| Two editors | Version check | 409, reload | — |

## 28. Scalability

> **Built so far:** one server and any number of agents, tested with two, in Docker and in a cluster behind an Ingress. Old runs are removed by hand, with `chaosctl prune` ([§33](#old-runs)). Several servers and the HPA come when somebody needs them. **What was kept simple on purpose, and when to change it: [scaling decisions](scaling-decisions.md).**

| Concern | Approach |
|---|---|
| API | Stateless replicas + HPA |
| Runs | More agents per cluster; DB-as-queue fine for hundreds of runs/day |
| Clusters | One agent set per cluster, pull model |
| Metrics load | Queries every 5s per active run; cap concurrent runs per env |
| DB growth | An administrator removes runs that ended long ago, with their events and reports ([§33](#old-runs)) |
| Real limit | Safety rules (locks, concurrency, blast radius) — by design, not compute |

```mermaid
flowchart LR
  LB["Ingress, web"] --> A1[server replica 1]
  LB -.-> A2[server replica 2..N]
  A1 & A2 --> DB[("DB: runs, events, queue")]
  subgraph S["environment staging"]
    G1[agent 1]
    G2[agent 2]
  end
  subgraph P["environment perf"]
    G3[agent 1]
    G4[agent 2]
  end
  G1 & G2 & G3 & G4 -- "claim by lease" --> A1
  HPA["HPA on the server"] -.-> A1
  ADM["administrator:<br/>chaosctl prune"] --> DB
  classDef planned stroke-dasharray:5 5
  class A2,HPA planned
```

## 29. Repository layout

```
chaos-service/
  cmd/chaosctl/                 # main: calls internal/cli
  internal/
    cli/                        # every command: run, validate, query, cleanup, runs, report, plugins, serve, agent, watchdog, user, notify
    experiment/                 # §5 model, strict parsing, validation
    safety/                     # §7 config, admission, guardrails, target lock and its takeover rule
    blast/                      # §8 target selection
    runner/                     # §6 state machine of one run
    rollback/                   # §11 record, retries, sweep
    recovery/                   # cleans up a run whose runner is gone (cleanup command and agent)
    report/                     # JSON, JUnit, summary
    plugins/                    # §19 interfaces and registry
      injector/{chaosmesh,docker,kubernetes,toxiproxy}/
      metrics/prometheus/
    wiring/                     # the only place that builds the adapters
    storage/                    # §33 ports: Store and ControlStore
      file/ sqlserver/ memory/  # providers (memory: unit tests only)
      storagetest/              # conformance suites every provider must pass
    control/                    # §12, §14, §20 server rules: queue, leases, kill switch, accounts
    api/                        # §25 HTTP API and live events
    agent/                      # §12 runs queued experiments next to their targets
    agentproto/                 # messages between agent and server
    watchdog/                   # §13 removes faults past their end time
    notify/                     # §21.1 port for messages to people
      msteams/                  # Microsoft Teams
  web/                          # §21 Angular app, its nginx image and its browser tests
  deploy/helm/chaos/            # §23.1 Helm chart: web app, server and agents in a cluster
  examples/
    mesh/                       # §32 10-service polyglot demo mesh, Prometheus, Toxiproxy
    server/                     # web app + server + agent + watchdog + SQL Server in Docker Compose
    storage/sqlserver/          # SQL Server for local tests
    experiments/                # sample experiments (mesh + Kubernetes)
    kubernetes/                 # kind demo, RBAC, Chaos Mesh lab, values for the chart
    load/k6/                    # k6 load profiles
    jenkins/                    # stage for a pipeline: through the server, and without one; local/: a Jenkins to try it
  test/e2e/                     # end-to-end suites: CLI (30 scenarios), server (37) and cluster (26 + 12 for the chart), several nodes (7), one cluster (5), a real Jenkins (5)
  scripts/                      # checks for the docs, access for the cluster agent
  docs/
```

Package dependencies (arrows = "imports"). The core knows only interfaces; the adapters are built in `wiring`, and the storage providers are chosen in `cli`:

```mermaid
flowchart TD
  CMD["cmd/chaosctl"] --> CLI["cli"]
  CLI --> API["api"] & AGENT["agent"] & CTRL["control"] & REC["recovery"] & RUN["runner"] & WIRE["wiring"] & PROV["storage/file<br/>storage/sqlserver"]
  API --> CTRL & PROTO["agentproto"]
  AGENT --> PROTO & REC & RUN & SAFE["safety"]
  CLI --> DOG["watchdog"] --> PLUG
  CTRL --> PROTO & SAFE & RUN & STORE["storage (ports)"] & NOTE["notify (port)"]
  REC --> RB["rollback"] & RUN
  RUN --> BLAST["blast"] & RB & PLUG["plugins (interfaces)"] & EXP["experiment"]
  SAFE --> STORE & PLUG & EXP
  STORE --> RB
  PROV --> STORE
  RB --> PLUG
  PLUG --> EXP
  WIRE --> INJ["injector/*"] & MET["metrics/prometheus"] & SAFE & TEAMS["notify/msteams"]
  TEAMS --> NOTE
  INJ & MET --> PLUG
```

The diagram leaves out imports that follow from others (for example `api` → `safety`).

## 30. Roadmap

Changed on 2026-12-22: testers get the tool first, so the web app moved from Phase 4 into Phase 2. Everything is tested locally, then deployed to a cluster (web app in one pod, service in another). Automation with Jenkins came last, before production.

| Phase | Deliverable |
|---|---|
| 1 | CLI `run` from YAML; pod kill, container stop, Toxiproxy; Prometheus checks; rollback; 10-service demo mesh and end-to-end suite (§32) |
| 2 | Server, queue, agents with leases and fencing, accounts, kill switch; then the Angular app; then approvals, team ownership, time windows, Teams messages and the cluster deployment (all built) |
| 3 | Chaos Mesh network, DNS and stress faults (built); watchdog + dead-man switch (built); k6 load + capacity mode (built) |
| 4 | Results and audit log, safety rules in the app, schedules and random experiments, several clusters (all built) |
| 5 | Pipelines such as Jenkins start experiments through the server: `chaosctl run --server`, accounts and tokens for them, a stage to copy (all built) |

```mermaid
flowchart LR
  P1["Phase 1 ✅<br/>CLI local mode<br/>demo mesh"]
  P2a["Phase 2 ✅<br/>server · queue · agents<br/>accounts · kill switch"]
  P2b["Phase 2 ✅<br/>Angular app"]
  P2c["Phase 2 ✅<br/>teams · approvals<br/>time windows · messages"]
  P2d["Phase 2 ✅<br/>cluster deployment"]
  P3["Phase 3 ✅<br/>Chaos Mesh · k6<br/>watchdog"]
  P4["Phase 4 ✅<br/>results · audit log<br/>safety rules · schedules<br/>several clusters"]
  P5["Phase 5 ✅<br/>pipelines through<br/>the server"]
  P1 --> P2a --> P2b --> P2c --> P2d --> P3 --> P4 --> P5
```

## 31. Open questions
- Prometheus URLs per environment (or another metrics backend)?
- The chart is ready and tried on the local cluster. For the real one: which cluster and namespace, host name and TLS certificate, which registry for the images, and which SQL Server?
- Can Chaos Mesh be installed in that cluster?
- Which testers get an account, with which role?
- Existing login (AD/LDAP) to reuse for the UI?
- Should deploy pipelines (Jenkins/ArgoCD) respect target locks?

## 32. Local demo mesh & end-to-end testing

Phase 1 is proven against a **realistic local system**, not a single toy app: ten microservices written in **four stacks (Go, .NET, Java, Node.js)**, in Docker Compose, calling each other along random paths, with Prometheus and Toxiproxy. An automated end-to-end suite runs `chaosctl` against it and checks that **every fault is always cleaned up**, whatever language the target service is written in.

The code-level walkthrough of how all of this works, with a diagram per step, is in [code-walkthrough.md](code-walkthrough.md).

### 32.1 The services

Every service implements one shared contract, [`examples/mesh/CONTRACT.md`](../examples/mesh/CONTRACT.md): the same endpoints, routing rules, metric names and labels. There are four implementations, one per stack, and each service's behaviour comes from environment variables, so the mesh is just configuration. chaosctl, the experiments and the PromQL queries don't know or care which stack sits behind a service.

| Stack | Image | Runtime, server, metrics library |
|---|---|---|
| Go | `svc-go` | Go 1.26, `net/http`, `client_golang` |
| .NET | `svc-dotnet` | .NET 10, ASP.NET Core (Kestrel), `prometheus-net` |
| Java | `svc-java` | Java 25, JDK `HttpServer` on virtual threads, `client_java` 1.x |
| Node.js | `svc-node` | Node 24, `node:http`, `prom-client` |

| Service | Stack | Replicas | Calls (`!` = critical, `?` = optional) | Opted in |
|---|---|---|---|---|
| gateway | Go | 1 | users!, catalog!, orders!, reviews? | ❌ (used to test opt-in rejection) |
| users | .NET | 1 | notifications? | ✅ |
| catalog | Node.js | **2** | pricing!, inventory!, reviews? | ✅ |
| pricing | Go | **2** | users?, inventory? | ✅ |
| inventory | Java | **2** | shipping? | ✅ |
| orders | .NET | **2** | payments!, inventory!, shipping!, notifications?, reviews? | ✅ |
| payments | Java | 1 | users!, notifications?, reviews? | ✅ |
| shipping | .NET | 1 | notifications? | ✅ |
| notifications | Go | 1 | — (leaf) | ✅ |
| reviews | Node.js | 1 | users? | ✅ |

Every stack calls each of the other three, and is called by them (all 12 cross-stack pairs carry traffic). Each stack also has a 2-replica service, so a container fault can be tested on every runtime.

Rules every service follows:
- **Random paths:** for each incoming request, a service calls each of its downstreams with probability `CALL_PROBABILITY` (default 0.7), so every request takes a different route through the mesh. The gateway picks one to three downstreams at random.
- **Hop limit:** the `X-Hops` header increases on every call; at `MAX_HOPS` (default 5) a service stops calling further, so cycles (e.g. `payments → users`, `reviews → users`) can't loop forever.
- **Critical vs optional:** if a critical call fails or times out (`UPSTREAM_TIMEOUT`, default 800ms), the service returns `503`. If an optional call fails, it uses a fallback and returns `200` (counted as `degraded`). This gives experiments both outcomes: tolerated faults (**Passed**) and real weaknesses (**Failed**).
- **Own work:** each request sleeps a random 5–30ms to look like real processing.
- **Every service-to-service call goes through Toxiproxy** (one proxy per service, named after it), so latency or an outage can be injected on any dependency.
- **Opt-in:** containers carry the label `chaos.company/enabled=true`, except gateway.

```mermaid
flowchart LR
  LG["loadgen (Go)<br/>30 RPS"] --> GW["gateway<br/>Go"]:::go
  GW -- "!" --> US["users<br/>.NET"]:::net
  GW -- "!" --> CA["catalog ×2<br/>Node.js"]:::node
  GW -- "!" --> OR["orders ×2<br/>.NET"]:::net
  GW -. "?" .-> RV["reviews<br/>Node.js"]:::node
  US -. "?" .-> NO["notifications<br/>Go"]:::go
  CA -- "!" --> PR["pricing ×2<br/>Go"]:::go
  CA -- "!" --> IN["inventory ×2<br/>Java"]:::java
  CA -. "?" .-> RV
  PR -. "?" .-> US
  PR -. "?" .-> IN
  IN -. "?" .-> SH["shipping<br/>.NET"]:::net
  OR -- "!" --> PA["payments<br/>Java"]:::java
  OR -- "!" --> IN
  OR -- "!" --> SH
  OR -. "?" .-> NO
  OR -. "?" .-> RV
  PA -- "!" --> US
  PA -. "?" .-> NO
  PA -. "?" .-> RV
  SH -. "?" .-> NO
  RV -. "?" .-> US
  classDef go fill:#d6f5f5,stroke:#00838f
  classDef net fill:#e8e0f8,stroke:#5e35b1
  classDef java fill:#fde9d9,stroke:#e65100
  classDef node fill:#e3f4dc,stroke:#2e7d32
```

Solid = critical, dotted = optional. Colour = stack. Every arrow actually passes through a Toxiproxy proxy:

```mermaid
flowchart LR
  A["orders"] -->|"http://toxiproxy:20006"| TP["Toxiproxy<br/>proxy 'payments'"]
  TP -->|"payments:8080<br/>(DNS → all replicas)"| B["payments"]
  CH["chaosctl"] -. "add / remove toxic<br/>:8474 API" .-> TP
```

### 32.2 What else runs in the compose stack

| Container | Purpose | Host port |
|---|---|---|
| `toxiproxy` | 9 proxies (one per called service), created at start from `toxiproxy.json`; logs errors only (§32.5) | 8474 (API) |
| `prometheus` | Scrapes every replica every 5s (DNS discovery for scaled services); also receives k6's metrics by remote write (§32.8) | 9090 |
| `loadgen` | Constant traffic into the gateway so metrics are never empty | — |
| `k6` (own project `chaos-load`, on demand) | Load profiles smoke, ramp, spike, soak, step against the gateway; joins the mesh network and exits when done (§32.8) | — |
| `gateway` | Entry point for manual testing | 8080 |

Metrics exposed by every service, in every stack (identical names, labels and histogram buckets):

| Metric | Labels | Used for |
|---|---|---|
| `demo_http_requests_total` | `service`, `code` | Error rate checks |
| `demo_http_request_duration_seconds` (histogram) | `service` | p99 latency checks |
| `demo_downstream_calls_total` | `service`, `downstream`, `outcome` (`ok`, `error`, `timeout`, `fallback`) | Prove fallbacks happened; the cross-stack call matrix |
| `demo_service_info` (gauge = 1) | `service`, `stack`, `runtime` | Prove which stack serves each service |

### 32.3 A request through the mesh

```mermaid
sequenceDiagram
  autonumber
  participant LG as loadgen
  participant GW as gateway
  participant TP as Toxiproxy
  participant OR as orders
  participant PA as payments
  participant NO as notifications

  LG->>GW: GET /work
  GW->>GW: pick random downstreams (e.g. orders, reviews)
  GW->>TP: orders (X-Hops: 1)
  TP->>OR: forward
  OR->>OR: each downstream with p=0.7
  OR->>TP: payments (X-Hops: 2)
  TP->>PA: forward
  alt payments slow (toxic: latency 2s)
    PA-->>OR: no reply within 1200ms
    OR-->>GW: 503 (payments is critical)
    GW-->>LG: 503 → error rate rises → abort rule fires
  else normal
    PA-->>OR: 200
    OR->>TP: notifications (optional, X-Hops: 3)
    alt notifications down
      OR->>OR: fallback, outcome=fallback
    end
    OR-->>GW: 200
    GW-->>LG: 200
  end
```

### 32.4 End-to-end suite

Lives in `test/e2e` (Go tests behind the `e2e` build tag) and runs with `go test -tags e2e ./test/e2e/...`. It builds the stack, runs each scenario with the real `chaosctl` binary (or the runner in-process where a signal is needed), and checks the result **and** that nothing was left behind.

```mermaid
flowchart TD
  A["docker compose up --build --wait<br/>(builds the Go, .NET, Java and Node.js images)"] --> B["All 17 containers running and healthy"]
  B --> C["Baseline: gateway error rate < 1 %"]
  C --> D{For each scenario}
  D --> E["Run chaosctl / runner"]
  E --> F["Assert: exit code, status, output"]
  F --> G["Assert invariants:<br/>• no toxic named chaos-* on any proxy<br/>• no Docker marker volume left<br/>• all 17 containers running and healthy<br/>• error rate back to baseline"]
  G --> D
  D -- done --> R["dated report in docs/reports"]
  R --> H["docker compose down -v<br/>(skipped with E2E_KEEP=1)"]
```

| # | Scenario | Experiment | Expected | Proves |
|---|---|---|---|---|
| 0 | Polyglot contract | none: reads Prometheus | 10 services on the expected stacks, 14 histogram buckets each, successful calls for all 12 cross-stack pairs | One contract, four stacks |
| 1 | Dry run | latency on payments, `--dry-run` | Exit 0, targets listed, **no toxic created** | §5.3 dry run never injects |
| 2 | Optional dependency slow | 1s latency on `reviews` (Node.js) | **Passed** (0): Go, Node.js, .NET and Java callers fall back, error rate stays low | Fallbacks work in every stack |
| 3 | Critical dependency slow | 2s latency on `payments` (Java) | **Failed** (1): the .NET `orders` times out → 503, abort rule fires, toxic removed | Abort + rollback |
| 4 | Stack matrix: Java | container stop, `inventory` 50%, `minHealthyRemaining: 1` | **Passed** (0): 1 of 2 stopped, restarted after | Blast radius + rollback on a JVM |
| 5 | Stack matrix: .NET | container stop, `orders` 50% | **Passed** (0): 1 of 2 stopped, restarted after | Same on .NET |
| 6 | Stack matrix: Node.js | container stop, `catalog` 50% | **Passed** (0): 1 of 2 stopped, restarted after | Same on Node.js |
| 7 | Stack matrix: Go, pause | container **pause**, `pricing` 50% | **Failed** (1): a frozen replica still accepts TCP, so callers time out; unpaused after | Pause ≠ stop; a real weakness is reported |
| 8 | Single replica, safe blast radius | container stop, `payments` 50%, `minHealthyRemaining: 1` | **Skipped** (2): nothing stopped | §8 edge case |
| 9 | Already unhealthy | 2s latency added to `pricing` by the test before the run | **Skipped** (2): pre-check fails, chaosctl adds nothing | Pre-check |
| 10 | Query returns no data | steady-state query on a metric that doesn't exist | **Error** (3): nothing injected | "Empty is never zero" |
| 11 | Not opted in | container stop on `gateway` | **Rejected** (2): nothing touched | Opt-in |
| 12 | Guardrail | duration above the configured maximum | **Rejected** (2) | Guardrails |
| 13 | Metrics lost mid-run | stop `prometheus` during observation | **Inconclusive** (2): abort, toxic removed | Blind = abort |
| 14 | Abort mid-run | cancel the run (Ctrl+C / Jenkins abort) during observation | **Inconclusive** (2): rollback done | Abort path |
| 15 | Crashed CLI | create toxic + rollback record, then kill the run; then `chaosctl cleanup --idempotency-key` | Toxic removed, record closed | §5.9 local-mode recovery |
| 16 | Jenkins retry | same `--idempotency-key` twice | 2nd call returns the 1st result, **no second injection** | Idempotency |
| 17 | Same target twice at once | start a run, then the same experiment again while it observes (with SQL Server: from another state dir, i.e. another "agent") | 2nd: **Rejected** `TARGET_BUSY` (2), nothing injected; 1st: **Passed** | Target lock, shared across agents with SQL Server |
| 18 | Killed run **and** lost record | stop 1 `inventory` replica, kill chaosctl, throw away the state dir; `cleanup --run-id ID --fault docker.container-stop` | A typo in `--fault` is refused (exit 3, mesh untouched); then the container is restarted from the Docker run marker alone; a second cleanup finds nothing | Docker sweep by run ID (§13) |
| 19 | Fault undone by someone else mid-run | stop 1 `inventory` replica; `docker start` it during observation | **Inconclusive** (2): the fault was lost, so the observation proves nothing; rollback and invariants clean | Lost-fault detection (§27) |
| 20, 21 | Extra traffic, and the search for the limit | traffic that is not allowed; k6 missing; steps up to 80 requests/s | **Rejected** (2), **Error** (3), **Measured** (0) | [§15](#15-load-generation-edge-cases) |
| 22 | Two killed runs, nobody cleans up | cut connections to `reviews` and stop 1 `inventory` replica, kill both chaosctl; only the watchdog runs | Both faults stay until their end time, then the watchdog removes them | The end time ([§13](#13-dead-man-switch)) |
| 23 | Outside the time window | an environment that opens in three days | **Rejected** (2); a dry run is allowed | Time windows |
| 24 | Critical dependency never answers | `toxiproxy.timeout` on `payments` | **Failed** (1): `orders` waits its 1.2 s for each call, then 503 | [§8.2](#82-disturbed-connections); the effect on the callers is measured during the fault, in 24–27 |
| 25 | Connections to an optional dependency cut | `toxiproxy.reset-peer` on `reviews` | **Passed** (0): every caller falls back at once | An error at once is not a slow answer |
| 26 | Critical dependency behind a narrow line | `toxiproxy.bandwidth` on `payments`, 1 KB/s | **Passed** (0): `orders` gets about 0.1 s slower | A fault that is felt and still held |
| 27 | Answers in small pieces | `toxiproxy.slicer` on `payments`, 20 bytes every 40 ms | **Failed** (1): `orders` is too slow, without one error | A check of the error rate alone would miss it |
| 28 | Old runs (SQL Server only) | three runs made 100 days older with SQL, one of them killed with its fault active; `runs` page by page, `prune` | The two that ended are gone with their reports. The killed one stays, is named, and `cleanup` still undoes its fault | [Old runs](#old-runs) |

The suite runs on either storage provider: `E2E_STORAGE=file` (default) or `E2E_STORAGE=sqlserver` with `CHAOSCTL_SQLSERVER_DSN` set. Every run writes a dated Markdown report to [docs/reports/](reports/): result, code revision, every chaosctl command with its verdict and, for a failed scenario, the end of its output.

**Invariant checked after every scenario:** whatever the result (including errors and aborts), the mesh ends with no chaos toxics, no Docker run markers, exactly the 17 mesh containers running and healthy, and error rate back to baseline. This is the "never leave a fault active" rule from §1, tested automatically.

**Server scenarios.** `E2E_SUITE=server` runs S01–S37 instead ([server_test.go](../test/e2e/server_test.go)): the packaged containers of [examples/server](../examples/server/docker-compose.yml), with two agents, a watchdog and a throwaway database, driven over HTTP against the mesh. S15 runs the browser tests of [web/e2e](../web/e2e/app.spec.ts) through the web container. They run on SQL Server only, because the server needs a shared queue. The same safety check runs after each.

**Cluster scenarios.** `E2E_SUITE=cluster` runs C01–C26 ([cluster_test.go](../test/e2e/cluster_test.go)): the same containers plus two agents of the kind cluster, against `payment-service` and `loadgen` (C01–C16, §32.9) and the 10 services (C17–C22, §32.10; with extra traffic C23 and C24, §15) there. C25 and C26 deploy and delete the target during a run (§16). Every scenario measures the effect on the pods themselves, from the kind node: response times, requests served, processor and memory used. After each one: no Chaos Mesh object in any namespace, no stress process, three fast pods, normal traffic, and the 10 services complete and without errors. The demo mesh must be stopped meanwhile; the suite refuses to start otherwise.

**Several nodes.** `E2E_SUITE=nodes` runs N01–N07 ([nodes_test.go](../test/e2e/nodes_test.go)) with `chaosctl` on a kind cluster of three nodes, which is made for the run and thrown away. N01 kills a pod of a DaemonSet: a new one must come up on the same node. N02 stops a node during the run, and the service has no other place for its copy: the run must end in `Failed`. N03 empties a node, N04 rolls out a new version and N05 deletes the namespace, all during a run (§16). In N06 a disruption budget protects every pod, and in N07 it lets fewer go than the run wants (§8.1). After each one, both nodes work and every copy of the three services is ready.

### 32.5 Lesson from the first live run: write error-rate queries for "zero errors"

The first smoke run on the mesh ended in `Error` at pre-check, correctly. `sum(rate(x{code=~"5.."}[30s])) / sum(rate(x[30s]))` returns **no data** when there have been no 5xx at all, because no 5xx series exists yet. chaosctl refuses to read that as 0 (§9), so the experiment author must say so explicitly:

```promql
(sum(rate(http_requests_total{code=~"5.."}[30s])) or vector(0))
  / sum(rate(http_requests_total[30s]))
```

The `or vector(0)` makes "no errors" read as 0. The denominator stays strict, so a service with **no traffic** still returns no data, and the run still stops with `Error` before injecting anything.

### 32.6 Lesson from the polyglot mesh: the test harness can be the bottleneck

Right after switching to four stacks, the mesh showed a steady **2.8 % gateway error rate and 1.3 s p99 with no fault injected**. The timeouts looked like a stack problem (callers timing out on the .NET `users` service), but measuring each hop said otherwise:

| Call (20 concurrent, 400 total) | p99 |
|---|---|
| Direct to any stack (Go, .NET, Java, Node.js) `/healthz` | < 65 ms |
| The same call through Toxiproxy | 133–386 ms |

Toxiproxy was at 100 % CPU, writing an info and a warn log line for **every** connection (~600/s, because the contract opens a new connection per call). Those extra 100–400 ms per hop added up over 3–4 hops and crossed the 800 ms timeouts: optional calls fell back, critical calls returned 503. With `LOG_LEVEL: error` on Toxiproxy, the baseline went to **0 errors and 0.5 s p99**.

The general rule for experiment authors: **measure the baseline before blaming the target.** chaosctl's pre-check does exactly that and would have Skipped every experiment on this mesh as "already unhealthy", which is the right answer.

The same "measure first" approach found a second harness problem. Stopping 1 of 2 replicas sometimes sent the error rate to 50–60 % for the whole fault, and the surviving replica served **nothing** until the stopped one came back. The cause is Toxiproxy itself: it dials the upstream synchronously inside its accept loop, with no timeout. A connection that resolves to the dead replica's IP in the instant it dies gets no answer. With the kernel default of 6 SYN retries that one dial hangs about 2 minutes (measured: still hanging after 60 s), and the whole proxy stalls behind it. Setting `net.ipv4.tcp_syn_retries: 1` in Toxiproxy's network namespace bounds the stall to ~3 s (measured: 3.1 s). Toxiproxy then moves on, and the next DNS answer only contains the live replica.

This is a property of the test harness (a single proxy in front of replicas), not of any stack, and not something chaosctl should work around. On Kubernetes, traffic goes through Service endpoints, which are removed before a pod gets SIGTERM.

With the fix, a replica stop shows at most a short blip (measured peaks over five runs: 0 %, 0.4 %, 0.8 %, 2 %, 6.3 %) instead of a sustained outage. The three replica-stop experiments therefore allow 10 % in their steady state (abort rule unchanged at 15 % for 15 s): one short blip passes, but a sustained outage still fails clearly.

### 32.7 Kubernetes on kind

The pod-kill adapter is proven on a real cluster with [examples/kubernetes](../examples/kubernetes): a one-node [kind](https://kind.sigs.k8s.io) cluster, `payment-service` (the mesh's Go service) with 3 replicas in an opted-in namespace, a load generator, and Prometheus published on `localhost:19090`.

```powershell
kind create cluster --name chaos --config examples/kubernetes/kind-config.yaml
kind load docker-image chaos-mesh/svc-go:latest chaosctl:dev --name chaos
kubectl --context kind-chaos apply -f examples/kubernetes/prometheus.yaml -f examples/kubernetes/demo.yaml -f examples/kubernetes/rbac.yaml
chaosctl run examples/kubernetes/experiments/payment-pod-kill.yaml --local --config examples/kubernetes/chaosctl.yaml --kube-context kind-chaos
```

| Check | Result |
|---|---|
| Kill 1 of 3 pods, error rate < 1 % | **Passed** (0): one pod deleted, the Deployment replaced it, recovery verified |
| Same experiment in namespace `default` (not labelled) | **Rejected** `TARGET_NOT_OPTED_IN` (2), nothing deleted |
| `--kube-context` not in the environment's allow-list | **Rejected** `ENV_NOT_ALLOWED` (2) at admission, before any cluster call |
| Run killed mid-run, kubeconfig's current context switched to a disallowed one, then `cleanup --all --force` | Clean: cleanup used the context **recorded in the run**, not the current one |
| The Jenkinsfile's shell script, in the `chaosctl` image, in a pod running `sleep infinity`, as a ServiceAccount with only [rbac.yaml](../examples/kubernetes/rbac.yaml)'s permissions | `validate` → `run` **Passed**, `reports/chaos.xml` and `chaos.json` written, `cleanup --idempotency-key` OK |

The minimum permissions are: `get` on namespaces (to read the opt-in label), and in each opted-in namespace `get, list` on pods, `create` on `pods/eviction` and `list` on disruption budgets ([§8.1](#81-disruption-budgets)). Nothing cluster-wide can be changed.

**Scripted since 2026-12-24.** `E2E_SUITE=pods` runs these checks as P01–P05 ([pods_test.go](../test/e2e/pods_test.go)), on a cluster that is there already: the Kubernetes of Docker Desktop, or the one in `E2E_KUBE_CONTEXT`. Only `docker-desktop` and `kind-…` are accepted, and only if the address of the cluster is this computer, because your `kubectl` may point to a shared one. The suite brings its own namespaces, Prometheus and copy of the kubeconfig. That copy also names a cluster that nobody allowed and that can't be reached, so a run that asks the wrong one fails. In P05 the account of `rbac.yaml` kills a pod, and Kubernetes confirms that it may not delete pods, read secrets, or evict in another namespace. By hand remains the script of the Jenkinsfile inside a pod.

That run by hand found a real bug, now fixed: the image was distroless, which has no shell, so the Jenkins agent container (`sleep infinity`, then `sh` steps) could not start. The stage that uses the server runs in a real Jenkins ([§17.5](#175-proven-in-a-real-jenkins)); this one without a server has not.

### 32.8 Phase 3 lab: k6 and Chaos Mesh

Phase 3 brings generated load (§15) and the Chaos Mesh faults (§2: network loss, partition, DNS, CPU and memory). Before the chaosctl plugins for them existed, the lab ran both **by hand** (Chaos Mesh now also runs through chaosctl, §32.9), so each plugin will be built against a target that is known to work. Nothing here goes through chaosctl yet: no admission, lock, rollback record or verdict.

```mermaid
flowchart LR
    subgraph compose["Docker Compose (examples/mesh)"]
        K6["k6 — own project chaos-load<br/>examples/load/k6"] -- "GET /work" --> GW["gateway → 9 services"]
        K6 -- "remote write k6_*" --> PM["Prometheus :9090"]
        PM -- "scrape demo_*" --> GW
    end
    subgraph kind["kind cluster kind-chaos (examples/kubernetes)"]
        CM["Chaos Mesh 2.8.10<br/>chaos-mesh/values.yaml"] -- "7 experiments" --> PS["payment-service ×3<br/>ns payments"]
        LG["loadgen"] --> PS
        PK["Prometheus :19090"] -- scrape --> PS
    end
```

**k6.** One script, [mesh.js](../examples/load/k6/mesh.js), with five profiles chosen by `K6_PROFILE`: `smoke` (50 req/s, 30 s), `ramp` (10 → 100 req/s), `spike` (30 → 120 → 30 req/s), `soak` (50 req/s, 30 min) and `step` (25 req/s, +25 per stage up to 300: a first look at capacity mode). Every `step` request is tagged with its stage and each stage has its own error threshold, so the end-of-run summary shows which stages held: the capacity is the highest one that passed. k6 thresholds count from the start of the run, so the whole-run 5 % abort only stops the test, a few stages after the break. Numbers that would make no sense (`STEP_INC=0`, `RAMP_MAX=abc`) are refused before any load. The peaks are environment variables. Their defaults sit under the capacity `step` measured on a laptop with the kind cluster stopped: **125 req/s from k6, on top of loadgen's 30, with no errors; at 150 the gateway error rate reached 18–39 %** and the run aborted. With the kind cluster running too, the mesh broke well below that, which is why CLAUDE.md says to run one at a time. It follows §15 where it can without chaosctl: the target host must be in `ALLOWED_HOSTS`, and dropped iterations fail the run, because a saturated generator proves nothing about the system. It runs from [its own compose file](../examples/load/k6/docker-compose.yml) (project `chaos-load`) on the mesh's network, never as part of the mesh project: the e2e suite requires every container of the mesh project to be running, and a k6 container exits by design. Prometheus has its remote-write receiver on, and k6 pushes `k6_*` series tagged `testid=<profile>`, next to the services' `demo_*` metrics ([prometheus.md](prometheus.md#k6-metrics)).

```powershell
docker compose -f examples/mesh/docker-compose.yml up -d --wait                       # the mesh first
docker compose -f examples/load/k6/docker-compose.yml run --rm k6                        # smoke
docker compose -f examples/load/k6/docker-compose.yml run --rm -e K6_PROFILE=spike k6    # ramp | spike | soak | step
```

**Chaos Mesh.** Installed with Helm on the kind cluster of §32.7, with [values.yaml](../examples/kubernetes/chaos-mesh/values.yaml): containerd socket (kind nodes have no Docker), one controller, and `enableFilterNamespace`, so only a namespace annotated `chaos-mesh.org/inject: enabled` can be hit. That is the same opt-in idea as chaosctl's `chaos.company/enabled` label, and [demo.yaml](../examples/kubernetes/demo.yaml) gives `payments` both. Every experiment in [experiments/](../examples/kubernetes/chaos-mesh/experiments) targets one of the three `payment-service` pods (`mode: one`), and every one except pod kill has a `duration`, so it ends by itself.

```powershell
helm repo add chaos-mesh https://charts.chaos-mesh.org
helm install chaos-mesh chaos-mesh/chaos-mesh --version 2.8.10 -n chaos-mesh --create-namespace -f examples/kubernetes/chaos-mesh/values.yaml --kube-context kind-chaos --wait
kubectl --context kind-chaos apply -f examples/kubernetes/chaos-mesh/experiments/network-delay.yaml
```

The runs and their evidence are in [scenarios §14](scenarios.md#14-phase-3-lab-k6-and-chaos-mesh).

**Three lessons from setting it up:**

| Symptom | Cause | Fix |
|---|---|---|
| `docker compose up --build` failed: `image "docker.io/chaos-mesh/svc-go:latest": already exists`. The e2e suite starts the mesh the same way ([e2e_test.go:135](../test/e2e/e2e_test.go#L135)) | Every service of a stack had the same `build:` and `image:`. Compose built the image once per service, in parallel, and the exports collided (seen with Compose 2.40 and Docker's containerd image store) | One `build:` per stack (gateway, users, catalog, inventory) with `pull_policy: build`; the other services only name the image, with `pull_policy: never`. Measured: without a pull policy, Compose first tried Docker Hub for each missing `chaos-mesh/svc-*` image ("pull access denied") and only then built. `chaos-mesh/` there is the real Chaos Mesh project, so a plain `up` must never pull these names; `build` never does ([docker-compose.yml](../examples/mesh/docker-compose.yml#L31)) |
| `chaos-daemon` crash-looped: `failed to fulfil mount request: open …/C:/Users/…/Git/run/containerd` | Git Bash rewrote `--set chaosDaemon.socketPath=/run/containerd/…` into a Windows path before Helm saw it | The socket path lives in `values.yaml`, not on the command line |
| `kind load docker-image prom/prometheus:v3.5.0` failed: `content digest … not found` | `kind load` imports `--all-platforms`; Docker's containerd image store only holds the local platform of a pulled multi-platform image | Load only locally built images (`chaos-mesh/svc-go`); let the node pull public ones. If `kind load` still fails: `docker save IMAGE \| docker exec -i chaos-control-plane ctr -n k8s.io images import -` |

### 32.9 Chaos Mesh through chaosctl

Six faults of the package `internal/plugins/injector/chaosmesh`, for the CLI and the web app alike. chaosctl keeps every decision (admission, which pods, how long, when to stop) and uses Chaos Mesh only to apply and undo the fault.

| Fault | Object | Parameters |
|---|---|---|
| `chaosmesh.network-loss` | `NetworkChaos` loss | `lossPercent` |
| `chaosmesh.network-delay` | `NetworkChaos` delay | `latencyMs`, `jitterMs` |
| `chaosmesh.network-partition` | `NetworkChaos` partition, both ways | `otherService` |
| `chaosmesh.dns-error` | `DNSChaos` error | `otherService` |
| `chaosmesh.cpu-stress` | `StressChaos` cpu | `workers`, `loadPercent` |
| `chaosmesh.memory-stress` | `StressChaos` memory | `sizeMB` |

```mermaid
sequenceDiagram
    participant R as Runner (agent or CLI)
    participant P as chaosmesh plugin
    participant K as Kubernetes API
    participant C as Chaos Mesh
    R->>P: Resolve
    P->>K: namespace opted in? pods ready, owned, limits?
    P-->>R: candidates (the runner picks, blast radius)
    R->>R: save the intent
    loop one object per chosen pod
        R->>P: Inject
        P->>K: create chaos-RUN-HASH, label run-id, duration = TTL
        C->>K: AllInjected = True
        P-->>R: undo data
    end
    loop every observation tick
        R->>P: CheckActive
        P->>K: object still injected? same pod, same container?
    end
    R->>P: Rollback
    P->>K: delete, then wait until the object is gone
    C->>C: undo the fault, then drop the finalizer
    R->>P: Verify: no object, pods ready
```

What the cluster showed before the code was written (2026-12-22, Chaos Mesh 2.8.10), and what follows from it:

| Seen | Consequence |
|---|---|
| `get, list, create, delete` on three kinds in one namespace is enough | The agent's account gets exactly that, no cluster-wide right to create ([rbac.yaml](../examples/kubernetes/rbac.yaml)) |
| Deleted early, the object was gone in under a second and the delay with it (0.80 s → 0.0004 s per request) | Object gone = fault undone |
| After its pod was replaced, the object **still said `AllInjected=True`** | `CheckActive` compares the pod's UID itself, and for stress and DNS the container's restarts. A lost fault ends `Inconclusive` |
| With the controller stopped, a deleted object stays, marked for deletion, and the fault stays active | Rollback waits for the object to be gone, not for the delete to be accepted |
| With the controller stopped, creating is refused by its webhook | The run ends in `Error`, nothing injected |
| When `duration` ends, the object stays with `AllInjected=False` | The TTL undoes the fault; the sweep removes the object later |

**The environment lists the services testers may pick**, with namespace and labels (`kubernetes.services`). The web app fills in the target from it, and `otherService` must be one of them. The list is a convenience, not a permission: the namespace label `chaos.company/enabled` still decides, for the target and for the other service of a partition.

**The sweep looks where the run worked.** The namespace comes from the run record, also when nothing was injected yet. If the record is lost too, it searches the whole cluster. An account that may not do that removes what it finds in the namespaces of the list, but the cleanup is **not** reported as clean: the fault may be in another one.

`allowedFaults` can also be set per environment. It can only narrow the global list, so the mesh offers no Kubernetes faults and the cluster no Docker faults.

### 32.10 The 10 services in the cluster

A fault on `payment-service` stays where it is, because nobody calls that service for anything else. To see a fault **spread**, the 10 services of §32.1 also run in the kind cluster: same images, same settings ([examples/kubernetes/mesh](../examples/kubernetes/mesh)).

```mermaid
flowchart LR
    subgraph edge["namespace mesh-edge: not opted in"]
        LG["loadgen<br/>30 req/s"] --> GW["gateway"]
        PR["Prometheus<br/>:19090"]
    end
    subgraph mesh["namespace mesh: opted in, 2 copies of each"]
        US["users"]
        CA["catalog"] --> PC["pricing"]
        CA --> IN["inventory"]
        OR["orders"] --> PA["payments"]
        OR --> IN
        OR --> SH["shipping"]
        PA --> US
        RE["reviews"]
        NO["notifications"]
    end
    subgraph pay["namespace payments: opted in"]
        L2["loadgen ×2"] --> PS["payment-service ×3"]
    end
    GW --> US & CA & OR
    GW -.-> RE
    SH -.-> NO
    PR -. "finds and scrapes every pod" .-> mesh
    PR -.-> pay
```

Not every optional call is drawn; the full graph is in §32.1.

| Decision | Why |
|---|---|
| Services call each other directly, without Toxiproxy | Here Chaos Mesh does the slowing. One path less that can fail by itself |
| At least **two copies** of every service testers can pick. In Docker five of them have one | chaosctl never hits the last healthy copy ([§8](#8-target-resolution--blast-radius)). With one copy, every run on `payments` would be `Skipped`. The rule stays; the demo adapts |
| Gateway, load and Prometheus in a namespace that is **not** opted in | They are how a run is judged. No fault can stop the load or blind the health checks. Prometheus moved there from `payments`, where it could be hit |
| Prometheus asks the cluster for the pods | A new copy is measured within seconds, and there is one Prometheus for both demos, as an environment has one |
| The agent's rights are one ClusterRole, bound per namespace | Opting in a namespace for the agent is one RoleBinding; the rules exist once ([rbac.yaml](../examples/kubernetes/rbac.yaml)) |
| A test compares the manifests with `docker-compose.yml` | The two setups can't drift apart unnoticed. Only the first two rows of this table may differ |

Measured on the laptop (2026-12-23): the node with everything on it uses 2.2 GB of Docker's 7.6 GB and 1.3 processor cores, with no errors at 30 requests per second. Only one copy of the 10 services should run at a time, in Docker **or** in the cluster.

**What faults show there that a single service can't:**

| Fault | Seen | Why |
|---|---|---|
| 100 ms on one of two `payments` copies | Slowest 1 % of `orders`: 0.24 s → 0.70 s. `shipping` unchanged | Every new connection waits twice, and `payments` waits for its own calls too |
| 10 % packet loss on one of two `pricing` copies | About 16 % errors at the gateway | A lost packet makes `pricing` wait up to 800 ms for calls it doesn't even need. `catalog` gives up after the same 800 ms. **A caller must be more patient than what it calls** |
| `pricing` can't be looked up by one `catalog` copy (Node.js) | Its calls to `inventory` and `reviews` time out too, though their names are found in 2 ms | Node.js looks names up in four slots. Each failing lookup holds one for 5 to 10 s, and the others queue behind it |

## 33. Storage

Phase 1 kept everything in JSON files in `--state-dir`. That breaks in two places: a Jenkins agent's workspace is thrown away with the pod (and the rollback record with it), and two agents with different state dirs never see each other's target locks. Everything chaosctl keeps now goes through one port, `storage.Store`, with providers behind it.

```mermaid
flowchart LR
    subgraph core["core (never knows the database)"]
        CLI["cli"] --> ST
        RUN["runner"] -- "SaveRun" --> ST
        SAF["safety.AcquireLock"] --> ST
        RB["rollback executor"] -- "SaveRun" --> ST
        CTL["control (server)"] --> CS
        ST["storage.Store<br/>runs · reports · locks · clock"]
        CS["storage.ControlStore<br/>Store + queue · accounts<br/>events · kill switch"]
    end
    ST -. "provider: file" .-> F["file<br/>JSON in --state-dir"]
    ST & CS -. "provider: sqlserver" .-> Q[("SQL Server<br/>schema chaos")]
    ST & CS -. "your provider" .-> O[("PostgreSQL, MongoDB,<br/>Cosmos DB, Neo4j…")]
    T["storagetest<br/>17 conformance tests,<br/>36 more for ControlStore"] -. "every provider must pass" .-> F & Q & O
    classDef planned stroke-dasharray:5 5
    class O planned
```

```yaml
# chaosctl.yaml
storage:
  provider: sqlserver            # default: file
  dsnEnv: CHAOSCTL_SQLSERVER_DSN # the DSN is read from this env var, never written in the file
  options: { schema: chaos }     # provider-specific
```

### What a provider must do

| Method | Contract |
|---|---|
| `SaveRun`, `LoadRun`, `FindRunByKey` | The rollback record, saved whole each time (atomic: a reader never sees half a record). `SaveRun` sets the heartbeat. `ErrNotFound` for a missing run |
| `ListRuns(filter)` | Newest first: all, one page, or only the runs that still need a cleanup. A page is shorter than asked for only when there are no more runs |
| `Prune(before, dryRun)` | Removes everything about runs that ended before that time, and never one that still needs a cleanup ([below](#old-runs)) |
| `SaveReport`, `LoadReport` | The JSON report, by run ID. A rejected run has a report and no record |
| `TryLock(key, run, ttl)` | Atomic create-if-absent. Returns the current holder if taken. **Never takes over**: that decision belongs to the core |
| `TakeOverLock(key, from, to, ttl)` | Compare-and-swap: succeeds only if `from` still holds it. Exactly one winner under contention |
| `ReleaseLock`, `ReleaseLocksHeldBy` | Release; a lock held by someone else is left alone |
| `Now` | The clock that locks and heartbeats are written and judged by. A shared provider returns the database's time, so machines whose clocks drift still agree |

A provider may also implement `storage.ControlStore`: the queue, accounts, saved experiments, live events and the kill switch that the server needs ([§20](#20-queue-abstraction)). It has its own suite, `storagetest.RunControl` (36 tests). SQL Server implements it; files don't, so `serve` refuses to start on them. The in-memory provider implements both for unit tests and can't be selected in the config.

The rule that decides **whether** to take over an expired lock lives in the core (`safety.AcquireLock`), so it is the same for every provider: only if the holder's record is gone, or finished clean. A run that ended `NeedsManualIntervention`, or still lists items not confirmed rolled back, keeps its target locked whatever the TTL, until `chaosctl cleanup` succeeds.

### Old runs

Nothing is removed by itself. An administrator does it with a command, on the server's database or on the storage of the command line:

```mermaid
flowchart TB
    P["chaosctl prune --older-than 90d"] --> Q{"Did it end<br/>before that time?"}
    Q -- "no, or still going" --> K["stays"]
    Q -- yes --> F{"May its fault<br/>still be active?"}
    F -- "yes: never closed, exit code 4,<br/>or a target not rolled back" --> K2["stays, however old:<br/>its record undoes the fault"]
    F -- no --> R["removed: record, report,<br/>result in the app, live events"]
    R --> A["one line in the audit log"]
```

| Question | Answer |
|---|---|
| Who decides what may go? | The contract of `Prune`, in one place for every provider. The conformance suite tries a run in each state |
| What stays forever? | The audit log, so who started a removed run is still known, and saved experiments |
| Why at least one day? | A pipeline that repeats a start with the same key must find its first run. Without the record, it would break the service a second time |
| Does it disturb the server? | No. It finds the runs first, then removes 100 at a time in transactions of their own, and checks each run again. Measured with 20,000 runs, their reports and 400,000 events: 21 s, while an agent finished 650 runs; the slowest took 1.2 s |
| Why no automatic job? | Nobody has decided how long results are needed. A scheduled task of the operating system or a Kubernetes CronJob can run the command ([scaling decisions](scaling-decisions.md#6-old-runs-and-events)) |

`chaosctl runs` shows 50 runs and says how to get the next page. It also names every run outside the page that was never closed or may have left a fault, so that a long list hides nothing urgent.

### Adding a provider

1. A package under `internal/storage/<name>` that implements `storage.Store` and calls `storage.Register("<name>", factory)` in `init`.
2. A blank import in [internal/cli/store.go](../internal/cli/store.go).
3. A test that runs `storagetest.Run` against a real instance, and `storagetest.RunControl` if the server should be able to use it. They must pass before the provider is used.

A document database keeps a run as one document with its items; a graph database can store runs, targets and locks as nodes, but must still give `TryLock` and `TakeOverLock` their atomic guarantees (a unique constraint or a conditional write).

### The SQL Server provider

- Tables in one schema (default `chaos`). Migration 1: `runs`, `run_items`, `run_reports`, `target_locks`. Migration 2 adds the server's tables ([§24](#24-data-model)). `schema_version` records which ones are applied. Every chaosctl brings them up to date when it starts, if its login may do that ([below](#who-sets-up-the-tables)), under `sp_getapplock`, so two agents starting at once on an empty database don't collide. The database itself must exist.
- Times are `datetime2` in UTC. A lock's key is stored with its SHA-256 as the primary key, so keys of any length work.
- `TryLock` is an `INSERT` (a duplicate key means taken); `TakeOverLock` is `UPDATE … WHERE run_id = @from` (one row affected means won).
- A save picked as a deadlock victim (error 1205) is retried; the transaction was rolled back, so retrying is safe.
- Local: [examples/storage/sqlserver](../examples/storage/sqlserver) runs SQL Server 2022 Developer edition in Docker (`ACCEPT_EULA=Y`, development and test only). The SA password lives in a git-ignored `.env`. It needs SQL Server 2016 or newer, with the database at compatibility level 130 or higher (`OPENJSON`). In a real environment, use your own SQL Server and a login that only reads and writes rows.

### Who sets up the tables

The server uses its login all day. If that login may only read and write rows, somebody who gets hold of it can't change or remove tables, and can't reach other data in the same database. So an administrator can set up the tables, and chaosctl only uses them:

```mermaid
flowchart TB
    ADM["Database administrator<br/>chaosctl storage setup,<br/>or the SQL it prints"] -. "before the first start,<br/>and before each new version" .-> DB[("Tables")]
    A["chaosctl starts"] --> B{"Version of the tables?"}
    DB -.- B
    B -- "the same" --> OK["Works.<br/>It needs to read and write rows"]
    B -- "older, or no tables" --> C{"May the login<br/>change tables?"}
    C -- "yes" --> D["Applies what is missing"] --> OK
    C -- "no" --> E["Ends with exit code 3<br/>and names the command"]
    B -- "newer" --> F["Ends: upgrade chaosctl"]
```

| Question | Answer |
|---|---|
| What does the login need? | `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the schema, and nothing else. The conformance suites run once with such a login |
| Why two ways to do it? | `chaosctl storage setup` is one step, for whoever may give chaosctl a login that creates tables. `--print-sql` is for administrators who only run SQL that they have read. It needs no connection, can run again, and starts from any earlier version. A test compares the tables of both ways |
| What does an update look like? | First the tables, then the program. A server that is running goes on with the newer tables. In a cluster, a new server whose tables are missing never gets ready, so the old one stays |
| Why no setting for it? | The rights of the login already say it. A setting could contradict them |
| What does this ask of a migration? | It only adds tables, columns and indexes, so that the running version goes on. It is one batch, because both ways run the same text |


