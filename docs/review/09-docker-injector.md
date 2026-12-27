# 09 · Docker container-stop injector

🟧 Adapter · Go, `moby/moby/client` · [`internal/plugins/injector/docker`](../../internal/plugins/injector/docker) · 484 lines · [back to the guide](README.md)

## Role

Fault type `docker.container-stop`: **stop or freeze containers** picked by label, then bring them back on rollback. Two modes test two different failures:

| Mode | What happens | What it tests |
|---|---|---|
| `stop` | The process exits; connections are refused at once | "A replica crashed": do callers fail over to the other replica? |
| `pause` | The process is frozen; connections **hang** | "A replica is stuck": do callers have timeouts? (Usually the harder case) |

It's what the test lab uses for every container fault. For real applications it matters only if they run on plain Docker or Compose (VMs, on-prem). On Kubernetes, use [10 pod-kill](10-kubernetes-injector.md).

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [docker.go:32-120](../../internal/plugins/injector/docker/docker.go#L32) | A small `API` interface (containers + run markers) and a **lazy** connection: no Docker needed unless this fault is used. The marker volume name and labels |
| 2 | [docker.go:122-161](../../internal/plugins/injector/docker/docker.go#L122) | Params: `mode`, `stopTimeoutSec` (default **0** = kill at once, like a crash) |
| 3 | [docker.go:163-197](../../internal/plugins/injector/docker/docker.go#L163) | `Resolve`: containers matching the selector labels; ready = running and healthy; opted in = label `chaos.company/enabled=true` |
| 4 | [docker.go:199-224](../../internal/plugins/injector/docker/docker.go#L199) | `Inject`: create the run marker, **then** stop or pause |
| 5 | [docker.go:228-339](../../internal/plugins/injector/docker/docker.go#L228) | `Rollback` (from whatever state it's in now, then remove the marker), `CheckActive` (started or removed by someone mid-run = lost fault) and `Verify` (marker present = our fault; gone = the service crashed; daemon unreachable = unknown) |
| 6 | [docker.go:343-428](../../internal/plugins/injector/docker/docker.go#L343) | `Sweep` from the markers alone; manual steps |
| 7 | [engine.go](../../internal/plugins/injector/docker/engine.go) | The real Docker client behind the interface |

## How it works

```mermaid
sequenceDiagram
    participant C as chaosctl
    participant D as Docker Engine
    participant A as inventory-1 (Java)
    participant B as inventory-2 (Java)
    C->>D: list containers with label service=inventory
    D-->>C: inventory-1 running/healthy, inventory-2 running/healthy (both opted in)
    Note over C: blast radius 50%, keep 1 → pick inventory-2
    C->>D: create marker volume chaos-RUN-inventory-2 (labelled with the run ID)
    C->>D: stop inventory-2 (timeout 0 → SIGKILL)
    Note over A: carries all traffic for 45s
    C->>D: inspect inventory-2 → exited → start, then remove the marker
    loop until healthy or recovery.within
        C->>D: inspect → starting… → healthy
    end
```

Rollback looks at the **current** state, not at what was injected, so it is idempotent and works with `undo == nil`:

| Current state | Rollback does |
|---|---|
| running | nothing |
| paused | unpause |
| exited, created, dead… | start |

In every case it then removes this run's marker. If the container carries only **another** run's marker, it does nothing.

The marker also carries the end time of the fault (`chaos.company/until`). After it, the [watchdog](28-watchdog.md) does the same from the marker alone.

Verify:

| Current state | Means |
|---|---|
| running and healthy (or no healthcheck) | restored |
| running, health `starting` | not yet, keep waiting |
| paused, or down with our marker still there | **`ErrStillFaulty`** → NeedsManualIntervention |
| down, and our marker is gone | the fault was undone and the service crashed → not recovered → Failed |
| the Docker daemon can't be reached | `ErrPlatformUnavailable` → Inconclusive |

## Review checklist

- [ ] The default `stopTimeoutSec: 0` kills at once. Is "crash" the default you want, or a graceful stop (e.g. 10s)? Both are useful; the default decides what most teams test.
- [ ] Opt-in is a label on each **container**. In Compose that means the service definition must carry `chaos.company/enabled: "true"`. Is that acceptable for teams that use Docker?
- [ ] chaosctl needs access to the Docker socket, which is root-equivalent on that host. Who runs it where?

> **Added in Phase 2:** a rollback or `Verify` that finds only **another** run's marker on the container leaves it alone ([`markersOn`](../../internal/plugins/injector/docker/docker.go#L100)). An agent that lost its run may come back late, when a newer run holds the same container. Proof: `TestLateRollbackLeavesAnotherRunsFaultAlone`.

## Open points


> **Fixed on 2026-12-11.** Every point below is fixed. How, and the test that proves it: [Open points and fixes](README.md#open-points-and-fixes). Gaps G3 and G4 were also fixed in this file: [Gaps G1–G4](README.md#gaps-from-the-scenario-catalogue-g1g4).

1. **No sweep.** Docker can't add a label to an existing container, so a stopped container can't be tagged with the run ID. If the rollback record is lost too, nothing finds the stopped container automatically (was the no-op `Sweep`, now [docker.go:342](../../internal/plugins/injector/docker/docker.go#L342)). *Low: the record is the primary mechanism, and this is lab-only today.*
2. **A crash after restart ends NeedsManualIntervention.** If the container starts on rollback and then exits again (a crash loop), `Verify` returns `ErrStillFaulty` and the run ends with exit 4 ("page someone"), not exit 1 ("the service has a problem"). The container really is down, so paging may be right, but the fault itself was undone. *A design choice for you.*

## Tests that prove it

| Test | Proves |
|---|---|
| `TestResolveEligibility` | Opt-in, running, health → eligible or not, with reasons |
| `TestStopAndPauseRollback` | Both modes inject and roll back from any state |
| `TestValidateParams` | Bad mode, bad timeout |
| `TestSweepRestoresFromRunIDAlone` | The markers are enough to restore every container of a run |
| `TestCrashAfterRestartIsNotStillFaulty` | A crash after rollback's restart is a failed recovery, not a stuck fault |
| `TestVerifyTellsUnreachableFromGone` | An unreachable daemon is "unknown"; a removed container is an error (G3) |
| `TestCheckActiveNoticesRestartedContainer` | A container started by someone mid-run is noticed (G4) |
| `TestLateRollbackLeavesAnotherRunsFaultAlone` | A late rollback doesn't undo a newer run's fault |
| e2e 04–06 | Stop 1 of 2 replicas on Java, .NET, Node.js → Passed, 1 running during the fault, 2 after |
| e2e 07 | Pause 1 of 2 on Go → Failed (callers hang), unpaused after |
| e2e 08, 11 | Single replica → Skipped; container not opted in → Rejected |
| e2e 18, 19 | Cleanup without a record, from the markers; a fault lost mid-run → Inconclusive |

## Decision

**Keep.** It is needed by the test lab and the e2e suite. For real use it is optional: only for applications on plain Docker.
