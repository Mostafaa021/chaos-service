# internal: the program itself

[← Start page](../README.md) · [All main folders](../README.md#learn-the-code-folder-by-folder)

## What it is for

All the Go code behind `chaosctl`, in small packages. (`internal` is a rule of Go: no other project can use this code, so it can change freely.)

```mermaid
flowchart LR
    CLI["cli<br/>commands"] --> CORE
    API["api → control<br/>chaos server"] -. "HTTP: agentproto" .- AG["agent"]
    AG --> CORE["runner<br/>steps of an experiment"]
    CORE --> S["blast<br/>how much is hit"]
    CORE --> RB["rollback<br/>undo"]
    CORE --> P["plugins<br/>faults · metrics · traffic"]
    CLI & API --> SF["safety<br/>is it allowed?"]
    WD["watchdog"] --> P
    API --> ST[("storage")]
    CLI --> ST
```

## The folders, in reading order

| # | Folder | What it is for | Open first | Ask in a review |
|---|---|---|---|---|
| 1 | [experiment](experiment) | What an experiment is: reads the YAML, fills in defaults, refuses mistakes | [model.go](experiment/model.go) | Is a misspelled field refused, not ignored? |
| 2 | [plugins](plugins) | The contracts for faults, metrics and traffic | [plugin.go](plugins/plugin.go) | Can `Rollback` run twice without harm? |
| 3 | [rollback](rollback) | Writes down what will be broken, and undoes it | [record.go](rollback/record.go) | Is the note saved **before** the fault? |
| 4 | [storage](storage) | The contract for the database, and its providers | [storage.go](storage/storage.go) | Does no core package import a provider? |
| 5 | [safety](safety) | The settings file, the limits, the checks before a run | [admission.go](safety/admission.go) | Is something that isn't mentioned refused? |
| 6 | [blast](blast) | Picks which copies of a service are hit | [select.go](blast/select.go) | Are enough healthy copies always left? |
| 7 | [runner](runner) | **The heart:** runs one experiment from start to end | [runner.go](runner/runner.go) | Is there any way out that skips the rollback? |
| 8 | [report](report) | The result as text, JSON and JUnit | [report.go](report/report.go) | Does each result give a clear reason? |
| 9 | [wiring](wiring) | Connects the real faults, metrics and traffic with the core | [wiring.go](wiring/wiring.go) | Is a new fault added here, and only here? |
| 10 | [cli](cli) | The commands of `chaosctl` | [run.go](cli/run.go) | Is the exit code right? Pipelines depend on it |
| 11 | [control](control) | The rules of the server: queue, accounts, teams, schedules | [control.go](control/control.go) | Can two agents ever own the same run? |
| 12 | [api](api) | The HTTP side of the server | [api.go](api/api.go), `Handler` | Does each address check a role? |
| 13 | [agentproto](agentproto) | The messages between server and agent | [proto.go](agentproto/proto.go) | Does each message about a run carry its token? |
| 14 | [agent](agent) | Runs experiments next to the services | [agent.go](agent/agent.go) | Does it let go before another agent takes over? |
| 15 | [recovery](recovery) | Cleans up a run whose process died | [recovery.go](recovery/recovery.go) | Is the target itself checked at the end? |
| 16 | [watchdog](watchdog) | Removes faults that nobody undid | [watchdog.go](watchdog/watchdog.go) | Does it wait until the end time has passed? |
| 17 | [notify](notify) | Messages to people, for example in Microsoft Teams | [notify.go](notify/notify.go) | Can a slow receiver hold up a run? |

With only one hour, read number 7. Its steps are: `PreCheck` → `Injecting` → `Observing` → `RollingBack` → `Verifying` → result.

**What can be exchanged** is in the subfolders of `plugins` and `storage`:

| Folder | What it does |
|---|---|
| [plugins/injector/toxiproxy](plugins/injector/toxiproxy) | Disturbs a connection. **The simplest fault: read this one first** |
| [plugins/injector/docker](plugins/injector/docker) | Stops or freezes a container |
| [plugins/injector/kubernetes](plugins/injector/kubernetes) | Kills a pod |
| [plugins/injector/chaosmesh](plugins/injector/chaosmesh) | Network, name lookup, CPU and memory faults on pods |
| [plugins/metrics/prometheus](plugins/metrics/prometheus) | Asks for a measurement. "No answer" is an error, never a zero |
| [plugins/load/k6](plugins/load/k6) | Sends extra traffic |
| [storage/file](storage/file), [storage/sqlserver](storage/sqlserver) | Keep the data in files, or in SQL Server |
| [storage/memory](storage/memory), [storage/storagetest](storage/storagetest) | For tests: a storage in memory, and the tests that every provider must pass |

## Trace one experiment

**From the command line.** Open the files side by side and follow the calls:

1. `runExperiment` in [cli/run.go](cli/run.go). It calls everything below, in this order.
2. `LoadConfig` in [safety/config.go](safety/config.go) and `LoadFile` in [experiment/load.go](experiment/load.go): read the settings and the experiment.
3. `Registry` in [wiring/wiring.go](wiring/wiring.go): build the faults.
4. `Admit` and `AcquireLock` in [safety/admission.go](safety/admission.go): is it allowed, and is the target free?
5. `execute` in [runner/runner.go](runner/runner.go): `precheck`, then `Select` in [blast/select.go](blast/select.go), then `inject`, `observe`, the rollback, and `verify`.
6. Inside `inject`: `AddIntent` in [rollback/record.go](rollback/record.go) comes first, then `Inject` of the fault, for example in [toxiproxy.go](plugins/injector/toxiproxy/toxiproxy.go).
7. `Run` in [rollback/executor.go](rollback/executor.go) undoes it.
8. `Summary` in [report/report.go](report/report.go) says how it went.

**From the web app.** Only the beginning and the end differ:

1. `startRun` in [api/api.go](api/api.go) receives the click.
2. `Start` in [control/control.go](control/control.go) checks it and puts it into the queue.
3. `work` in [agent/agent.go](agent/agent.go) asks for a run, and `Claim` in `control.go` gives it to exactly one agent.
4. `execute` in `agent.go` starts the same runner as step 5 above.
5. The events go back to the server, and `streamEvents` in `api.go` sends them to the browser.

**When something dies:** the lease of the agent runs out, another agent gets the run and only undoes it (`recover` in `agent.go`, then [recovery](recovery/recovery.go)). If nobody is left, the [watchdog](watchdog/watchdog.go) removes the fault.

## Review a change here

1. Find the folder in the table above and read its file under "Open first".
2. Read the test names next to the code: each says what it proves. Is there one for the change?
3. Check the question of that folder.
4. Check the two rules for all: the core never imports a real tool (`wiring` connects the faults, the metrics and the traffic, `cli` the storage), and everything that is broken can be undone after a crash.

```powershell
go test ./internal/...
go test ./internal/runner/
```

Tests that need SQL Server, k6 or Helm skip themselves when it is missing.

More: [code walkthrough](../docs/code-walkthrough.md), line by line · [review guide](../docs/review/README.md), one file per component
