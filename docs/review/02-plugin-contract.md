# 02 · Plugin contract and registry

🟥 Core · Go interfaces · [`internal/plugins/plugin.go`](../../internal/plugins/plugin.go) · 181 lines · [back to the guide](README.md)

## Role

The **boundary between the chaos engine and the outside world.** The runner never imports Docker, Kubernetes or Toxiproxy code. It only talks to two interfaces:

- **`Injector`**: one per fault type. Finds targets, injects, rolls back, verifies, sweeps.
- **`MetricSource`**: turns a query into one number, or a typed error.

This is what lets you add a fault type (Chaos Mesh, AWS FIS…) without touching the runner, and what lets the runner be tested with fakes in milliseconds.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [plugin.go:1-9](../../internal/plugins/plugin.go#L1) | The two promises every injector makes (idempotent rollback, everything tagged with the run ID) |
| 2 | [plugin.go:23-41](../../internal/plugins/plugin.go#L23) | The opt-in label and `Target`: `Ready`, `OptedIn`, `Reason`, and `Meta` (a snapshot the plugin needs later) |
| 3 | [plugin.go:46-72](../../internal/plugins/plugin.go#L46) | `ParamDoc`: what the web app builds its form from (type, options, limits, default). `Info`: name, target kind, `UsesBlastRadius`, param docs |
| 4 | [plugin.go:74-111](../../internal/plugins/plugin.go#L74) | What a plugin can say about its fault: `ErrStillFaulty`, `ErrPlatformUnavailable`, `ErrFaultLost`, `ErrRefused`, and the optional `ActiveChecker`. `ChangeWatcher`, also optional, tells what others do to the target ([38](38-changes-during-a-run.md)) |
| 5 | [plugin.go:126-143](../../internal/plugins/plugin.go#L126) | **`Injector`**: the 8 methods |
| 6 | [plugin.go:172-183](../../internal/plugins/plugin.go#L172) | **`MetricSource`** and its 4 typed errors |
| 7 | [plugin.go:185-237](../../internal/plugins/plugin.go#L185) | Registry, and `DecodeParams` (strict, like the experiment) |

## How it works

```mermaid
classDiagram
    class Injector {
        <<interface>>
        Info() Info
        ValidateParams(params) error
        Resolve(ctx, target, params) []Target
        Inject(ctx, runID, Target, params) Undo
        Rollback(ctx, runID, Target, Undo) error
        Verify(ctx, runID, Target, Undo) error
        Sweep(ctx, runID) []string
        ManualSteps(runID, Target, Undo) string
    }
    class ActiveChecker {
        <<interface, optional>>
        CheckActive(ctx, runID, Target, Undo) error
    }
    class ChangeWatcher {
        <<interface, optional>>
        WatchChanges(ctx, target, []Target) func() Changes
    }
    class MetricSource {
        <<interface>>
        Query(ctx, expr) float64
    }
    Injector <|.. PodKill : kubernetes.pod-kill
    Injector <|.. ContainerStop : docker.container-stop
    Injector <|.. Fault : toxiproxy.* (5 faults)
    ChangeWatcher <|.. PodKill
    ActiveChecker <|.. ContainerStop
    ActiveChecker <|.. Latency
    MetricSource <|.. PrometheusClient
    Injector <|.. fakeInjector : tests
    MetricSource <|.. fakeMetrics : tests
```

When the runner calls each method:

```mermaid
sequenceDiagram
    participant A as Admission (04)
    participant R as Runner (06)
    participant I as Injector
    participant X as Rollback (03)
    A->>I: Info(), ValidateParams()
    R->>I: Resolve() → every candidate, eligible or not
    loop each selected target
        R->>I: Inject() → Undo
    end
    loop every observation tick
        R->>I: WatchChanges() if it has one: deployed, deleted, scaled?
        R->>I: CheckActive() if it has one: fault still in place?
    end
    X->>I: Rollback(Undo or nil) — idempotent, retried
    X->>I: Sweep(runID) — anything still tagged
    R->>I: Verify() until restored
    Note over R,I: if rollback fails → ManualSteps() for a human
```

The design rules hidden in the signatures:

1. **`Resolve` returns ineligible targets too**, with a `Reason`. The report can then say *why* a pod was spared ("not ready", "not opted in"), and the blast-radius code (05) decides, not the plugin.
2. **`Rollback` gets `undo` that may be `nil`.** If the CLI crashed between writing "intent" and getting the answer from `Inject`, there's no undo data. The plugin must still be able to roll back from the `Target` and run ID alone.
3. **`Verify` has two kinds of failure.** `ErrStillFaulty` means "the fault is still there after rollback", which ends the run **NeedsManualIntervention**. Any other error means "not recovered yet, keep waiting".
4. **`Sweep(runID)`** finds anything tagged with this run, even if the rollback record is lost. That's why Toxiproxy toxics are named `chaos-<runID>-latency-until-<end time>`.
5. **Metric errors are typed** so the runner treats them differently:
   - `ErrMetricsUnavailable` is retried.
   - `ErrNoData` is an error: empty is never zero.
   - `ErrBadQuery` and `ErrNotANumber` are errors.

## Review checklist

- [ ] Can every fault you plan (pod kill, latency, CPU stress, network partition, AWS FIS) be expressed with these 8 methods?
- [ ] Is `Meta map[string]string` enough as a snapshot, or will some plugin need typed data?
- [ ] Is the opt-in label name `chaos.company/enabled` what your platform team wants?
- [ ] `DecodeParams` round-trips through YAML to get strict decoding. That's simple, but numbers can change type (an int becomes a float). Is that acceptable?

## Open points

None found here. The contract was the part changed least during the live runs.

> **Update 2026-12-11** (gaps G3 and G4, [README](README.md#gaps-from-the-scenario-catalogue-g1g4)): two error kinds and one optional interface were added.
> - `ErrPlatformUnavailable`: from `Verify` or `CheckActive` when the platform can't be asked.
> - `ErrFaultLost`: from `CheckActive` when the fault vanished without a rollback.
> - `ErrRefused` (2026-12-24): from `Inject` when the platform protects the target, for example with a disruption budget. Nothing was changed there.
> - `ActiveChecker`: implemented by faults that can vanish on their own (Toxiproxy, Docker).
>
> Existing plugins keep working without changes: the interface is optional.

> **Update 2026-12-23** ([28](28-watchdog.md)): a third optional interface, `Expirer`. A fault that would stay by itself (Toxiproxy, Docker) gets an end time before it is injected, and the plugin can remove everything past it without a record. A new plugin needs it too, unless its fault ends by itself.

## Tests that prove it

No test of its own: it is interfaces plus a map. It is proven by compiling **4 real implementations** (3 injectors and Prometheus) and **3 fakes** (runner and rollback tests) against it.

## Decision

**Keep. Mandatory.** Without it, adapters leak into the runner and you can't test the runner with fakes. The agent of Phase 2 uses the same interfaces: it has the plugins compiled in and talks to the server in JSON over HTTP ([21](21-agent.md)).
