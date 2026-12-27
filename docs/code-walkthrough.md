# chaosctl — code walkthrough

This document explains **how the service was built and how the code works**, step by step, with a diagram for every step.
It focuses on `chaosctl`. The demo mesh and the tests come next, and the chaos server with its agents is [§11](#11-the-chaos-server-and-its-agents).

- *What* the tool should do and *why*: [design.md](design.md).
- Who calls it, and what happens per request: [request-flows.md](request-flows.md).
- *How* the code does it: this file. Links point at the exact lines.

## Contents

1. [The build, step by step](#1-the-build-step-by-step)
2. [The big picture: packages and their rules](#2-the-big-picture-packages-and-their-rules)
3. [One run from start to finish](#3-one-run-from-start-to-finish)
   - 3.1 [Entry point](#31-entry-point-maingo--cliexecute)
   - 3.2 [Loading config and the experiment](#32-loading-config-and-the-experiment)
   - 3.3 [Idempotency](#33-idempotency-a-jenkins-retry-never-injects-twice)
   - 3.4 [Wiring the plugins](#34-wiring-the-plugins-lazily)
   - 3.5 [Admission](#35-admission-the-static-safety-checks)
   - 3.6 [The target lock](#36-the-target-lock)
   - 3.7 [Signals: abort vs force exit](#37-signals-first-ctrlc-aborts-second-one-force-exits)
   - 3.8 [The runner state machine](#38-the-runner-state-machine)
   - 3.9 [PreCheck](#39-precheck-is-the-system-healthy-before-we-touch-it)
   - 3.10 [Resolve targets and apply the blast radius](#310-resolve-targets-and-apply-the-blast-radius)
   - 3.11 [Inject: write the intent first](#311-inject-write-the-intent-first)
   - 3.12 [Observe](#312-observe-the-sampling-loop)
   - 3.13 [Roll back](#313-roll-back-always)
   - 3.14 [Verify recovery](#314-verify-recovery)
   - 3.15 [The verdict and the exit code](#315-the-verdict-and-the-exit-code)
   - 3.16 [Reports](#316-reports)
4. [Plugins](#4-plugins)
5. [Crash safety: the rollback record](#5-crash-safety-the-rollback-record)
6. [The other commands](#6-the-other-commands)
7. [Tests](#7-tests)
8. [The polyglot demo mesh](#8-the-polyglot-demo-mesh)
9. [What I found in live runs, and fixed](#9-what-i-found-in-live-runs-and-fixed)
10. [The Phase 3 lab: k6 and Chaos Mesh](#10-the-phase-3-lab-k6-and-chaos-mesh)
11. [The chaos server and its agents](#11-the-chaos-server-and-its-agents)
12. [The web app](#12-the-web-app)
13. [Chaos Mesh faults](#13-chaos-mesh-faults)
14. [The 10 services in the cluster](#14-the-10-services-in-the-cluster)
15. [A fault under extra traffic](#15-a-fault-under-extra-traffic)
16. [How much traffic a service can take](#16-how-much-traffic-a-service-can-take)
17. [The watchdog](#17-the-watchdog)
18. [Teams and approvals](#18-teams-and-approvals)
19. [Time windows](#19-time-windows)
20. [Messages in Microsoft Teams](#20-messages-in-microsoft-teams)
21. [The tool in a cluster](#21-the-tool-in-a-cluster)
22. [Results and audit log](#22-results-and-audit-log)
23. [Safety rules in the app](#23-safety-rules-in-the-app)
24. [Schedules](#24-schedules)
25. [Several clusters](#25-several-clusters)
26. [Pipelines](#26-pipelines)
27. [Changes at the target during a run](#27-changes-at-the-target-during-a-run)
28. [Disturbed connections](#28-disturbed-connections)

---

## 1. The build, step by step

Phase 1 (steps 1–15) was built inside-out. The data model and the safety pieces came first, then the engine that uses them, then the edges (plugins, CLI). Each step was tested before the next one started. Then came a real mesh to prove it end to end. The Phase 3 lab and the Phase 2 server were added on top, without changing how a run works.

```mermaid
flowchart TD
    S1["1 · Design doc + request flows<br/>(what, why, who calls it)"] --> S2["2 · Experiment model<br/>strict YAML, defaults, validation"]
    S2 --> S3["3 · Plugin contract<br/>Injector + MetricSource interfaces"]
    S3 --> S4["4 · Rollback record + executor<br/>crash-safe undo log"]
    S4 --> S5["5 · Safety<br/>config, admission, target lock"]
    S5 --> S6["6 · Blast radius<br/>seeded, minHealthyRemaining"]
    S6 --> S7["7 · Runner<br/>the state machine"]
    S7 --> S8["8 · Plugins<br/>Prometheus, Toxiproxy, Docker, Kubernetes"]
    S8 --> S9["9 · Reports + CLI<br/>JSON, JUnit, summary, commands"]
    S9 --> S10["10 · Unit tests<br/>fakes for every plugin"]
    S10 --> S11["11 · Demo mesh (Go)<br/>10 services, Toxiproxy, Prometheus"]
    S11 --> S12["12 · E2E suite<br/>scenarios + safety invariant"]
    S12 --> S13["13 · Fixes from live runs<br/>or vector(0), Inconclusive cases"]
    S13 --> S14["14 · Polyglot mesh<br/>Go · .NET · Java · Node.js"]
    S14 --> S15["15 · Fixes from the polyglot runs + code review<br/>Toxiproxy logging and dial hang, locks, toxicity"]
    S15 --> S16["16 · Pluggable storage<br/>files or SQL Server, one conformance suite"]
    S16 --> S17["17 · Phase 3 lab<br/>k6 load profiles, Chaos Mesh on kind"]
    S17 --> S18["18 · Phase 2 server and agents<br/>queue, leases, accounts, kill switch, API"]
    S18 --> S19["19 · Phase 2 web app<br/>Angular, own container, browser tests"]
```

| # | Step | Why this order | Main files | Proven by |
|---|------|----------------|------------|-----------|
| 1 | Design and request flows | Agree on behaviour before code | [design.md](design.md), [request-flows.md](request-flows.md) | Mermaid validation of all diagrams |
| 2 | Experiment model | Everything else consumes it | [model.go](../internal/experiment/model.go), [load.go](../internal/experiment/load.go) | `experiment` tests |
| 3 | Plugin contract | The runner must not know about Docker or Toxiproxy | [plugin.go](../internal/plugins/plugin.go) | Compiles against fakes |
| 4 | Rollback record | The core safety promise: undo survives a crash | [record.go](../internal/rollback/record.go), [executor.go](../internal/rollback/executor.go) | `rollback` tests |
| 5 | Safety | Reject bad runs before anything is touched | [config.go](../internal/safety/config.go), [admission.go](../internal/safety/admission.go) | `safety` tests |
| 6 | Blast radius | Pure function, easy to get exactly right | [select.go](../internal/blast/select.go) | Runner tests, e2e 04–08 |
| 7 | Runner | Glues 2–6 together | [runner.go](../internal/runner/runner.go), [status.go](../internal/runner/status.go) | Runner tests |
| 8 | Plugins | Edges, each behind the contract from step 3 | [`internal/plugins/…`](../internal/plugins) | Plugin tests against fakes |
| 9 | Reports and CLI | The user-facing shell | [`internal/cli`](../internal/cli), [report.go](../internal/report/report.go) | `report` tests, e2e |
| 10–12 | Mesh and e2e | Unit tests can't show the system works for real | [`examples/mesh`](../examples/mesh), [e2e_test.go](../test/e2e/e2e_test.go) | 23 e2e scenarios |
| 13, 15 | Fixes | Found only by live runs | see [§9](#9-what-i-found-in-live-runs-and-fixed) | Re-run of e2e |
| 14 | Polyglot mesh | Prove it works whatever language a service uses | [CONTRACT.md](../examples/mesh/CONTRACT.md) | e2e scenario 00 + stack matrix |
| 16 | Pluggable storage | Jenkins agents lose their disk and don't see each other's locks | [storage.go](../internal/storage/storage.go), [design §33](design.md#33-storage) | 17 conformance tests per provider; e2e on both |
| 17 | Phase 3 lab | Learn k6 and Chaos Mesh by hand before writing plugins for them | [§10](#10-the-phase-3-lab-k6-and-chaos-mesh) | Runs by hand, [scenarios §14](scenarios.md#14-phase-3-lab-k6-and-chaos-mesh) |
| 18 | Server and agents | Testers need a shared service, not a terminal; the runner is reused as it is | [§11](#11-the-chaos-server-and-its-agents) | 36 more conformance tests; server e2e S01–S37 |
| 19 | Web app | A client of the finished API; nothing in the server depends on it | [§12](#12-the-web-app) | Unit tests; browser tests, server e2e S15 |
| 20 | Chaos Mesh faults | The runner and its rules exist; a new fault is only a plugin | [§13](#13-chaos-mesh-faults) | 14 unit tests; cluster e2e C01–C16 |
| 21 | The 10 services in the cluster | A fault that spreads needs services that call each other | [§14](#14-the-10-services-in-the-cluster) | Comparison test; cluster e2e C17–C22 |
| 22 | Extra traffic | The verdict and the rollback exist; the traffic goes around them | [§15](#15-a-fault-under-extra-traffic) | 12 runner tests, 11 with k6; e2e 20, S16–S21, C23 |
| 23 | How much traffic it can take | The traffic exists; now it grows until a check breaks, without a fault | [§16](#16-how-much-traffic-a-service-can-take) | 14 runner tests; e2e 21, S22–S24, C24 |
| 24 | Watchdog | Faults, agents and recovery exist; this covers the case that none of them is left | [§17](#17-the-watchdog) | Tests on Go's test clock; e2e 22, S25, S26 |
| 25 | Changes during a run | Every fault on pods exists; now a deploy can't pass for its effect | [§27](#27-changes-at-the-target-during-a-run) | 22 unit tests; e2e N03–N05, C25, C26 |

---

## 2. The big picture: packages and their rules

```mermaid
flowchart TB
    main["cmd/chaosctl<br/>main.go"] --> cli
    web["web/<br/>Angular app"] -. "HTTP /api" .-> api
    subgraph shell["Shell: talks to the user"]
        cli["internal/cli<br/>commands, flags, signals"]
        report["internal/report<br/>JSON, JUnit, text"]
        wiring["internal/wiring<br/>builds the edges"]
    end
    subgraph srv["Server mode"]
        api["internal/api<br/>HTTP"]
        control["internal/control<br/>queue, leases, accounts"]
        agent["internal/agent<br/>runs next to the targets"]
    end
    subgraph core["Core: no I/O to real systems"]
        runner["internal/runner<br/>state machine, verdict"]
        safety["internal/safety<br/>config, admission, lock"]
        blast["internal/blast<br/>target selection"]
        rollback["internal/rollback<br/>record + executor"]
        recovery["internal/recovery<br/>undo an abandoned run"]
        experiment["internal/experiment<br/>model, parse, validate"]
        plugins["internal/plugins<br/>Injector + MetricSource contracts"]
        storage["internal/storage<br/>Store + ControlStore ports"]
    end
    subgraph edges["Edges: real systems"]
        prom["metrics/prometheus"]
        toxi["injector/toxiproxy"]
        dock["injector/docker"]
        k8s["injector/kubernetes"]
        file["storage/file"]
        sql["storage/sqlserver"]
    end
    cli --> runner & safety & report & recovery & experiment & storage & wiring
    cli --> api & control & agent
    cli -. "registers" .-> file & sql
    api --> control --> safety & experiment & storage
    agent -. "HTTP /agent" .-> api
    agent --> runner & safety & recovery
    recovery --> rollback & runner
    wiring -. "builds" .-> prom & toxi & dock & k8s
    runner --> blast & rollback & plugins & experiment
    safety --> experiment & plugins & storage
    storage --> rollback --> plugins
    prom & toxi & dock & k8s -. "implement" .-> plugins
    file & sql -. "implement" .-> storage
```

Three rules keep this safe to change:

1. **The core never imports an edge.** `runner` only sees the `plugins.Injector` and `plugins.MetricSource` interfaces ([plugin.go:118](../internal/plugins/plugin.go#L118), [plugin.go:181](../internal/plugins/plugin.go#L181)). So every runner path can be tested with fakes, and a new fault type never touches the runner.
2. **Only `wiring` builds edges**, for the CLI and the agent ([wiring.go:30](../internal/wiring/wiring.go#L30)). The server's agent is a second shell around the same core, so it is handed `wiring` and imports no adapter itself.
3. **Undo data lives in the store (files, SQL Server, or the server for an agent), not only in memory.** `rollback.Record` is written before and after every injection. A crash loses nothing that matters (see [§5](#5-crash-safety-the-rollback-record)).

---

## 3. One run from start to finish

This is everything `chaosctl run exp.yaml` does, in order. Each subsection below zooms into one box.

```mermaid
sequenceDiagram
    autonumber
    actor U as Engineer / Jenkins
    participant CLI as cli.runExperiment
    participant S as safety
    participant ST as storage.Store (files or SQL Server)
    participant R as runner.Run
    participant P as Injector plugin
    participant M as Prometheus

    U->>CLI: chaosctl run exp.yaml --idempotency-key K
    CLI->>S: LoadConfig(chaosctl.yaml)
    CLI->>CLI: experiment.LoadFile (strict parse, validate)
    CLI->>ST: FindRunByKey(K)
    alt key already used
        ST-->>CLI: previous record
        CLI-->>U: previous result + exit code (nothing runs)
    end
    CLI->>S: Admit(config, experiment, registry)
    S-->>CLI: injector or Rejection (exit 2)
    CLI->>S: AdmitKillSwitch, then AcquireLock(target key)
    S-->>CLI: ok or Rejection (exit 2)
    CLI->>R: Run(ctx, options)
    R->>ST: save record (PreCheck)
    R->>M: steady-state queries (pre-check)
    R->>P: Resolve targets → blast.Select
    loop each selected target
        R->>ST: save item = intent
        R->>P: Inject
        R->>ST: save item = applied (+ undo data)
    end
    loop every interval until duration ends or abort
        R->>ST: heartbeat save
        R->>P: CheckActive: is the fault still in place?
        R->>M: steady-state queries
    end
    R->>P: Rollback (reverse order, retries) + Sweep
    R->>P: Verify + steady-state queries until recovered
    R->>ST: save final record
    R-->>CLI: Result
    CLI->>CLI: write JSON / JUnit report, print summary
    CLI-->>U: exit code 0 / 1 / 2 / 3 / 4
```

### 3.1 Entry point: `main.go` → `cli.Execute`

```mermaid
flowchart LR
    A["main()<br/>main.go:11"] --> B["cli.Execute()<br/>root.go:40"]
    B --> C{"command returned<br/>an error?"}
    C -- no --> D["exit 0"]
    C -- "*ExitError{Code}" --> E["exit Code<br/>(1, 2, 3 or 4)"]
    C -- "other error" --> F["print it, exit 3"]
```

- [main.go:11](../cmd/chaosctl/main.go#L11) is one line: `os.Exit(cli.Execute())`. Nothing else lives in `main`, so the whole CLI is testable as a function.
- [root.go:40](../internal/cli/root.go#L40) builds the cobra command tree and adds two global flags. `--config` (env `CHAOSCTL_CONFIG`, default `chaosctl.yaml`) points at the environments file. `--state-dir` (env `CHAOSCTL_STATE_DIR`, default `.chaosctl`) is where records, locks and reports go with file storage.
- Exit codes are the CLI's real API, because Jenkins branches on them. Commands return an [`*ExitError`](../internal/cli/root.go#L18) carrying the code, and `Execute` turns it into the process exit code. Nothing calls `os.Exit` in the middle of a run, so deferred cleanup (like releasing the lock) always runs.

### 3.2 Loading config and the experiment

```mermaid
flowchart TD
    A["safety.LoadConfig<br/>config.go:137"] --> B{"config valid?<br/>config.go:154"}
    B -- no --> X1["exit 3"]
    B -- yes --> C["experiment.LoadFile<br/>load.go:39"]
    C --> D["yaml decoder with KnownFields(true)<br/>load.go:51"]
    D -- "broken YAML, or an unknown<br/>field e.g. 'maxx:'" --> X1
    D --> E["Version = first 12 hex of SHA-256 of the file"]
    E --> F["applyDefaults<br/>interval 5s · maxGaps 3 · recovery 2m · blast mode percent"]
    F --> G["Validate: collects EVERY problem<br/>load.go:112"]
    G -- problems --> X2["Rejected (INVALID_PARAMS)<br/>exit 2"]
    G -- ok --> H["*Experiment ready"]
```

Why it is built this way:

- **Strict decoding** ([load.go:58](../internal/experiment/load.go#L58)). A typo like `maxx: 0.01` would otherwise be silently ignored, and the check would have no threshold at all. An unknown field is an error instead.
- **Version = content hash.** The report records exactly which version of the experiment ran. Change one character and the version changes.
- **Validation lists every problem** ([`ValidationError`](../internal/experiment/load.go#L198)), so the user fixes them all in one pass instead of one per run.
- Each steady-state `Check` knows its own bounds: [`Within`](../internal/experiment/model.go#L175) and [`Bounds`](../internal/experiment/model.go#L186). Abort rules use [`Breached`](../internal/experiment/model.go#L199). The runner never compares numbers itself.
- Durations use a custom YAML type ([model.go:226](../internal/experiment/model.go#L226)), so `45s` and `2m` parse into `time.Duration`.

### 3.3 Idempotency: a Jenkins retry never injects twice

[run.go:111](../internal/cli/run.go#L111)

```mermaid
flowchart TD
    A["--idempotency-key K"] --> B{"store.FindRunByKey(K)"}
    B -- "no record" --> RUN["start a new run"]
    B -- "record is Final" --> R1["print the previous result<br/>exit with the previous exit code<br/>(nothing is injected)"]
    B -- "record Alive<br/>(saved < 60s ago)" --> R2["Rejected TARGET_BUSY<br/>exit 2"]
    B -- "record dead<br/>(not final, stale)" --> C["cleanupRecord: roll back<br/>whatever it left behind"]
    C -- "clean" --> RUN
    C -- "cleanup failed" --> R3["exit 4: fix by hand first"]
```

When Jenkins retries a stage, it reruns `chaosctl` with the same key:

- If the first run finished, the retry returns its result and does nothing else.
- If the first run is still going (another agent), the retry is rejected.
- If the first run died mid-way, the retry cleans up after it, then runs.

"Alive" means the record was saved less than 60 seconds ago ([record.go:90](../internal/rollback/record.go#L90)). The runner saves on every observation tick, so the record doubles as a heartbeat.

### 3.4 Wiring the plugins, lazily

[wiring.go:30](../internal/wiring/wiring.go#L30)

```mermaid
flowchart LR
    ENV["environment from chaosctl.yaml"] --> REG["plugins.Registry"]
    REG --> T["toxiproxy.* (5)<br/>URL + opted-in proxy list"]
    REG --> D["docker.container-stop<br/>client created on first use"]
    REG --> K["kubernetes.pod-kill<br/>client created on first use<br/>+ context allow-list"]
    ENV --> MS["prometheus.Client<br/>(MetricSource)"]
```

The Docker and Kubernetes clients sit behind `sync.Once` functions. A Toxiproxy experiment never opens a Docker socket or reads a kubeconfig. A kube context that is not in the environment's allow-list is refused at admission ([§3.5](#35-admission-the-static-safety-checks)), and once more inside that function ([client.go:49](../internal/plugins/injector/kubernetes/client.go#L49)), before any API call.

### 3.5 Admission: the static safety checks

[admission.go:72](../internal/safety/admission.go#L72). Nothing has been touched yet. Each check returns a coded `Rejection`, and the run ends **Rejected, exit 2**.

```mermaid
flowchart TD
    A["Admit(config, experiment, registry)"] --> B{"environment<br/>configured?"}
    B -- no --> R1["ENV_NOT_ALLOWED"]
    B -- yes --> C{"fault in<br/>guardrails.allowedFaults?"}
    C -- no --> R2["FAULT_NOT_ALLOWED"]
    C -- yes --> D{"plugin registered,<br/>target.kind matches?"}
    D -- no --> R3["INVALID_PARAMS"]
    D -- yes --> E{"plugin.ValidateParams<br/>ok?"}
    E -- no --> R3
    E -- yes --> F{"duration ≤<br/>maxDuration?"}
    F -- no --> R4["GUARDRAIL_EXCEEDED"]
    F -- yes --> G{"blastRadius within<br/>maxBlastRadiusPercent / maxTargets,<br/>no allowFullOutage?"}
    G -- no --> R4
    G -- yes --> OK["return the Injector"]
```

Two more checks sit around `Admit`:

- **Before it, for Kubernetes targets:** the kube context must be on the environment's allow-list ([admission.go:186](../internal/safety/admission.go#L186)) → `ENV_NOT_ALLOWED`.
- **After it, unless it is a dry run:** the kill switch must be off ([admission.go:48](../internal/safety/admission.go#L48)) → `KILL_SWITCH_ACTIVE`. Only a store that the server also uses can have one, so with file storage this always passes.

Opt-in can't be checked here, because it needs the real targets. It is checked after resolution ([§3.10](#310-resolve-targets-and-apply-the-blast-radius)) and ends as `TARGET_NOT_OPTED_IN`.

### 3.6 The target lock

[admission.go:206](../internal/safety/admission.go#L206)

```mermaid
flowchart TD
    K["TargetKey = env / kind / namespace / sorted selector [/ proxy]<br/>admission.go:119"] --> L["store.TryLock<br/>create only if nobody holds it"]
    L -- created --> OK["locked: run continues<br/>released at the end, unless exit 4"]
    L -- "held by another run" --> AGE{"past its TTL?<br/>(the store's clock)"}
    AGE -- no --> BUSY["Rejected TARGET_BUSY<br/>names the run holding it"]
    AGE -- yes --> H{"what does the holder's<br/>record say?"}
    H -- "a fault may still be active" --> BUSY
    H -- "heartbeat < 60s old" --> BUSY
    H -- "no record, or nothing active" --> T["store.TakeOverLock<br/>only if that run still holds it"]
    T -- won --> OK
    T -- "someone was faster" --> BUSY
```

The lock lives in the configured storage ([design §33](design.md#33-storage)): a lock file created atomically with the file provider, a row in `target_locks` with SQL Server (then every agent shares it). TTL = duration + recovery + 10 min ([run.go:209](../internal/cli/run.go#L209)). An expired lock is taken over only if its run is gone or finished clean: a run that may have left a fault keeps its target locked until `cleanup` succeeds. Dry runs take no lock, because they inject nothing.

### 3.7 Signals: first Ctrl+C aborts, second one force-exits

[run.go:309](../internal/cli/run.go#L309)

```mermaid
stateDiagram-v2
    [*] --> Running
    Running --> Aborting: 1st SIGINT / SIGTERM<br/>cancel(ctx)
    Aborting --> RolledBack: runner rolls back<br/>(rollback ignores the cancel)
    RolledBack --> [*]: exit 2 Inconclusive
    Aborting --> ForcedExit: 2nd signal
    ForcedExit --> [*]: exit 4, record left in the store<br/>for chaosctl cleanup
```

Jenkins sends SIGTERM when someone presses Abort. The first signal only cancels the context: the runner sees it, stops observing, and **still rolls back**. Rollback and verification run under `context.WithoutCancel` ([executor.go:36](../internal/rollback/executor.go#L36), [runner.go:739](../internal/runner/runner.go#L739)), so the cancellation can't interrupt the undo. A second signal means "I really have to go": exit 4 at once. The saved record lets `chaosctl cleanup` finish the job.

### 3.8 The runner state machine

[runner.go:128](../internal/runner/runner.go#L128) `Run` creates the `Result` and the `Record`, then calls [`execute`](../internal/runner/runner.go#L204). Each state change is an event and a save to the store ([`state`](../internal/runner/runner.go#L823)).

```mermaid
stateDiagram-v2
    [*] --> PreCheck
    PreCheck --> Skipped: already unhealthy
    PreCheck --> Error: query broken / no data
    PreCheck --> Cancelled: aborted
    PreCheck --> Resolve
    Resolve --> Rejected: nothing opted in
    Resolve --> Skipped: too few healthy targets
    Resolve --> Error: selector matched nothing
    Resolve --> DryRun: --dry-run
    Resolve --> Injecting
    Injecting --> RollingBack: partial failure / abort
    Injecting --> Observing
    Observing --> Aborting: abort rule / blind / fault lost / user abort
    Observing --> RollingBack: duration over
    Aborting --> RollingBack
    RollingBack --> NeedsManualIntervention: undo failed
    RollingBack --> Verifying
    Verifying --> NeedsManualIntervention: fault still active
    Verifying --> Passed
    Verifying --> Failed
    Verifying --> Inconclusive
    note right of Injecting
        From here on, EVERY path
        goes through RollingBack.
    end note
```

The key invariant is in the code layout itself. After [runner.go:276](../internal/runner/runner.go#L276) (`Injecting`) there is no `return` before the rollback block at [runner.go:298](../internal/runner/runner.go#L298). Failures and aborts are recorded in variables (`failure`, `obs`) and decided **after** rollback.

### 3.9 PreCheck: is the system healthy before we touch it?

[runner.go:391](../internal/runner/runner.go#L391)

```mermaid
flowchart TD
    A["for each steadyState check"] --> Q["Metrics.Query"]
    Q -- "ErrMetricsUnavailable" --> RT{"attempt < 3?"}
    RT -- yes --> W["wait 2s, 4s… (backoff)"] --> Q
    RT -- no --> ERR
    Q -- "ErrNoData / ErrBadQuery / ErrNotANumber" --> ERR["Error, exit 3<br/>'empty is never treated as zero'"]
    Q -- value --> IN{"within bounds?"}
    IN -- no --> SK["Skipped, exit 2<br/>'system already unhealthy'"]
    IN -- yes --> A
    A -- "all checks ok" --> NEXT["continue to Resolve"]
```

Two rules matter here:

- **Only an unreachable backend is retried.** A broken query won't fix itself, so retrying it only wastes time.
- **"No data" is an error, never zero.** If `rate(errors)` returns nothing, that could mean zero errors or a typo in the metric name. Treating it as zero would make a typo look like a perfectly healthy system. So the query must say what it means: `(sum(...) or vector(0))` for "no series = 0". That's exactly what the mesh queries do ([§9](#9-what-i-found-in-live-runs-and-fixed)).

### 3.10 Resolve targets and apply the blast radius

`Injector.Resolve` returns **every** candidate, eligible or not, each with `Ready`, `OptedIn` and a `Reason`. Then [`blast.Select`](../internal/blast/select.go#L42) decides.

```mermaid
flowchart TD
    A["candidates from plugin.Resolve"] --> B{"any?"}
    B -- no --> E1["NoTargets → Error"]
    B -- yes --> C["sort by ID (stable order)"]
    C --> D{"any opted in?"}
    D -- no --> E2["NotOptedIn → Rejected<br/>TARGET_NOT_OPTED_IN"]
    D -- yes --> F{"any eligible<br/>(opted in AND ready)?"}
    F -- no --> E3["NoHealthy → Skipped"]
    F -- yes --> G{"fault uses<br/>blast radius?"}
    G -- "no (single proxy)" --> ALL["select all eligible"]
    G -- yes --> H["count = value or ceil(total × pct)"]
    H --> I["cap at maxTargets, then so that<br/>total − count ≥ minHealthyRemaining"]
    I --> J{"count ≥ 1?"}
    J -- no --> E4["TooFew → Skipped"]
    J -- yes --> K["seeded shuffle → take count<br/>rest: 'spared by blast radius'"]
```

Worked example, from e2e scenario 04, inventory with 2 replicas, `percent: 50, minHealthyRemaining: 1`:
`count = ceil(2 × 50%) = 1`, and `2 − 1 = 1 ≥ 1`, so 1 target is hit. With 1 replica (`payments`, scenario 08): `ceil(1 × 50%) = 1`, but `1 − 1 = 0 < 1`, so the cap gives `count = 0` → **Skipped**, nothing touched.

The selection is **reproducible**. Candidates are sorted first, and the shuffle uses `--seed`, which the report records. Rerun with the same seed and you hit the same targets.

### 3.11 Inject: write the intent first

[runner.go:440](../internal/runner/runner.go#L440)

```mermaid
sequenceDiagram
    participant R as runner.inject
    participant D as record in the store
    participant P as plugin
    loop each selected target
        R->>D: AddIntent + save (state = intent)
        Note over D: save failed → stop, this target is not touched.<br/>If we crash after it, cleanup still tries to undo it
        R->>P: Inject(ctx with 30s timeout)
        alt success
            P-->>R: Undo data
            R->>D: save (state = applied, undo)
        else ErrRefused: the platform protects this target
            R->>D: save without it (nothing was changed there)
            R-->>R: stop: Skipped, or Inconclusive if others were hit
        else error or timeout
            R->>D: save LastError (stays intent = "maybe applied")
            R-->>R: stop: partial injection, go to rollback
        end
    end
```

This ordering is what makes crashes safe. The intent is stored **before** the plugin touches anything ([runner.go:451](../internal/runner/runner.go#L451)); if it can't be, nothing is injected. An injection that timed out may or may not have happened, so it stays `intent` and rollback is attempted anyway. Every plugin's `Rollback` is idempotent ("already gone" counts as success), so undoing something that never happened is harmless.

**A refusal is no failure.** A disruption budget in Kubernetes can protect a pod ([design §8.1](design.md#81-disruption-budgets)). The pod kill looks at the budgets before it chooses ([podkill.go:84](../internal/plugins/injector/kubernetes/podkill.go#L84)), and Kubernetes checks them again at the kill. The plugin then returns `ErrRefused` ([podkill.go:305](../internal/plugins/injector/kubernetes/podkill.go#L305)).

### 3.12 Observe: the sampling loop

[runner.go:526](../internal/runner/runner.go#L526)

```mermaid
flowchart TD
    T["tick (every observation.interval, default 5s)"] --> HB["save record (heartbeat)"]
    HB --> WO{"watchOthers: did somebody<br/>deploy or delete the target?"}
    WO -- "deploy" --> DEP["stop: Inconclusive"]
    WO -- "deleted" --> GONE["stop: Error"]
    WO -- "no, or only a note" --> CA{"CheckActive:<br/>fault still in place?"}
    CA -- "gone" --> LOST["stop: fault lost → Inconclusive"]
    CA -- "yes, or can't tell<br/>(remembered as unconfirmed)" --> Q["query every steadyState check"]
    Q --> G{"any query failed?"}
    G -- yes --> GAP["gaps++, consecutive++"]
    GAP --> BL{"consecutive ≥ maxGaps (3)?"}
    BL -- yes --> BLIND["abort: blind → Inconclusive"]
    BL -- no --> AR
    G -- no --> RST["consecutive = 0"] --> AR
    Q --> V{"value out of bounds?"}
    V -- yes --> HYP["remember first violation<br/>(hypothesis broken → Failed later)"]
    AR["abort rules: breached continuously for 'for'?"] -- yes --> ABORT["abort: rule fired → Failed"]
    AR -- no --> DL{"duration over?"}
    DL -- yes --> END["done"]
    DL -- no --> CTX{"ctx cancelled?"}
    CTX -- yes --> UA["user abort → Inconclusive"]
    CTX -- no --> T
```

Details that matter:

- **The target is checked before the fault** ([§27](#27-changes-at-the-target-during-a-run)). A deploy also removes the pod with the fault, and the reason should be the deploy.
- **The fault is checked before the samples** ([runner.go:657](../internal/runner/runner.go#L657)). Someone may restart Toxiproxy or start the stopped container. A break that begins after the last tick that confirmed the fault is not evidence about the fault, so it can't make the run `Failed`.
- **Steady state vs abort rules.** A steady-state violation is recorded but **does not stop** the run; the verdict will be Failed. An abort rule (`max: 0.05, for: 10s`) means "this is hurting users, stop now". It fires only if the breach lasts continuously for `for`, so a single spike won't abort the run ([runner.go:620](../internal/runner/runner.go#L620)).
- **A gap neither starts nor resets a breach timer.** A missing sample says nothing about the value.
- **Blind means abort.** After 3 consecutive ticks with no metrics, we can't see the damage we may be doing, so we stop and roll back. Proven live by e2e scenario 13, which kills Prometheus mid-run.

### 3.13 Roll back: always

[executor.go:35](../internal/rollback/executor.go#L35). The same executor serves the runner and `chaosctl cleanup`.

```mermaid
flowchart TD
    A["items that may still be active<br/>(intent, applied, failed)"] --> B["sort by Seq, newest first<br/>(undo in reverse order)"]
    B --> C["plugin.Rollback (30s timeout)"]
    C -- ok --> D["state = rolled-back, save"]
    C -- error --> E{"attempt < 5?"}
    E -- yes --> F["save (heartbeat), sleep 1s, 2s, 4s…"] --> C
    E -- no --> G["state = failed → Outcome.Failed"]
    D & G --> H["Sweep each plugin used:<br/>remove anything still tagged with this run ID"]
    H --> I["Outcome{RolledBack, Failed, Swept, SweepError}"]
```

- `context.WithoutCancel`: a Ctrl+C can't cancel the undo.
- **Sweep is the safety net.** Toxiproxy toxics are named `chaos-<runID>-latency-until-<end time>`, so the sweep finds and deletes any toxic of this run, even one the record missed. Containers can't be relabelled after creation, so the Docker plugin creates a **marker volume** labelled with the run ID before it stops one, and its sweep restores every container that this run marked ([docker.go:343](../internal/plugins/injector/docker/docker.go#L343)). A pod kill leaves nothing to sweep.
- If anything failed, the runner ends **NeedsManualIntervention (exit 4)** and prints each plugin's [`ManualSteps`](../internal/plugins/plugin.go#L142), e.g. the exact `curl -X DELETE …` or `docker start …`.

### 3.14 Verify recovery

[runner.go:737](../internal/runner/runner.go#L737)

```mermaid
flowchart TD
    A["every interval, up to recovery.within"] --> B["plugin.Verify each item"]
    B -- "ErrStillFaulty<br/>(toxic still there, container paused,<br/>or down with our marker)" --> NMI["NeedsManualIntervention, exit 4"]
    B -- "ErrPlatformUnavailable<br/>(Docker, Kubernetes, Toxiproxy down)" --> UNM
    B -- "other error<br/>(container starting, pods not ready)" --> WAIT["not recovered yet"]
    B -- ok --> C["query every steadyState check"]
    C -- "query error" --> UNM["not recovered yet (unmeasured)"]
    C -- "out of bounds" --> WAIT
    C -- "all within bounds" --> OK["recovered in X"]
    WAIT & UNM --> DL{"past recovery.within?"}
    DL -- no --> A
    DL -- yes --> NR["not recovered<br/>(Failed, or Inconclusive if unmeasured)"]
```

`Verify` errors come in three kinds, on purpose. `ErrStillFaulty` means our fault is provably still there, so a human must act now. `ErrPlatformUnavailable` means nobody can tell, so the run can at best be Inconclusive. Any other error just means "not back yet, keep waiting". This is also where the stacks differ: a JVM or .NET container takes a few seconds longer than Go to pass its health check, and Verify waits for it.

### 3.15 The verdict and the exit code

[runner.go:348](../internal/runner/runner.go#L348). The rule: **evidence of failure beats "inconclusive", which beats "passed".**

```mermaid
flowchart TD
    A{"abort rule fired while the fault<br/>was confirmed in place?"} -- yes --> F1["Failed"]
    A -- no --> B{"steady state violated while the<br/>fault was confirmed in place?"}
    B -- yes --> F2["Failed"]
    B -- no --> TG{"target deleted?"}
    TG -- yes --> E1["Error"]
    TG -- no --> DP{"deployed meanwhile?"}
    DP -- yes --> I7["Inconclusive"]
    DP -- no --> C{"not recovered AND<br/>recovery unmeasurable?"}
    C -- yes --> I1["Inconclusive"]
    C -- no --> D{"not recovered?"}
    D -- yes --> F3["Failed"]
    D -- no --> U{"rule fired or steady state violated,<br/>but the fault was not confirmed?"}
    U -- yes --> I5["Inconclusive"]
    U -- no --> E{"user aborted?"}
    E -- yes --> I2["Inconclusive"]
    E -- no --> G{"blind (metrics lost)?"}
    G -- yes --> I3["Inconclusive"]
    G -- no --> L{"fault lost mid-run?"}
    L -- yes --> I6["Inconclusive"]
    L -- no --> H{"any metric gaps?"}
    H -- yes --> I4["Inconclusive"]
    H -- no --> P["Passed"]
```

| Status | Exit | Meaning for Jenkins ([status.go:45](../internal/runner/status.go#L45)) |
|--------|------|-----------------------------------------|
| Passed, DryRun | 0 | green |
| Failed | 1 | the system is not resilient: a real finding |
| Inconclusive, Skipped, Rejected, Cancelled | 2 | no verdict, not a failure (unstable) |
| Error | 3 | the experiment or tooling is broken |
| NeedsManualIntervention | 4 | a fault may still be active: page someone |

### 3.16 Reports

[report.go](../internal/report/report.go)

```mermaid
flowchart LR
    R["runner.Result"] --> J["WriteJSON<br/>full timeline, samples, selection, seed"]
    R --> X["WriteJUnit<br/>Failed → failure · Error/NMI → error · other non-pass → skipped"]
    R --> S["Summary<br/>human text, manual undo steps"]
    E["each runner.Event"] --> PE["PrintEvent (live)<br/>or --json-events"]
```

The JSON report path is written back into the record ([run.go:256](../internal/cli/run.go#L256)), so an idempotent retry can point at the original report.

---

## 4. Plugins

```mermaid
classDiagram
    class Injector {
        <<interface>>
        Info() Info
        ValidateParams(params) error
        Resolve(ctx, target, params) []Target
        Inject(ctx, runID, target, params) Undo
        Rollback(ctx, runID, target, undo) error
        Verify(ctx, runID, target, undo) error
        Sweep(ctx, runID) []string
        ManualSteps(runID, target, undo) string
    }
    class ActiveChecker {
        <<interface, optional>>
        CheckActive(ctx, runID, target, undo) error
    }
    class MetricSource {
        <<interface>>
        Query(ctx, expr) float64
    }
    Injector <|.. ToxiproxyFault
    Injector <|.. DockerContainerStop
    ActiveChecker <|.. ToxiproxyFault
    ActiveChecker <|.. DockerContainerStop
    Injector <|.. KubernetesPodKill
    Injector <|.. ChaosMeshFault
    ActiveChecker <|.. ChaosMeshFault
    MetricSource <|.. PrometheusClient
```

| Plugin | Resolve | Inject | Rollback (idempotent) | Verify | Sweep |
|--------|---------|--------|-----------------------|--------|-------|
| `toxiproxy.*`, five faults ([toxiproxy.go](../internal/plugins/injector/toxiproxy/toxiproxy.go)) | the proxy named in params; opted in only if it's listed in the environment ([:121](../internal/plugins/injector/toxiproxy/toxiproxy.go#L121)) | POST a toxic named `chaos-<runID>-<fault>-until-<end time>`; **409 = already there = ok** ([:182](../internal/plugins/injector/toxiproxy/toxiproxy.go#L182)) | DELETE it; **404 = already gone = ok** ([:189](../internal/plugins/injector/toxiproxy/toxiproxy.go#L189)) | toxic of this run still present → `ErrStillFaulty` ([:234](../internal/plugins/injector/toxiproxy/toxiproxy.go#L234)) | delete every `chaos-<runID>-*` toxic on every proxy ([:286](../internal/plugins/injector/toxiproxy/toxiproxy.go#L286)) |
| `docker.container-stop` ([docker.go](../internal/plugins/injector/docker/docker.go)) | containers matching the label selector; opted in by label; ready = running and healthy ([:163](../internal/plugins/injector/docker/docker.go#L163)) | create the run's marker volume, then `stop` (SIGTERM, then SIGKILL after `stopTimeoutSec`; the default **0 kills at once**, like a crash) or `pause` (freeze) ([:199](../internal/plugins/injector/docker/docker.go#L199)) | look at the **current** state: running → nothing; paused → unpause; else → start; then remove the marker. Hands off if only another run's marker is on it ([:228](../internal/plugins/injector/docker/docker.go#L228)) | paused, or down with our marker → `ErrStillFaulty`; down without it (crashed again), starting or unhealthy → wait ([:301](../internal/plugins/injector/docker/docker.go#L301)) | restore every container this run marked ([:343](../internal/plugins/injector/docker/docker.go#L343)) |
| `kubernetes.pod-kill` ([podkill.go](../internal/plugins/injector/kubernetes/podkill.go)) | pods in an opted-in namespace; excluded are bare pods (no controller would recreate them) and pods that a disruption budget protects ([:69](../internal/plugins/injector/kubernetes/podkill.go#L69)) | evict, so that disruption budgets count, with a **UID precondition**, so it never removes a different pod that reused the name. A refusal by a budget is `ErrRefused`, no error ([:305](../internal/plugins/injector/kubernetes/podkill.go#L305)) | nothing: the controller recreates the pod | ready pods ≥ ready before ([:345](../internal/plugins/injector/kubernetes/podkill.go#L345)) | none |

The five `toxiproxy.*` faults share all of this code and differ only in data: [§28](#28-disturbed-connections). The six `chaosmesh.*` faults are in [§13](#13-chaos-mesh-faults).

The Prometheus client ([prometheus.go:47](../internal/plugins/metrics/prometheus/prometheus.go#L47)) turns every failure into one of four typed errors, and the runner handles each one differently:

```mermaid
flowchart LR
    Q["GET /api/v1/query"] -- "network error / HTTP 5xx / not JSON" --> U["ErrMetricsUnavailable<br/>retry in pre-check, gap in observe"]
    Q -- "status: error (bad PromQL)" --> B["ErrBadQuery"]
    Q -- "vector with 0 series" --> N["ErrNoData"]
    Q -- "vector with 2+ series" --> B
    Q -- "NaN / ±Inf (e.g. 0/0)" --> NaN["ErrNotANumber"]
    Q -- "exactly one number" --> V["value"]
```

A query that returns several series is rejected instead of picking one. Which one would it be? The error tells the author to aggregate with `sum(...)`.

---

## 5. Crash safety: the rollback record

The record is saved through the storage port ([design §33](design.md#33-storage)). With the file provider it is one JSON file per run, `<state-dir>/runs/<run-id>.json`, always written through a temp file and a rename ([file.go:372](../internal/storage/file/file.go#L372)), so a crash mid-write leaves either the old file or the new one, never half of one. With SQL Server it is one transaction over `runs` and `run_items`.

```mermaid
stateDiagram-v2
    [*] --> intent: AddIntent + save<br/>(before touching anything)
    intent --> applied: Inject ok + save undo data
    intent --> rolled_back: Rollback ok<br/>(maybe nothing was applied)
    applied --> rolled_back: Rollback ok
    intent --> failed: 5 attempts failed
    applied --> failed: 5 attempts failed
    failed --> rolled_back: chaosctl cleanup later
    rolled_back --> [*]
```

What happens when the process dies, proven by e2e scenario 15 (`kill -9` mid-run):

```mermaid
sequenceDiagram
    actor U as Engineer
    participant C as chaosctl run
    participant D as record in the store
    participant T as Toxiproxy
    C->>D: intent, then applied
    C->>T: toxic added
    Note over C: killed hard: no rollback ran
    Note over T: fault is still active
    U->>D: chaosctl cleanup --idempotency-key K --force
    D-->>U: record: 1 pending item
    U->>T: Rollback the item, then sweep this run's toxics
    U->>D: mark final, status Inconclusive<br/>(runner lost mid-run, rolled back by cleanup)
```

`cleanup` refuses to touch a run that is still **alive** (saved in the last 60s) unless `--force` is given. Without that, it could undo a fault while its runner is still observing it.

---

## 6. The other commands

[commands.go](../internal/cli/commands.go)

| Command | What it does | Exit |
|---------|--------------|------|
| `validate FILE…` ([:23](../internal/cli/commands.go#L23)) | parse + admission for each file, no target access | 0 all ok, 2 any rejected, 3 bad config |
| `cleanup --run-id ID \| --idempotency-key K \| --all [--force]` ([:58](../internal/cli/commands.go#L58)) | rolls back what is still pending, sweeps by run ID, then checks the targets themselves ([recovery.go:44](../internal/recovery/recovery.go#L44), shared with the agent). If the record is lost: `--run-id ID --fault TYPE [--env NAME]` sweeps by run ID alone | 0 clean, 2 the run is still alive (skipped), 3 wrong flags or no such run, 4 something could not be undone |
| `watchdog [--env NAME]` ([watchdog.go](../internal/cli/watchdog.go)) | removes faults past their end time, every 15 s: [§17](#17-the-watchdog) | 0 when stopped, 3 can't start |
| `serve`, `agent`, `user` ([server.go](../internal/cli/server.go)) | the chaos server, its agents and its accounts: [§11](#11-the-chaos-server-and-its-agents) | 0, 3 can't start |
| `plugins [--json]` ([:204](../internal/cli/commands.go#L204)) | lists fault types and their documented params | 0 |
| `runs [--limit N] [--before ID]` ([prune.go:146](../internal/cli/prune.go#L146)) | table of the runs in the store, 50 per page | 0 |
| `prune --older-than 90d [--dry-run]` ([prune.go:27](../internal/cli/prune.go#L27)) | removes runs that ended long ago: [§6.1](#61-old-runs) | 0, 3 a time that is too short or can't be read |
| `storage setup [--print-sql]` ([storage.go:12](../internal/cli/storage.go#L12)) | creates or updates the tables, or prints the SQL for it: [§6.2](#62-the-tables) | 0, 3 no rights or no connection |
| `report RUN_ID` ([:243](../internal/cli/commands.go#L243)) | the stored JSON report | 0 |
| `query FILE` ([query.go](../internal/cli/query.go)) | evaluates the steady-state queries now, injects nothing ([prometheus.md](prometheus.md)) | 0 ok, 1 out of bounds, 3 no data |

### 6.1 Old runs

The command is small, because the storage decides what may go. *Why* it is so: [design §33](design.md#old-runs).

```mermaid
flowchart LR
    C["prune.go<br/>age → a moment in the past,<br/>by the clock of the store"] --> P["Store.Prune"]
    P --> O["old()<br/>every table agrees:<br/>ended, and before that moment"]
    O --> N["needsCleanup()<br/>= Record.NeedsCleanup in SQL"]
    O --> T["100 runs per transaction,<br/>checked again inside it"]
    T --> A["one line in the audit log"]
```

| Step | Where | What to notice |
|---|---|---|
| The rule | [record.go:107](../internal/rollback/record.go#L107) | One sentence: it never ended, or left a fault behind. `cleanup --all` uses the same |
| The contract | [storage.go:79](../internal/storage/storage.go#L79) | What every provider must keep, however old it is |
| What is old | [sqlserver.go:286](../internal/storage/sqlserver/sqlserver.go#L286) | A run of the server is in three tables. A run that was refused has only a report |
| A few at a time | [sqlserver.go:296](../internal/storage/sqlserver/sqlserver.go#L296) | One transaction for thousands of runs would lock the tables, and every agent would wait |
| At least a day | [prune.go:22](../internal/cli/prune.go#L22) | Repeating a start with the same key must find the first run |
| A page | [storage.go:106](../internal/storage/storage.go#L106) | "Before this run", not "page 3": a run that starts meanwhile moves nothing |
| What a page hides | [prune.go:209](../internal/cli/prune.go#L209) | Runs that still need a cleanup are named, wherever they are |

**How it is proven:** a run in each state on every provider ([storagetest.go:298](../internal/storage/storagetest/storagetest.go#L298)), then with the real program: [prune_test.go](../test/e2e/prune_test.go) kills a run, makes it 100 days older, removes the others and undoes its fault afterwards. Cases and results: [scenarios §11](scenarios.md#11-storage).

### 6.2 The tables

Every start asks one question: do the tables fit this program? *Why* an administrator can answer it in advance: [design §33](design.md#who-sets-up-the-tables).

```mermaid
flowchart LR
    O["Open"] --> M["migrate<br/>version == len(migrations)?"]
    M -- "yes" --> R["ready"]
    M -- "no" --> A["applyMigrations<br/>lock, then each missing one"]
    A -- "no rights" --> E["error that names<br/>chaosctl storage setup"]
    S["Script<br/>the same migrations as text"] --> P["storage setup --print-sql"]
```

| Step | Where | What to notice |
|---|---|---|
| The question | [migrations.go:264](../internal/storage/sqlserver/migrations.go#L264) | It only reads. So a login that may not create anything is enough |
| No rights | [migrations.go:287](../internal/storage/sqlserver/migrations.go#L287) | SQL Server has six numbers for it, depending on the statement. A test tries every migration without rights |
| Two at once | [migrations.go:315](../internal/storage/sqlserver/migrations.go#L315) | A lock in the database, and the version is read again under it |
| As text | [migrations.go:356](../internal/storage/sqlserver/migrations.go#L356) | The same texts and the same lock. Each step checks the version, so the SQL can run again |
| The port | [storage.go:182](../internal/storage/storage.go#L182) | A provider may register a script. The command doesn't know SQL Server |

**How it is proven:** [rights_test.go](../internal/storage/sqlserver/rights_test.go) makes a login with the four rights that the script names, and runs the whole contract of the storage with it. Then with the real program: [rights_test.go](../test/e2e/rights_test.go) on the command line, and the Helm installation of [deploy_test.go](../test/e2e/deploy_test.go).

---

## 7. Tests

```mermaid
flowchart LR
    subgraph unit["go test ./... (seconds, no Docker)"]
        U1["runner: 27 tests<br/>fake injector + fake metrics"]
        U2["toxiproxy: httptest fake server"]
        U3["docker: fake API"]
        U4["kubernetes: client-go fake clientset"]
        U5["prometheus · experiment · safety · blast · rollback · recovery · report · cli · wiring"]
        U6["server: control, api and agent<br/>on the in-memory store, over real HTTP"]
        U7["storage: conformance suites<br/>17 for every provider, 36 more with a queue"]
    end
    subgraph e2e["go test -tags e2e ./test/e2e (≈7 min + image builds, real mesh)"]
        E0["TestMain: build chaosctl, compose up --build --wait,<br/>wait for baseline error rate < 1%"]
        E1["30 scenarios with the real binary,<br/>or S01–S37 through the server,<br/>or C01–C26 on the local cluster,<br/>or P01–P05 on any local one,<br/>or J01–J05 in a real Jenkins"]
        E2["after EVERY scenario: invariant check<br/>no chaos toxic · no Docker marker · all 17 containers healthy · baseline restored"]
        E0 --> E1 --> E2
    end
```

More than 200 unit tests in Go, plus the conformance suites and the tests of the web app. The SQL Server ones run only when `CHAOSCTL_TEST_SQLSERVER_DSN` is set, as it is in CI.

The chaos server has its own suite, S01–S37, against the packaged containers: `E2E_SUITE=server` ([§11.5](#115-how-it-is-proven)).

The e2e invariant is the most important assertion in the repo. Whatever a scenario does (crash, abort, kill Prometheus), the mesh must end up exactly as it started.

---

## 8. The polyglot demo mesh

To prove chaosctl works whatever language a service is written in, the 10 services are split over **four stacks**. All of them implement one contract: [CONTRACT.md](../examples/mesh/CONTRACT.md). It specifies the same endpoints, the same routing behaviour, and the same metric names and labels. chaosctl, the experiments and the PromQL queries don't change at all.

```mermaid
flowchart LR
    LG["loadgen (Go)<br/>30 req/s"] --> GW
    GW["gateway<br/>Go"]:::go -->|"!"| US["users<br/>.NET"]:::net
    GW -->|"!"| CA["catalog ×2<br/>Node.js"]:::node
    GW -->|"!"| OR["orders ×2<br/>.NET"]:::net
    GW -->|"?"| RV["reviews<br/>Node.js"]:::node
    CA -->|"!"| PR["pricing ×2<br/>Go"]:::go
    CA -->|"!"| IN["inventory ×2<br/>Java"]:::java
    CA -->|"?"| RV
    PR -->|"?"| US
    PR -->|"?"| IN
    IN -->|"?"| SH["shipping<br/>.NET"]:::net
    OR -->|"!"| PA["payments<br/>Java"]:::java
    OR -->|"!"| IN
    OR -->|"!"| SH
    OR -->|"?"| NO["notifications<br/>Go"]:::go
    OR -->|"?"| RV
    PA -->|"!"| US
    PA -->|"?"| NO
    PA -->|"?"| RV
    SH -->|"?"| NO
    US -->|"?"| NO
    RV -->|"?"| US
    classDef go fill:#d6f5f5,stroke:#00838f
    classDef net fill:#e8e0f8,stroke:#5e35b1
    classDef java fill:#fde9d9,stroke:#e65100
    classDef node fill:#e3f4dc,stroke:#2e7d32
```

`!` = critical (a failure returns 503), `?` = optional (a failure falls back). Every arrow goes through Toxiproxy. Every stack calls each of the other three, and is called by them; e2e scenario 00 asserts all 12 cross-stack pairs carry successful calls.

### How each stack meets the contract

| Contract point | Go ([main.go](../examples/mesh/svc-go/main.go)) | .NET ([Program.cs](../examples/mesh/svc-dotnet/Program.cs)) | Java ([Main.java](../examples/mesh/svc-java/src/main/java/demo/Main.java)) | Node.js ([server.js](../examples/mesh/svc-node/server.js)) |
|---|---|---|---|---|
| HTTP server | `net/http` | ASP.NET Core minimal API (Kestrel) | JDK `HttpServer` on virtual threads | `node:http` |
| Parallel downstream calls | goroutines + `WaitGroup` | `Task.WhenAll` | one virtual thread per call | `Promise.all` |
| Per-call timeout | `context.WithTimeout` | `CancellationTokenSource(timeout)` | `HttpRequest.timeout` | `setTimeout` + `req.destroy()` |
| New connection per call | `DisableKeepAlives` | `PooledConnectionLifetime = 0` + `Connection: close` | `Connection: close` (restricted header, allowed by a JVM flag) | `agent: false` |
| Metrics library | `client_golang` | `prometheus-net` | `prometheus-metrics` (client_java 1.x) | `prom-client` |
| SIGTERM | default: exits | generic host: graceful stop | JVM shutdown hook | explicit handler (PID 1 ignores it otherwise) |
| Docker health check | the binary itself (`-healthcheck`, distroless) | busybox `wget` (alpine) | busybox `wget` (alpine) | busybox `wget` (alpine) |

What this proves for chaosctl:

```mermaid
flowchart TD
    subgraph proven["Checked by the e2e suite"]
        A["Toxiproxy latency is stack-agnostic:<br/>the caller's timeout logic (.NET orders, Node catalog)<br/>decides 503 vs fallback"]
        B["container stop works on every runtime:<br/>Java, .NET and Node stop on SIGTERM<br/>and come back healthy within recovery.within"]
        C["one PromQL query reads metrics from<br/>four different client libraries"]
        D["pause ≠ stop: a frozen replica still accepts TCP,<br/>so callers time out → chaosctl reports Failed"]
    end
```

| Measured on this laptop | Go | .NET | Java | Node.js |
|---|---|---|---|---|
| `docker stop` (SIGTERM → exited) | ~2.1 s | ~3.0 s | ~2.3 s | ~1.9 s |
| `docker start` → healthy | ~8.4 s | ~8.5 s | ~7.0 s | ~6.9 s |
| Memory per container (idle load) | ~9 MiB | ~25 MiB | ~83 MiB | ~27 MiB |

---

## 9. What I found in live runs, and fixed

Unit tests passed before every one of these. Only running against real containers showed them.

| # | Symptom | Root cause | Fix |
|---|---------|-----------|-----|
| 1 | First live run ended **Error: no data** on a healthy mesh | With zero errors, no `code=~"5.."` series exists, so the error-rate query returned nothing. chaosctl correctly refused to call that 0 | Queries say what they mean: `(sum(rate(…5xx…)) or vector(0)) / sum(rate(…))` (design §32.5) |
| 2 | p99 limit hit at 1.489 s against a 1.5 s threshold | Threshold too tight for 1 s injected latency plus own work | Limit raised to 2.0 s |
| 3 | User abort during injection classified **Error** | Missing case in the verdict | `inject` says how the run ends: an abort is Inconclusive ([runner.go:319](../internal/runner/runner.go#L319)) |
| 4 | Prometheus down during recovery → **Failed** | "Couldn't measure" was treated as "didn't recover" | `unmeasured` flag → Inconclusive ([runner.go:359](../internal/runner/runner.go#L359)) |
| 5 | Polyglot mesh: steady **2.8 % gateway errors** with no fault, p99 1.3 s | Toxiproxy logged every accepted and closed connection (~600 lines/s). That saturated a CPU and added 100–400 ms to each hop. Over 3–4 hops this passed the 800 ms timeouts, so optional calls fell back and critical calls returned 503. Direct calls to every stack were < 65 ms at p99, so no stack was at fault | `LOG_LEVEL: error` on Toxiproxy → 0 errors, gateway p99 0.5 s ([docker-compose.yml](../examples/mesh/docker-compose.yml)) |
| 6 | Stack matrix: stopping 1 of 2 replicas of Java `inventory` and Node.js `catalog` → **50–60 % gateway errors** for the whole fault, intermittently (.NET passed by luck) | The **survivor served nothing**, then a burst of ~500 queued requests completed the moment the dead replica restarted. Toxiproxy v2.12.0 dials the upstream synchronously in its accept loop, with no timeout ([proxy.go](https://github.com/Shopify/toxiproxy/blob/v2.12.0/proxy.go#L206)). A connection that resolves to the dead replica's IP in the instant it dies gets no answer. With the kernel default of 6 SYN retries that dial hung for over 60 s (measured), freezing the whole proxy. Not a stack problem: a harness property | `sysctls: net.ipv4.tcp_syn_retries: "1"` on Toxiproxy: the same dial now fails in 3.1 s (measured) and Toxiproxy moves on to the live replica |
| 7 | `toxicity: 0` became 100 % (code review) | The decoder treated an explicit 0 as unset and defaulted it to 1 | Pointer field, so 0 reaches validation and is rejected; test added |
| 8 | Retry after a crash was blocked `TARGET_BUSY` for up to ~13 min (code review) | `cleanup` rolled back the dead run but left its target lock until the TTL | `cleanup` releases the dead run's locks once it is clean ([admission.go](../internal/safety/admission.go), `ReleaseLocksHeldBy`); test added |
| 9 | A run ending NeedsManualIntervention released its lock (code review) | `defer lock.Release()` ran whatever the outcome | The target stays locked while a fault may be active; only a successful `cleanup` frees it ([run.go](../internal/cli/run.go)) |
| 10 | A failing e2e scenario skipped the safety-invariant check (code review) | `t.Fatalf` exits before the check | The check runs in `t.Cleanup`, so it runs whatever happens |
| 11 | Storage conformance suite on Windows: "Access is denied" and "lock file corrupt: unexpected end of JSON input" under 10 concurrent lockers | Windows refuses a rename while another process reads the file; and `O_EXCL` creates an **empty** file that a concurrent reader can see before it is written. Both races existed in the old file lock too | Retries on sharing violations (`renameRetry`, `readRetry`); a lock file is written to a temp name and hard-linked into place, so it appears complete or not at all ([file.go](../internal/storage/file/file.go)) |
| 12 | The chaosctl image could not run as a Jenkins agent (found running it on kind) | `distroless/static` has no shell and no `sleep`, which a Jenkins Kubernetes agent container needs | Alpine base with a non-root user ([Dockerfile](../Dockerfile)) |
| 13 | A kube context outside the allow-list ended **Error** after the pre-check had already queried Prometheus | The allow-list was only enforced when the Kubernetes client was built, lazily, at target resolution | `AdmitKubeContext` rejects it at admission, before any call: **Rejected** `ENV_NOT_ALLOWED` ([admission.go](../internal/safety/admission.go#L186)) |
| 14 | `cleanup` of a run killed seconds ago printed "still running — skipped" | Its last heartbeat was under 60 s old, so it looked alive. Correct: cleaning up a live run would fight it | Documented: wait a minute or pass `--force` (the Jenkins `post { aborted }` step does) |
| 15 | SQL Server DSN "invalid URL format" in the first conformance run | The generated password contained `#`, which ends the URL before the host | Passwords in a `sqlserver://` DSN must be URL-encoded (documented in [17-storage](review/17-storage.md#tests-that-prove-it)) |
| 16 | e2e scenario 18 failed on its first run | The test called `cleanup --fault` without `--env`; the mesh config has two environments, so chaosctl correctly refused to guess | The scenario passes `--env mesh`, and now also checks the refusal |
| 17 | A rollback that comes late (found while designing the agent, before any run) | Docker: an agent whose run was recovered by someone else restarted a container that a **newer** run had just stopped, silently ending that run's fault. Toxiproxy: the sweep of run `r1` also matched the toxics of `r12` | A rollback leaves a container alone if only another run's marker is on it; the sweep matches `chaos-<run>-` with the closing dash. Tests: `TestLateRollbackLeavesAnotherRunsFaultAlone`, `TestSweepDoesNotMatchByRunIDPrefix` |

Designed in up front rather than found by a failure: Node.js runs as PID 1 in its container, and PID 1 gets no default SIGTERM handler. Without the explicit handler in [server.js](../examples/mesh/svc-node/server.js), `docker stop` would wait for its 10 s kill timeout. The measured stop times in [§8](#8-the-polyglot-demo-mesh) confirm every stack exits on SIGTERM.

---

## 10. The Phase 3 lab: k6 and Chaos Mesh

Phase 3 adds two kinds of chaos that Phase 1 does not have: **generated load** (k6) and **network, DNS and resource faults** (Chaos Mesh). Before writing the chaosctl plugins for them, the lab runs both by hand, so the plugins will have a target that is known to work. No Go code changed in this step.

```mermaid
flowchart TD
    A["docker compose run --rm k6<br/>K6_PROFILE=smoke|ramp|spike|soak|step"] --> B{"TARGET host in<br/>ALLOWED_HOSTS?"}
    B -- no --> X["fail(): no request sent"]
    B -- yes --> C["scenario for the profile<br/>arrival-rate executor"]
    C --> D["GET gateway:8080/work<br/>tag testid=profile"]
    D --> E["thresholds: errors < 2 %<br/>p95 < 1.5 s · no dropped iterations"]
    D --> F["remote write k6_* → Prometheus :9090"]
    G["kubectl apply chaos-mesh/experiments/*.yaml"] --> H{"namespace annotated<br/>chaos-mesh.org/inject?"}
    H -- no --> Y["Chaos Mesh ignores it"]
    H -- yes --> I["controller picks 1 pod (mode: one)"]
    I --> J["chaos-daemon applies tc / iptables /<br/>DNS rules / stress-ng in the pod"]
    J --> K["duration ends → AllRecovered=True<br/>delete the object"]
```

| Piece | Where | What to notice |
|---|---|---|
| One build per stack | [docker-compose.yml:31-60](../examples/mesh/docker-compose.yml#L31) | Only gateway, users, catalog and inventory have `build:` with `pull_policy: build`, so a missing image is built and never pulled from Docker Hub; the rest only name the image, with `pull_policy: never`. This fixed `up --build` failing on a build race ([design §32.8](design.md#328-phase-3-lab-k6-and-chaos-mesh)) |
| Prometheus receives k6 | [docker-compose.yml:171-178](../examples/mesh/docker-compose.yml#L171) | `--web.enable-remote-write-receiver` |
| The k6 service | [load/k6/docker-compose.yml](../examples/load/k6/docker-compose.yml) | Its own Compose project (`chaos-load`) on the mesh's network: the mesh project never holds a one-off container that exits, which the e2e suite's "every container running" check would trip on |
| Host allow-list | [mesh.js:26-35](../examples/load/k6/mesh.js#L26) | Design §15: load only goes to listed hosts; anything else fails before the first request |
| The five profiles, peaks under the measured capacity | [mesh.js:37-103](../examples/load/k6/mesh.js#L37) | Arrival-rate executors: k6 keeps the request rate even when the mesh slows down, so slowness shows up as latency, not as less load |
| Thresholds | [mesh.js:105-131](../examples/load/k6/mesh.js#L105) | k6 thresholds count from the start of the run, so for `step` every request is tagged with its stage ([`stepTag`](../examples/load/k6/mesh.js#L85)) and each stage has its own `http_req_failed{stage:N}` threshold: the capacity is the highest stage that passed. The whole-run 5 % abort only stops the test. Bad numbers (`STEP_INC=0`) are refused before any load. `dropped_iterations` flags a saturated generator (design §15) |
| Summary | [mesh.js `handleSummary`](../examples/load/k6/mesh.js#L133) | k6 shows a threshold with no data as passed, so the summary lists only the `step` stages that had requests, then the capacity line |
| Chaos Mesh values | [values.yaml](../examples/kubernetes/chaos-mesh/values.yaml) | containerd socket for kind; one controller; `enableFilterNamespace` |
| Namespace opt-in | [demo.yaml:5-12](../examples/kubernetes/demo.yaml#L5) | chaosctl's label and Chaos Mesh's annotation side by side |
| Experiments | [chaos-mesh/experiments](../examples/kubernetes/chaos-mesh/experiments) | `mode: one` on a 3-replica Deployment = the same blast radius as chaosctl's pod-kill example; every fault has a `duration` so it ends by itself |

---

## 11. The chaos server and its agents

`chaosctl run` does everything in one process. Phase 2 splits it, so that testers can share one service without a terminal: `chaosctl serve` keeps the queue and the rules, `chaosctl agent` runs the experiments next to their targets. The runner in the middle is the same code. *Why* it is built this way: [design §12](design.md#12-runner-crash-leases--fencing); every request step by step: [request-flows §5](request-flows.md#5-request-flows).

```mermaid
flowchart LR
    U["tester<br/>browser or script"] -->|"/api, cookie"| API["internal/api"]
    API --> CTL["internal/control"]
    CTL --> CS["storage.ControlStore"]
    CS --> DB[("SQL Server")]
    AG["internal/agent"] -->|"/agent, token"| API
    AG --> RUN["internal/runner"]
    AG --> REC["internal/recovery"]
    RUN --> T["targets, Prometheus"]
    REC --> T
```

### 11.1 Starting a run

```mermaid
sequenceDiagram
    actor T as Tester
    participant A as api
    participant C as control
    participant S as ControlStore
    T->>A: POST /api/runs, Idempotency-Key
    A->>A: same site? session? role engineer?
    A->>C: Start
    C->>S: key used before?
    C->>C: kill switch, parse, Admit
    C->>S: AcquireLock(target)
    C->>S: Enqueue (checks switch and key again)
    C-->>T: 201, state Pending
```

| Step | Where | What to notice |
|---|---|---|
| Routes and roles | [api.go:99](../internal/api/api.go#L99) | One line per address with its least role |
| Same site, session, role | [api.go:241](../internal/api/api.go#L241), [api.go:339](../internal/api/api.go#L339) | No handler can forget them |
| Read JSON or YAML | [load.go:83](../internal/experiment/load.go#L83) | The strict YAML parser reads both; JSON escapes that YAML doesn't know are rewritten first |
| The rules | [control.go:230](../internal/control/control.go#L230) | The same `safety.Admit` as the CLI |
| A key means one request | [control.go:359](../internal/control/control.go#L359), [control.go:370](../internal/control/control.go#L370) | Used for something else → 409; the same request twice at once → one run |

### 11.2 Taking and keeping a run

An agent asks for work every 2 seconds. A claim gives it the run, a **lease** (60 s) and a **fencing token** that is one higher than the last owner's.

| Step | Where | What to notice |
|---|---|---|
| Claim | [control.go:462](../internal/storage/sqlserver/control.go#L462) | One claim per environment at a time; recovery first |
| Check the rules again | [control.go:550](../internal/control/control.go#L550) | The config or the lock may have changed while it waited |
| Run it | [agent.go:209](../internal/agent/agent.go#L209) | Admission with the agent's own config, then `runner.Run` |
| Save the intent | [agent.go:364](../internal/agent/agent.go#L364) → [control.go:527](../internal/storage/sqlserver/control.go#L527) | The runner's old rule holds over HTTP: not saved, not injected |
| Keep the lease | [agent.go:328](../internal/agent/agent.go#L328) | Counts from when the last good heartbeat was *sent* |
| Report | [agent.go:430](../internal/agent/agent.go#L430) → [control.go:570](../internal/storage/sqlserver/control.go#L570) | Result, report and the end of the target lock in one transaction |

### 11.3 When something dies

```mermaid
flowchart TB
    X{"what died?"} -- "the agent" --> R1["lease ends after 60 s<br/>Reap → RecoveryPending"] --> R2["another agent claims it<br/>recover: undo, sweep, verify"]
    X -- "the server" --> S1{"back within 40 s?"}
    S1 -- yes --> S2["agent carries on"]
    S1 -- no --> S3["agent rolls back by itself,<br/>reports when the server is back"]
    X -- "every agent, for good" --> W1["the watchdog removes the fault<br/>after its end time (§17)"]
    X -- "the agent froze and woke up" --> Z1["409: undo only its own fault,<br/>report nothing"]
```

| Step | Where | What to notice |
|---|---|---|
| Notice a dead agent | [control.go:581](../internal/control/control.go#L581) → [control.go:691](../internal/storage/sqlserver/control.go#L691) | Waits 20 s after a server start, so agents can report first |
| Undo its run | [agent.go:266](../internal/agent/agent.go#L266) → [recovery.go:44](../internal/recovery/recovery.go#L44) | The same code as `chaosctl cleanup` |
| Refuse a late write | [control.go:503](../internal/storage/sqlserver/control.go#L503) | Every write of an agent passes here |
| Name the reason | [runner.go:492](../internal/runner/runner.go#L492) | "aborted by sara: wrong target" or "kill switch pressed by …" comes from the context's cause |

### 11.4 Live events and the kill switch

- [streamEvents](../internal/api/api.go#L1066) reads the run *before* its events, so the `end` message can't cut off the last ones. The event number is the stream's `id`, so `Last-Event-ID` resumes without a gap.
- [ActivateKillSwitch](../internal/storage/sqlserver/control.go#L732) turns the switch on, cancels what waits and flags what runs, in one transaction. `Enqueue` checks the switch in its own transaction, so no start slips past.
- [AdmitKillSwitch](../internal/safety/admission.go#L48) makes `chaosctl run` on the same storage obey it too.

### 11.5 How it is proven

```mermaid
flowchart LR
    U["unit tests<br/>api · control · agent<br/>memory store, real HTTP, short leases"] --> C["storagetest.RunControl<br/>36 tests on memory AND SQL Server"]
    C --> E["e2e S01–S37<br/>packaged containers, 2 agents,<br/>SQL Server, real mesh"]
    E --> I["after each: no fault left,<br/>17 containers healthy, error rate back"]
```

Every case with its result: [scenario catalogue §15](scenarios.md#15-the-server-and-its-agents). To review the code file by file: [review 19](review/19-control.md)–[22](review/22-server-packaging.md).

---

## 12. The web app

[`web/`](../web) is an Angular app in its own container. It knows the API and nothing else. *Why* it is built this way: [design §21](design.md#21-ui-angular).

```mermaid
flowchart TB
    subgraph pages["pages/ — one file per page"]
        ED["editor"]
        RP["run"]
        O["dashboard · experiments · attention · users · login · account"]
    end
    subgraph shared["shared/ — used by several pages"]
        P["poll"]
        K["kill-switch"]
        DR["dry-run"]
        CH["chart"]
        AS["ask"]
    end
    subgraph core["core/ — no screen, unit-tested alone"]
        EF["experiment-form<br/>document ⇄ form"]
        FF["fault-fields<br/>plugin → fields"]
        LR["live-run<br/>event stream"]
        SE["session · draft"]
        AP["api · model"]
    end
    FR["frame: navigation, Stop everything, banner"] --> pages
    ED --> EF & FF & DR & SE
    RP --> LR & CH
    DR --> LR
    O --> P
    FR --> K & P
    core --> AP
    AP -->|"/api"| NG["nginx → chaosctl serve"]
```

### 12.1 From a form to an experiment

| Step | Where | What to notice |
|---|---|---|
| Load what the form needs | [editor.ts:723](../web/src/app/pages/editor.ts#L723) | Experiment, plugins, environments and ready-made checks, all before the form appears |
| Fields of the fault | [fault-fields.ts:10](../web/src/app/core/fault-fields.ts#L10) | Built from `ParamDoc` ([plugin.go:46](../internal/plugins/plugin.go#L46)). A default is shown, not filled in, so opening an experiment never changes it |
| Form → document | [experiment-form.ts:222](../web/src/app/core/experiment-form.ts#L222) | Starts from the opened document, so fields the form doesn't show survive |
| Usual mistakes | [experiment-form.ts:321](../web/src/app/core/experiment-form.ts#L321) | In the words of the form. The server checks everything again |
| Save | [editor.ts:1028](../web/src/app/pages/editor.ts#L1028) | Sends the version it knows; 409 → open the newest, or save mine as a copy |
| Start | [editor.ts:1097](../web/src/app/pages/editor.ts#L1097), [editor.ts:1129](../web/src/app/pages/editor.ts#L1129) | Asks first, saves if needed; the key is kept until the server gave a clear answer |
| Is the dry run still true? | [editor.ts:708](../web/src/app/pages/editor.ts#L708) | Compares meaning, not text ([`sameDocument`](../web/src/app/core/experiment-form.ts#L306)): the server sorts names and writes 60s as 1m0s |
| Session ended meanwhile | [editor.ts:663](../web/src/app/pages/editor.ts#L663), [draft.ts:19](../web/src/app/core/draft.ts#L19) | The unsaved form waits in memory for the same person |

### 12.2 Watching a run

```mermaid
sequenceDiagram
    participant P as Run page
    participant L as LiveRun
    participant S as Server
    P->>S: GET /api/runs/{id} (document, queue position, undo steps)
    P->>L: follow the run
    L->>S: GET /api/runs/{id}/events
    S-->>L: every event so far, then live ones, each with its number
    Note over L: connection lost: the browser sends Last-Event-ID
    Note over L: tab hidden: closed. Shown again: new stream, known events skipped
    S-->>L: end
    L-->>P: ended
    P->>S: GET /api/runs/{id}/report
```

- [LiveRun](../web/src/app/core/live-run.ts#L17) keeps the events and derives the measured values from them. [Only the tab on screen is connected](../web/src/app/core/live-run.ts#L66).
- [run.ts:343](../web/src/app/pages/run.ts#L343) puts the live status over the details, which the stream leaves out.
- [chart.ts](../web/src/app/shared/chart.ts#L12) draws one check with its limits, and shades the time the fault was active.

### 12.3 Around the pages

| Concern | Where | What to notice |
|---|---|---|
| Who may see a page | [session.ts:35](../web/src/app/core/session.ts#L35), [session.ts:48](../web/src/app/core/session.ts#L48) | Any answer "not signed in" leads to the sign-in page and back. The way back only accepts [paths of this app](../web/src/app/core/session.ts#L63) |
| Stop everything | [kill-switch.ts:19](../web/src/app/shared/kill-switch.ts#L19) | An answer from before the last change is ignored, so the banner doesn't flicker |
| Polling | [poll.ts:14](../web/src/app/shared/poll.ts#L14) | A slow answer is awaited, not cancelled; the last values stay while the server is away |
| A new version of the app | [updated.ts:10](../web/src/app/core/updated.ts#L10) | Loads the address anew when the file of a page is gone |
| nginx | [default.conf.template:14](../web/nginx/default.conf.template#L14) | `/api` without buffering; `/agent` is refused; every other address is the app |
| Security headers | [security-headers.conf](../web/nginx/security-headers.conf) | Scripts only from the own address |

### 12.4 How it is proven

```mermaid
flowchart LR
    U["unit tests<br/>core alone, pages against a fake server"] --> B["browser tests<br/>real server, agents, mesh"]
    B --> S["server e2e S15<br/>through the packaged web container"]
    G["wiring_test.go<br/>documented options and limits are accepted"] --> U
```

Every case: [scenario catalogue §15.6](scenarios.md#156-in-the-web-app). To review the code: [review 23](review/23-web-app.md).

---

## 13. Chaos Mesh faults

Six faults on pods, one Go type. Each fault is an entry in a table ([kinds.go:58](../internal/plugins/injector/chaosmesh/kinds.go#L58)) that says which parameters it takes and what to ask of Chaos Mesh; everything else is shared. *Why* it works this way: [design §32.9](design.md#329-chaos-mesh-through-chaosctl).

```mermaid
sequenceDiagram
    participant R as runner
    participant F as chaosmesh.Fault
    participant K as Kubernetes API
    participant C as Chaos Mesh
    R->>F: Resolve
    F->>K: namespace opted in? pods, their UID and restarts
    R->>F: Inject, for one pod
    F->>K: same pod as before? then create the object
    C->>K: applies the fault, AllInjected=True
    F->>K: reads the object until it says so
    loop every tick
        R->>F: CheckActive
        F->>K: object still active, and the same pod?
    end
    R->>F: Rollback
    F->>K: delete the object
    C->>K: undoes the fault, then lets the object go
    F->>K: reads until it is gone
```

| Step | Where | What to notice |
|---|---|---|
| Find the pods | [podkill.go:116](../internal/plugins/injector/kubernetes/podkill.go#L116) | The lookup of pod kill, shared. A namespace the agent may not read is reported as "not opted in" |
| Refuse some | [chaosmesh.go:162](../internal/plugins/injector/chaosmesh/chaosmesh.go#L162), [chaosmesh.go:187](../internal/plugins/injector/chaosmesh/chaosmesh.go#L187) | A partition needs the other owner's opt-in too. Memory stress needs a limit with room below it |
| Name the object | [chaosmesh.go:218](../internal/plugins/injector/chaosmesh/chaosmesh.go#L218) | Made from the run and the pod, so rollback finds it without saved data |
| Apply | [chaosmesh.go:229](../internal/plugins/injector/chaosmesh/chaosmesh.go#L229) | Refuses without a time limit. When Chaos Mesh doesn't manage it in time, the error carries its own words |
| Still active? | [chaosmesh.go:334](../internal/plugins/injector/chaosmesh/chaosmesh.go#L334), [chaosmesh.go:317](../internal/plugins/injector/chaosmesh/chaosmesh.go#L317) | Compares the pod's UID; for stress and DNS also the container's restarts |
| Undo | [chaosmesh.go:378](../internal/plugins/injector/chaosmesh/chaosmesh.go#L378) | Waits 15 s per try, five tries. Never touches the finalizer |
| Clean up by run ID | [chaosmesh.go:445](../internal/plugins/injector/chaosmesh/chaosmesh.go#L445) | Looks where the run worked, which the run record says ([executor.go:114](../internal/rollback/executor.go#L114)). Without a record it needs the whole cluster, or the result is not "clean" |
| One client per run | [wiring.go:62](../internal/wiring/wiring.go#L62) | Built on first use, with the same check of the allowed contexts |
| Faults per environment | [config.go:330](../internal/safety/config.go#L330) | Left out: all of the general list. An empty list: none |
| Pick a service | [editor.ts:851](../web/src/app/pages/editor.ts#L851) | Fills in namespace and labels. A last entry opens those fields |

**How it is proven:** 16 unit tests with a fake cluster whose Chaos Mesh can refuse, hang or disappear ([chaosmesh_test.go:31](../internal/plugins/injector/chaosmesh/chaosmesh_test.go#L31)), and 16 scenarios (C01–C16) on the kind cluster that measure response times, requests, processor and memory of the pods ([cluster_test.go:245](../test/e2e/cluster_test.go#L245)). Cases and results: [scenarios §16](scenarios.md#16-chaos-mesh-faults-on-the-cluster).

---

## 14. The 10 services in the cluster

No new Go code runs here: the plugins of [§13](#13-chaos-mesh-faults) get services that call each other, so a fault can be followed from one to the next. *Why* it is set up this way: [design §32.10](design.md#3210-the-10-services-in-the-cluster).

```mermaid
flowchart LR
    DC["docker-compose.yml<br/>toxiproxy.json"] --> CMP{"mesh_test.go<br/>same images, settings,<br/>opt-in, copies?"}
    MF["examples/kubernetes/mesh"] --> CMP
    CFG["chaosctl.cluster.yaml<br/>kubernetes.services"] --> CMP
    CMP -- no --> F["go test fails"]
    MF --> K["kind cluster"] --> E["e2e C17–C22"]
```

| Step | Where | What to notice |
|---|---|---|
| The services | [services.yaml:10](../examples/kubernetes/mesh/services.yaml#L10) | One namespace with both opt-ins, the agent's binding, then a Deployment and a Service for each |
| The entrance | [edge.yaml](../examples/kubernetes/mesh/edge.yaml) | Gateway and load in a namespace that is not opted in |
| The metrics | [prometheus.yaml:33](../examples/kubernetes/prometheus.yaml#L33) | Asks the cluster for the pods, keeps those that listen on 8080 |
| No drift | [mesh_test.go:95](../internal/wiring/mesh_test.go#L95) | Translates each Toxiproxy port back to the service behind it, then expects the same calls |
| Follow a fault | [cluster_test.go:558](../test/e2e/cluster_test.go#L558) | `orders` must get slow **and** `shipping` must not: otherwise a slow computer would pass the test |

**How it is proven:** the test above, and C17–C22 on the kind cluster: every pair of technologies, one fault per technology, and a slow `payments` that shows in `orders`. Cases and results: [scenarios §16.5](scenarios.md#165-the-10-services-in-the-cluster).

---

## 15. A fault under extra traffic

The runner drives traffic through a port, `LoadGenerator`, the way it drives faults through `Injector`. k6 is the only adapter. *Why* it works this way: [design §15](design.md#15-load-generation-edge-cases).

```mermaid
sequenceDiagram
    participant R as runner
    participant T as traffic
    participant G as k6 adapter
    participant K as k6 process
    R->>T: startTraffic, after the first health checks
    T->>G: Start the normal rate, and a paused peak
    G->>K: script through stdin, own port on 127.0.0.1
    T->>T: warmUp: rate reached, then hold
    R->>R: health checks again, then inject
    R->>T: faultInPlace
    T->>K: resume the peak
    loop every tick, and during the recovery
        R->>T: sample
        T->>K: numbers since the last look
    end
    R->>T: observed: was enough sent?
    R->>T: endTraffic, after the recovery
    T->>K: freeze, and kill 5 s later
```

| Step | Where | What to notice |
|---|---|---|
| The port | [plugin.go:273](../internal/plugins/plugin.go#L273) | Start, resume, numbers, stop. Nothing about k6 |
| Start | [traffic.go:67](../internal/runner/traffic.go#L67) | An aborted run stops the traffic by itself (`context.AfterFunc`), before the rollback begins |
| Two streams | [traffic.go:124](../internal/runner/traffic.go#L124) | Everything above the normal rate waits until the fault is in place |
| Warm up | [traffic.go:164](../internal/runner/traffic.go#L164) | Measures the last five seconds, not the average since the start. Keeps the run's record fresh |
| Is it still there? | [traffic.go:263](../internal/runner/traffic.go#L263) | A k6 that ended is lost traffic. One that doesn't answer once is only a warning |
| Was it enough? | [traffic.go:230](../internal/runner/traffic.go#L230) | More than 1 % not sent makes a pass `Inconclusive` |
| The verdict | [runner.go:376](../internal/runner/runner.go#L376) | After `Failed`: a failure that was measured stays one |
| Start k6 | [k6.go:49](../internal/plugins/load/k6/k6.go#L49) | The script comes from inside the program, and the environment is a short list, so no secret gets in |
| Workers | [k6.go:42](../internal/plugins/load/k6/k6.go#L42) | Enough for every request to wait 5 s: a slow service can't look like a weak k6 |
| Stop | [k6.go:210](../internal/plugins/load/k6/k6.go#L210) | Frozen first, so nothing is sent, but open requests are still answered |
| The reason | [k6.go:271](../internal/plugins/load/k6/k6.go#L271) | k6's last words, without its warnings about failed requests: those name the address |
| Limits in the file | [config.go:87](../internal/safety/config.go#L87), [admission.go:144](../internal/safety/admission.go#L144) | The agent checks the hard limit in its own copy |
| Limit in the app | [control.go:130](../internal/control/control.go#L130) | Has a version, so nobody overwrites a change they didn't see. [control.go:550](../internal/control/control.go#L550) checks it once more for a run that waited |
| Form, page, live view | [editor.ts:321](../web/src/app/pages/editor.ts#L321), [traffic-limits.ts:89](../web/src/app/pages/traffic-limits.ts#L89), [run.ts:166](../web/src/app/pages/run.ts#L166) | The app never learns an address |

**How it is proven:** 12 runner tests with a fake generator, one per way it can go wrong ([traffic_test.go:149](../internal/runner/traffic_test.go#L149)); 11 tests of the adapter, four of them with the real k6 ([k6_test.go:322](../internal/plugins/load/k6/k6_test.go#L322)); and the scenarios that count requests at the gateway. Cases and results: [scenarios §17](scenarios.md#17-a-fault-under-extra-traffic).

## 16. How much traffic a service can take

A second path through the runner, for experiments without a fault. It shares the health check, the traffic and the recovery with the first one. *Why* it works this way: [design §15.9](design.md#159-how-much-traffic-it-can-take).

```mermaid
sequenceDiagram
    participant R as runner
    participant C as climb
    participant K as k6 process
    participant P as Prometheus
    R->>P: healthy, with normal traffic?
    R->>K: all steps in one plan, paused, then go
    R->>C: run
    loop every interval, and exactly at the edges of a step
        C->>K: how much was sent?
        C->>C: which step is it? does it count yet?
        C->>P: every health check
        C->>C: broken? then which step did it begin in?
    end
    C-->>R: steps, and why it ended
    R->>K: stop
    R->>P: healthy again?
    R->>R: limitVerdict
```

| Step | Where | What to notice |
|---|---|---|
| What is accepted | [load.go:175](../internal/experiment/load.go#L175) | Only this pattern works without a fault. The length is calculated, and a saved experiment carries it |
| The other path | [runner.go:158](../internal/runner/runner.go#L158) | One line in the runner. Everything with a fault stays as it was |
| All steps in one plan | [limit.go:48](../internal/runner/limit.go#L48) | The last rate goes on for a while, because a check may still have to decide |
| The loop | [limit.go:274](../internal/runner/limit.go#L274) | The numbers of k6 are read before the health checks, so a check always saw the traffic it is judged by |
| Does it count? | [limit.go:326](../internal/runner/limit.go#L326) | Only after 30 s. The loop wakes up exactly at that moment and at the end of a step |
| Which step broke? | [limit.go:269](../internal/runner/limit.go#L269) | A check remembers the step in which it went bad |
| A step that ends well | [limit.go:199](../internal/runner/limit.go#L199) | Held only if everything was sent and nothing is missing |
| Ended early | [limit.go:258](../internal/runner/limit.go#L258) | A step whose check was still bad is not called held |
| The answer | [limit.go:100](../internal/runner/limit.go#L100) | Not recovered first, then doubt, then the goal |
| Nobody left to watch | [k6.go:85](../internal/plugins/load/k6/k6.go#L85) | The system kills k6 when the program that started it ends, however it ends |
| Allowed? | [admission.go:127](../internal/safety/admission.go#L127) | Used by both paths |
| Form | [editor.ts:903](../web/src/app/pages/editor.ts#L903) | Suggests an early stop, because an overload gets bad quickly |
| Live steps | [live-run.ts:40](../web/src/app/core/live-run.ts#L40) | The last event about a step counts |

**How it is proven:** 14 runner tests with fake traffic and fake measurements ([limit_test.go:101](../internal/runner/limit_test.go#L101)), and end-to-end scenarios with a check that must break at a known step ([server_test.go:1552](../test/e2e/server_test.go#L1552)). Cases and results: [scenarios §18](scenarios.md#18-how-much-traffic-a-service-can-take).

## 17. The watchdog

The last safety net: it removes a fault when nobody is left who knows about it. *Why* it works this way: [design §13](design.md#13-dead-man-switch).

```mermaid
sequenceDiagram
    participant R as runner
    participant P as plugin (toxiproxy, docker)
    participant T as Toxiproxy / Docker
    participant W as watchdog, another process
    R->>P: ExpireAt(planned end + margin)
    R->>P: Inject
    P->>T: fault with run ID and end time
    Note over R: killed
    loop every 15 s
        W->>P: SweepExpired(now)
        P->>T: all faults of this tool?
        P->>T: remove those past their end time
        P-->>W: removed, without an end time, errors
    end
```

| Step | Where | What to notice |
|---|---|---|
| The contract | [plugin.go:155](../internal/plugins/plugin.go#L155) | Optional. The runner asks for the interface, never for a plugin by name |
| The end time | [runner.go:459](../internal/runner/runner.go#L459) | Set again before every target, because the first one waits for the last one to be injected |
| On a toxic | [toxiproxy.go:147](../internal/plugins/injector/toxiproxy/toxiproxy.go#L147) | A name is the only free field of a toxic. The pattern reads it back, also when the run ID contains dashes |
| Undo without the name | [toxiproxy.go:200](../internal/plugins/injector/toxiproxy/toxiproxy.go#L200) | An injection that never answered: found by the start of the name |
| On a container | [docker.go:215](../internal/plugins/injector/docker/docker.go#L215) | On the marker, which exists before the container is touched |
| Ending a container fault | [docker.go:404](../internal/plugins/injector/docker/docker.go#L404) | Looks at the markers again: its own run may have undone it, or a newer run may hold it |
| The loop | [watchdog.go:42](../internal/watchdog/watchdog.go#L42) | One per platform, so one that hangs can't block the other |
| Healthy? | [watchdog.go:108](../internal/watchdog/watchdog.go#L108) | "Still running" is not enough: it must have seen every platform within a minute |
| What to watch | [watchdog.go:81](../internal/cli/watchdog.go#L81) | Platforms with an allowed fault that would stay by itself, each once. Nothing to watch is an error, not a quiet success |
| Its place | [docker-compose.yml](../examples/server/docker-compose.yml) | No secret, no route to the server, and no `depends_on` |

**How it is proven:** 5 tests of the loop on Go's test clock ([watchdog_test.go:73](../internal/watchdog/watchdog_test.go#L73)), one of the runner that measures the margin ([expire_test.go:34](../internal/runner/expire_test.go#L34)), the plugin tests, and three end-to-end scenarios in which everything else is killed ([server_test.go:814](../test/e2e/server_test.go#L814)). Cases and results: [scenarios §19](scenarios.md#19-the-watchdog).

## 18. Teams and approvals

A run on the service of another team waits for that team. The rule who is asked is one function without a database; the queue has one more state. *Why* it works this way: [design §7.1](design.md#71-teams-and-approvals).

```mermaid
sequenceDiagram
    participant H as api
    participant C as control
    participant S as safety.Approvers
    participant D as store
    H->>C: Start
    C->>S: who must approve this?
    S-->>C: team Shop
    C->>D: Enqueue with approvals, no lock
    Note over D: state WaitingApproval, no claim sees it
    H->>C: Decide(approved)
    C->>C: MayAnswer? last one? then readmit: owners, rules, lock
    C->>D: Decide, under a row lock
    Note over D: all approved: Pending
    D-->>C: an agent claims it
    C->>C: readmit once more
```

| Step | Where | What to notice |
|---|---|---|
| Which services? | [owners.go:32](../internal/safety/owners.go#L32) | What can't be tied to one service gives "", which an administrator answers for |
| Kubernetes | [owners.go:67](../internal/safety/owners.go#L67) | The experiment must be at least as narrow as the service |
| Who is asked | [owners.go:80](../internal/safety/owners.go#L80) | No owners in this environment: nobody. The own team never |
| Start | [control.go:267](../internal/control/control.go#L267) | The lock is taken only if nobody has to be asked |
| Who may answer | [teams.go:159](../internal/control/teams.go#L159) | The page and the server use the same function, so a button never lies |
| The answer | [teams.go:175](../internal/control/teams.go#L175) | Rules and lock first, then the answer is stored. If storing fails, the lock is freed again, unless someone else's approval got through |
| Once more | [control.go:550](../internal/control/control.go#L550) | The same check at the last approval and when an agent takes the run |
| Two at once | [control.go:599](../internal/storage/sqlserver/control.go#L599) | Reads the row with a lock, so no answer is lost |
| Nobody answers | [control.go:691](../internal/storage/sqlserver/control.go#L691) | 24 hours for an approval; the 30 minutes for a turn start only after it |
| The tables | [migrations.go:190](../internal/storage/sqlserver/migrations.go#L190) | Foreign keys refuse a team that doesn't exist and a delete of one that is used |
| Without a server | [owners.go:107](../internal/safety/owners.go#L107) | `chaosctl run` can't ask, so it refuses |
| Pages | [approval.ts:55](../web/src/app/shared/approval.ts#L55), [approvals.ts:41](../web/src/app/pages/approvals.ts#L41), [teams.ts:144](../web/src/app/pages/teams.ts#L144) | One box for the run page and the list |

**How it is proven:** a table of cases for "who is asked" ([owners_test.go:37](../internal/safety/owners_test.go#L37)), the HTTP rules ([teams_test.go:78](../internal/api/teams_test.go#L78)), four conformance tests for every store ([control.go:52](../internal/storage/storagetest/control.go#L52)), and two end-to-end scenarios ([server_test.go:861](../test/e2e/server_test.go#L861)). Cases and results: [scenarios §20](scenarios.md#20-teams-and-approvals).

## 19. Time windows

One small file answers one question: from when does something of this length fit? Everything else asks it. *Why* it works this way: [design §7.2](design.md#72-time-windows).

```mermaid
flowchart LR
    Y["windows in chaosctl.yaml"] --> SP["spans: open times<br/>of the next 8 days, joined"]
    SP --> NX["Next(now, length)"]
    NX --> AD["AdmitWindow"]
    ST["Start"] --> AD
    AP["last approval, claim"] --> AD
    AG["agent"] --> AD
    CL["chaosctl run"] --> AD
    NX --> EN["GET /api/environments:<br/>open now? opens when?"]
```

| Step | Where | What to notice |
|---|---|---|
| The rule | [windows.go:128](../internal/safety/windows.go#L128) | The whole run must fit. The reason says when it can start |
| How long can it take? | [model.go:131](../internal/experiment/model.go#L131) | Fault, recovery, and the traffic before the fault. The runner uses the same numbers |
| When does it fit? | [windows.go:105](../internal/safety/windows.go#L105) | Now, or the start of the first window that is long enough |
| Open times | [windows.go:67](../internal/safety/windows.go#L67) | Starts yesterday, because a window may cross midnight. Times are made with the date of each day, so a change of the clock is right |
| One clock | [control.go:89](../internal/control/control.go#L89) | The time comes from the database |
| Approval and claim | [control.go:550](../internal/control/control.go#L550) | One place for both. The window is checked before the target is locked |
| The question before a start | [teams.go:84](../internal/api/teams.go#L84) | The app learns it before it asks "Start this experiment?" |
| The agent | [agent.go:235](../internal/agent/agent.go#L235) | With its own file, and only for real runs |
| In words | [words.ts:202](../web/src/app/core/words.ts#L202) | One sentence for the editor and the dashboard |

**How it is proven:** 14 cases on the calendar ([windows_test.go](../internal/safety/windows_test.go)), the HTTP rules with a clock the test sets ([windows_test.go](../internal/api/windows_test.go)), and two end-to-end scenarios. Cases and results: [scenarios §21](scenarios.md#21-time-windows).

## 20. Messages in Microsoft Teams

Nothing calls "send a message". A loop in the server reads the runs of the last hour, writes down which messages they deserve, and lets the database decide who sends each one. *Why* it works this way: [design §21.1](design.md#211-messages-in-microsoft-teams).

```mermaid
flowchart LR
    R["Run: loop, every 5 s"] --> L["look"]
    L --> NW["news: kill switch<br/>and runs of the last hour"]
    NW --> NO["newsOf: one run →<br/>0, 1 or more messages"]
    L --> CN["ClaimNotice(key)"] -- "mine" --> SE["Sender.Send"] -- "accepted" --> NS["NoticeSent(key)"]
    SE -- "failed" --> LG["log, free again<br/>after 1 minute"]
```

| Step | Where | What to notice |
|---|---|---|
| Started with the server | [server.go:127](../internal/cli/server.go#L127) | Only if an address is set. A wrong address stops the start |
| Which run deserves what | [messages.go:135](../internal/control/messages.go#L135) | The key contains the time of the end, so a second failed rollback is a new message |
| One look | [messages.go:72](../internal/control/messages.go#L72) | A message that failed stays reserved for a minute. The others go on |
| Who sends | [control.go:948](../internal/storage/sqlserver/control.go#L948) | One transaction; rows older than a week are removed on the way |
| The port | [notify.go:36](../internal/notify/notify.go#L36) | One method. An error must not contain the address |
| The card | [msteams.go:94](../internal/notify/msteams/msteams.go#L94) | Only text runs, because Teams reads Markdown everywhere else |
| Which channel | [messages.go:13](../internal/wiring/messages.go#L13) | Reads the variables, and says in words which one is empty |
| The watchdog | [watchdog.go:86](../internal/watchdog/watchdog.go#L86) → [notify.go:87](../internal/notify/notify.go#L87) | Puts the message into a queue and goes on cleaning up |
| Try it | [notify.go:39](../internal/cli/notify.go#L39) | `chaosctl notify test` |

**How it is proven:** the rules with a fake sender ([messages_test.go](../internal/control/messages_test.go)), the card against a small web server ([msteams_test.go](../internal/notify/msteams/msteams_test.go)), two conformance tests for every store, and end-to-end scenarios with a stand-in for Teams ([teams_test.go](../test/e2e/teams_test.go)). Cases and results: [scenarios §22](scenarios.md#22-messages-in-microsoft-teams).

## 21. The tool in a cluster

The programs are the same as on one computer. The Helm chart only says where they run, what they may do, and how they find each other. *Why* it is built this way: [design §23.1](design.md#231-the-deployment-in-a-cluster).

```mermaid
flowchart LR
    VA["values.yaml<br/>+ yours"] --> CO["config.yaml<br/>settings, kubeconfig"]
    CO -- "mounted at /etc/chaos" --> SE["server.yaml<br/>chaosctl serve"] & AG["agent.yaml<br/>chaosctl agent"]
    RB["rbac.yaml<br/>one Role per namespace"] --> AG
    WE["web.yaml<br/>nginx"] -- "CHAOS_API_URL" --> SE
    IN["ingress.yaml<br/>TLS"] --> WE
    NP["networkpolicy.yaml"] -. "who may call whom" .-> WE & SE & AG
```

| Step | Where | What to notice |
|---|---|---|
| Settings | [config.yaml:17](../deploy/helm/chaos/templates/config.yaml#L17) | The part `config` of the values, unchanged. So the file has the same format everywhere |
| The pod's own account | [config.yaml:31](../deploy/helm/chaos/templates/config.yaml#L31) | Kubernetes renews this token; client-go reads the file again by itself |
| Rights | [rbac.yaml:22](../deploy/helm/chaos/templates/rbac.yaml#L22) | One Role and binding for each listed namespace. The tool's own namespace is refused |
| A change restarts the pods | [server.yaml:18](../deploy/helm/chaos/templates/server.yaml#L18) | The sum of the settings is part of the pod's description |
| Ready or alive | [server.yaml:46](../deploy/helm/chaos/templates/server.yaml#L46) | A database that is away makes the server "not ready". Restarting it wouldn't help |
| No error during an update | [_helpers.tpl:38](../deploy/helm/chaos/templates/_helpers.tpl#L38) | An old pod answers for 5 more seconds |
| Time to undo | [agent.yaml:28](../deploy/helm/chaos/templates/agent.yaml#L28) | The agent gets a signal first and rolls back, as it does with Ctrl+C |
| Its secret | [agent.yaml:52](../deploy/helm/chaos/templates/agent.yaml#L52) | Only the token. The database address never reaches the agent |
| The full name | [web.yaml:29](../deploy/helm/chaos/templates/web.yaml#L29) | nginx doesn't complete short names |
| The chart is tested like code | [chart_test.go:133](../internal/wiring/chart_test.go#L133) | Helm renders it, and Go reads the result. The test also reads the chart's files itself, or Go would reuse an old result after a change |
| Installed for the tests | [deploy_test.go:139](../test/e2e/deploy_test.go#L139) | A few lines play the Ingress: https outside, http to the web pod |

**How it is proven:** eight tests on the rendered chart ([chart_test.go](../internal/wiring/chart_test.go)) and eight end-to-end scenarios on the local cluster ([deploy_test.go](../test/e2e/deploy_test.go)). Cases and results: [scenarios §23](scenarios.md#23-the-tool-in-a-cluster).

## 22. Results and audit log

Two pages that look back. Both are a filter, a list and a file, so they share their code. *Why* it is built this way: [design §21.2](design.md#212-results-and-audit-log).

```mermaid
flowchart LR
    R["results.ts"] & A["audit.ts"] --> H["history.ts<br/>filter in the address,<br/>pages, download"]
    H --> C["csv.ts"]
    H --> API["api.go<br/>listRuns, listAudit"]
    API --> P["storage.ControlStore<br/>JobFilter, AuditFilter"]
    P -. "implemented by" .- M["memory"] & S["sqlserver"]
```

| Step | Where | What to notice |
|---|---|---|
| The filters | [control.go:349](../internal/storage/control.go#L349), [control.go:433](../internal/storage/control.go#L433) | An empty field means "any", so old callers don't change |
| A period | [control.go:427](../internal/storage/control.go#L427) | The beginning belongs to it, the end doesn't: two periods in a row share no run |
| Finding runs | [control.go:412](../internal/storage/sqlserver/control.go#L412) | A narrow search for the numbers first, the wide rows after |
| Its index | [migrations.go:223](../internal/storage/sqlserver/migrations.go#L223) | Migration 6. A released migration is never edited |
| Finding entries | [control.go:1006](../internal/storage/sqlserver/control.go#L1006) | "Before" is the number of an entry |
| The calls | [api.go:927](../internal/api/api.go#L927), [api.go:944](../internal/api/api.go#L944) | A value that can't be read is an error |
| The filter in the address | [history.ts:84](../web/src/app/shared/history.ts#L84) | The address decides, the fields only change the address |
| The file | [history.ts:114](../web/src/app/shared/history.ts#L114), [csv.ts:2](../web/src/app/shared/csv.ts#L2) | Page after page, then one file, or none |
| Words for actions | [words.ts:83](../web/src/app/core/words.ts#L83), [audit_test.go:13](../internal/wiring/audit_test.go#L13) | The test reads the Go code and the words |

**How it is proven:** the same tests run on both stores ([control.go](../internal/storage/storagetest/control.go)), then the calls, the pages, and the real app in a browser. Cases and results: [scenarios §24](scenarios.md#24-results-and-audit-log).

## 23. Safety rules in the app

An administrator makes an environment stricter than the settings file. *Why* only stricter: [design §7.3](design.md#73-safety-rules-in-the-app).

```mermaid
flowchart LR
    W["safety-rules.ts<br/>page of the administrator"] --> API["api.go<br/>listRules, setRules"]
    API --> C["control.SetRules<br/>check, store, audit"]
    C --> R["safety/rules.go<br/>CheckRules · With · InForce"]
    C --> P["storage.ControlStore<br/>Rules, SetRules"]
    P -. "implemented by" .- M["memory"] & S["sqlserver"]
    E["Save · start · approval · claim"] --> R
    CLI["chaosctl run"] --> R
```

| Step | Where | What to notice |
|---|---|---|
| The rules | [rules.go:20](../internal/safety/rules.go#L20) | A field left out means "as in the file" |
| Never looser | [rules.go:62](../internal/safety/rules.go#L62) | Every reason at once, not only the first |
| The stricter one counts | [rules.go:98](../internal/safety/rules.go#L98) | It returns a copy: the file's own limits stay as they are |
| Read at every check | [rules.go:153](../internal/safety/rules.go#L153) | No copy in memory, so all servers agree |
| An unknown rule | [rules.go:42](../internal/safety/rules.go#L42) | An error. Ignoring it could mean ignoring a limit |
| Save and start | [control.go:68](../internal/control/control.go#L68) | First against the file, then against the rules |
| Opening hours | [control.go:89](../internal/control/control.go#L89) | The hours of the file, or those of the app |
| Change them | [control.go:153](../internal/control/control.go#L153) | The audit line has the old and the new value |
| The most targets | [control.go:533](../internal/control/control.go#L533), [agent.go:240](../internal/agent/agent.go#L240) | The agent takes the smaller number of the server and its own file |
| The command line | [run.go:136](../internal/cli/run.go#L136) | The same function as on the server |
| The table | [migrations.go:229](../internal/storage/sqlserver/migrations.go#L229) | Migration 7. The rules are one JSON text, so a new rule needs no new column |
| The page | [safety-rules.ts:185](../web/src/app/pages/safety-rules.ts#L185), [safety-rules.ts:33](../web/src/app/core/safety-rules.ts#L33) | The page draws, the second file translates between the form and the rules |
| The form of testers | [editor.ts:684](../web/src/app/pages/editor.ts#L684) | It shows the limits of the chosen environment |

**How it is proven:** the same storage tests on both stores, then the rules, the calls, the agent and the command line, then the real app. Cases and results: [scenarios §25](scenarios.md#25-safety-rules-in-the-app).

## 24. Schedules

The server starts experiments by itself. *Why* it works this way: [design §18](design.md#18-schedules-and-random-experiments).

```mermaid
flowchart LR
    W["schedules.ts<br/>page of the engineers"] --> API["api/schedules.go"]
    API --> C["control/schedules.go<br/>SaveSchedule: check, next time, store"]
    C --> P["storage.ControlStore<br/>7 methods for schedules"]
    P -. "implemented by" .- M["memory"] & Q["sqlserver"]
    L["Scheduler.Run<br/>every 10 s"] --> F["fire<br/>claim, start, write down"]
    F --> P
    F --> ST["control.Start<br/>as for a start by hand"]
    AN["messages.go<br/>planned"] --> P
```

| Step | Where | What to notice |
|---|---|---|
| The plan | [schedules.go:36](../internal/control/schedules.go#L36) | Days and times, no cron. It is stored as one JSON text |
| The next time | [schedules.go:107](../internal/control/schedules.go#L107), [schedules.go:119](../internal/control/schedules.go#L119) | It asks the calendar of the time zone, so summer time needs no code. The random moment is drawn here, once |
| What people see | [schedules.go:154](../internal/control/schedules.go#L154) | The time span, never the random moment |
| Save | [schedules.go:187](../internal/control/schedules.go#L187), [schedules.go:231](../internal/control/schedules.go#L231) | Refused now is better than skipped every week |
| The loop | [schedules.go:365](../internal/control/schedules.go#L365) | It runs on every server |
| One server wins | [control.go:927](../internal/storage/sqlserver/control.go#L927) | One UPDATE with every condition in it. For a minute, then another server may try |
| Start | [schedules.go:386](../internal/control/schedules.go#L386), [schedules.go:409](../internal/control/schedules.go#L409) | A refusal is final for this time. Any other error means "try again" |
| The same run | [schedules.go:411](../internal/control/schedules.go#L411) | The key makes a second start impossible |
| The pick | [schedules.go:481](../internal/control/schedules.go#L481) | Random, but the same for a second try |
| No way around an approval | [schedules.go:458](../internal/control/schedules.go#L458) | Who changed the experiment after it was planned? |
| Archive | [schedules.go:318](../internal/control/schedules.go#L318) | Refused while a schedule uses the experiment |
| Messages | [messages.go:182](../internal/control/messages.go#L182) | It looks at what is stored, like every other message |
| The table | [migrations.go:241](../internal/storage/sqlserver/migrations.go#L241) | Migration 8. The queue also gets the name of the schedule |
| The page | [schedules.ts:256](../web/src/app/pages/schedules.ts#L256), [schedule.ts:47](../web/src/app/core/schedule.ts#L47) | The page draws, the second file translates and checks |

**How it is proven:** the same storage tests on both stores, then the rules on a test clock, the calls, and the real app, which has to wait for the real clock. Cases and results: [scenarios §26](scenarios.md#26-schedules-and-random-experiments).

## 25. Several clusters

One server, and agents in each cluster. *Why* it works this way: [design §23](design.md#23-several-clusters).

```mermaid
flowchart LR
    J["agent.go<br/>join: where am I?"] -->|register| AP["api/agent.go<br/>rightCluster"]
    AP --> ST["control.Settings<br/>the cluster of the environment"]
    J --> W1["wiring.ClusterID"] --> K["kubernetes.ClusterID"]
    RUN["run · dry run · recovery<br/>chaosctl run · cleanup"] --> W2["wiring.Registry<br/>inCluster, before the first use"] --> K
```

| Step | Where | What to notice |
|---|---|---|
| The setting | [config.go:248](../internal/safety/config.go#L248) | Optional. Without it, everything is as before |
| What tells clusters apart | [client.go:59](../internal/plugins/injector/kubernetes/client.go#L59) | The ID of a namespace that every cluster has |
| The agent looks where it is | [agent.go:113](../internal/agent/agent.go#L113) | It registers twice: the first answer says which cluster is expected |
| It looks again | [agent.go:144](../internal/agent/agent.go#L144) | With every sign of life, because the server's settings may change after the agent started |
| Waiting doesn't help | [agent.go:66](../internal/agent/agent.go#L66) | A wrong installation ends the program. A cluster that doesn't answer only makes it wait |
| The server checks too | [agent.go:74](../internal/api/agent.go#L74) | At every register and claim, because an older agent doesn't look |
| The last check | [wiring.go:90](../internal/wiring/wiring.go#L90) | Every client that a fault or an undo uses is made here, so none gets around it |
| Only agents | [server.yaml](../deploy/helm/chaos/templates/server.yaml), [web.yaml](../deploy/helm/chaos/templates/web.yaml) | With `agent.serverUrl`, these files are empty |
| The way in | [ingress.yaml](../deploy/helm/chaos/templates/ingress.yaml), [networkpolicy.yaml](../deploy/helm/chaos/templates/networkpolicy.yaml) | An Ingress object of its own, so that you can limit who may use it |
| What Helm refuses | [config.yaml](../deploy/helm/chaos/templates/config.yaml) | Two environments without IDs, and an address without https |

**How it is proven:** real agents and a real server with a cluster that only knows its ID, then two local clusters that are connected through https ([clusters_test.go](../test/e2e/clusters_test.go)). Cases and results: [scenarios §27](scenarios.md#27-several-clusters).

## 26. Pipelines

A build starts a saved experiment on the server and waits for its result. *Why* it works this way: [design §17](design.md#17-jenkins-integration).

```mermaid
flowchart LR
    subgraph CLI["chaosctl in the build"]
        R["remote.run<br/>find · start · follow · result"]
        AB["remote.end<br/>find by key · abort · follow"]
    end
    R & AB --> C["remote.call<br/>3 tries, no redirects"]
    R & AB --> F["remote.follow<br/>live events, again after a cut"]
    C & F -->|"Bearer token"| W["api.caller"]
    W --> U["api.asUser<br/>open for pipelines?"]
    U --> S["control.Start<br/>admitPipeline"] --> Q[("queue")]
```

| Step | Where | What to notice |
|---|---|---|
| The role | [accounts.go:30](../internal/control/accounts.go#L30) | It has no rank, so every call refuses it unless it is opened by name |
| What is opened | [api.go:115](../internal/api/api.go#L115) | Seven calls. A new one stays closed until somebody decides otherwise |
| Person or pipeline | [api.go:355](../internal/api/api.go#L355) | A stolen session doesn't work as a token, nor a token as a session |
| A new token | [accounts.go:133](../internal/control/accounts.go#L133) | The old one is gone first. Only the hash is stored |
| No password | [accounts.go:101](../internal/control/accounts.go#L101) | A sign-in takes as long as with a wrong password, and always fails |
| May it start this? | [control.go:328](../internal/control/control.go#L328) | No waiting for an approval; and the last person who changed the experiment must be allowed to start it |
| Its own runs only | [control.go:352](../internal/control/control.go#L352) | |
| The command | [remote.go:317](../internal/cli/remote.go#L317) | A key is made up if none is given, so that a second try can't start a second run |
| Stopped build | [remote.go:354](../internal/cli/remote.go#L354) | The abort is sent, and the command stays until the fault is undone |
| Live events | [remote.go:200](../internal/cli/remote.go#L200) | Goes on after the last event it has seen. A connection without a sign of life is replaced |
| The result | [remote.go:259](../internal/cli/remote.go#L259) | The queue has the last word, because another agent may have ended the run |

**How it is proven:** the command against a real server with a store in memory ([remote_test.go](../internal/cli/remote_test.go)), every call of the server with the token of a pipeline ([pipelines_test.go](../internal/api/pipelines_test.go)), then builds in containers against the packaged server ([pipelines_test.go](../test/e2e/pipelines_test.go)), and the whole stage in a real Jenkins ([jenkins_test.go](../test/e2e/jenkins_test.go)). Cases and results: [scenarios §28](scenarios.md#28-pipelines).

## 27. Changes at the target during a run

Somebody deploys, deletes or drains while an experiment runs. *Why* it works this way: [design §16](design.md#16-environment-changes-during-a-run).

```mermaid
flowchart LR
    subgraph RUN["runner.go"]
        O["observe<br/>every tick"] --> WO["watchOthers"]
        V["verify"] --> WO
        WO --> OT[("others<br/>deploy · gone")]
        OT --> VE["the verdict"]
        WO -->|notes| RES["Result.Notes"]
    end
    WO -->|"plugins.ChangeWatcher"| L["changes.go<br/>look"]
    L --> RW["readWorkload<br/>replicas · template · rolling"]
    L --> LE["leaving<br/>evicted or removed"]
    RES --> R1["summary: meanwhile"] & R2["page of the run"]
```

| Step | Where | What to notice |
|---|---|---|
| The port | [plugin.go:103](../internal/plugins/plugin.go#L103) | Optional. The answer has three parts: a deploy, a deletion, and notes |
| Before the fault | [runner.go:264](../internal/runner/runner.go#L264) | If it can't look now, nothing is injected |
| What is remembered | [changes.go:36](../internal/plugins/injector/kubernetes/changes.go#L36) | Pods by UID, not by name: a StatefulSet uses its names again |
| The comparison | [changes.go:99](../internal/plugins/injector/kubernetes/changes.go#L99) | The template of the pods, not the generation: scaling is not a deploy |
| Scaling explains pods that go | [changes.go:191](../internal/plugins/injector/kubernetes/changes.go#L191) | `spare` counts them, so that the report doesn't blame somebody for each |
| Every tick | [runner.go:696](../internal/runner/runner.go#L696) | At most 5 seconds. No answer is one warning, not an end |
| The verdict | [runner.go:343](../internal/runner/runner.go#L343) | A break with a confirmed fault comes first |
| The rollback in a namespace that goes | [chaosmesh.go:378](../internal/plugins/injector/chaosmesh/chaosmesh.go#L378) | "Forbidden" is only believed while the namespace is really being deleted |

**How it is proven:** a fake cluster in which every kind of change happens ([changes_test.go](../internal/plugins/injector/kubernetes/changes_test.go)), the verdict for each ([changes_test.go](../internal/runner/changes_test.go)), then a real drain, rollout and deletion during runs ([nodes_test.go](../test/e2e/nodes_test.go), C25 and C26 in [cluster_test.go](../test/e2e/cluster_test.go)). Cases and results: K29, K30 and K44–K49 in [scenarios §3.4](scenarios.md#34-when-recovery-goes-wrong).

## 28. Disturbed connections

Five faults on one proxy, one Go type. Each fault is an entry in a table, and everything else is shared: the target, the rollback, the sweep, the watchdog. *Why* each one exists, and what a caller sees: [design §8.2](design.md#82-disturbed-connections).

```mermaid
flowchart LR
    K["kinds.go<br/>name · toxic · direction<br/>numbers with limits"] --> D["docs<br/>form of the app, chaosctl plugins"]
    K --> A["attributes<br/>check, then translate"]
    K --> N["toxicNamed<br/>one pattern for all names"]
    A --> V["ValidateParams"] & I["Inject"]
    I --> T["Toxiproxy<br/>chaos-RUN-FAULT-until-TIME"]
    T --> SW["Sweep · SweepExpired<br/>any fault finds all of them"]
    N --> SW
```

| Step | Where | What to notice |
|---|---|---|
| One fault | [kinds.go:14](../internal/plugins/injector/toxiproxy/kinds.go#L14) | A new kind is one entry. The form of the app, the checks and the clean-up follow from it |
| The five | [kinds.go:32](../internal/plugins/injector/toxiproxy/kinds.go#L32) | `timeout` loses the request, not the answer. The comment says why |
| What the form shows | [kinds.go:87](../internal/plugins/injector/toxiproxy/kinds.go#L87) | Limits and defaults come from the same numbers that are checked, so they can't differ |
| Check and translate | [kinds.go:104](../internal/plugins/injector/toxiproxy/kinds.go#L104) | A parameter of another fault is refused. So is 1.5: it would become 1 without a word |
| Read the parameters | [toxiproxy.go:63](../internal/plugins/injector/toxiproxy/toxiproxy.go#L63) | `toxicity: 0` and "not set" are different things |
| The name | [toxiproxy.go:147](../internal/plugins/injector/toxiproxy/toxiproxy.go#L147) | The pattern below it is built from the table |
| Clean up after the end time | [toxiproxy.go:319](../internal/plugins/injector/toxiproxy/toxiproxy.go#L319) | Doesn't ask which kind it is |
| What the watchdog looks at | [watchdog.go:81](../internal/cli/watchdog.go#L81) | Each platform once, however many of its faults are allowed |

**How it is proven:** what each fault sends to Toxiproxy, with defaults and units ([toxiproxy_test.go:290](../internal/plugins/injector/toxiproxy/toxiproxy_test.go#L290)), then the real effect on the callers while the fault is active ([e2e_test.go:518](../test/e2e/e2e_test.go#L518)). A test also fails if a fault has no name in the app ([wiring_test.go](../internal/wiring/wiring_test.go)). Cases and results: [scenarios §5.2](scenarios.md#52-no-answer-cut-narrow-in-pieces).
