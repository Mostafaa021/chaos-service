# 28 · The watchdog

🟥 Core + 🟧 Adapters + 🟨 Integration · Go, Docker Compose · [`internal/watchdog`](../../internal/watchdog), [`internal/cli/watchdog.go`](../../internal/cli/watchdog.go), the end time in both adapters · 30 min · [back to the guide](README.md)

## Role

Keeps the promise "no fault stays" when nobody is left to keep it: the agent, the server and the database are gone, or `chaosctl run` was killed and nobody runs `cleanup`.

If you drop it, a slow connection or a stopped container stays until an agent is back.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §13](../design.md#13-dead-man-switch) | Why an end time, and the edge cases |
| 2 | [plugin.go:155](../../internal/plugins/plugin.go#L155) | The contract: set the end time, remove what is past it |
| 3 | [runner.go:459](../../internal/runner/runner.go#L459) | How the end time is calculated |
| 4 | [toxiproxy.go:319](../../internal/plugins/injector/toxiproxy/toxiproxy.go#L319) | Everything is in the name of the toxic |
| 5 | [docker.go:370](../../internal/plugins/injector/docker/docker.go#L370) ★ | The marker, a newer run, a container that is gone |
| 6 | [watchdog.go:42](../../internal/watchdog/watchdog.go#L42) | One loop per platform; what "healthy" means |
| 7 | [watchdog.go:81](../../internal/cli/watchdog.go#L81) | What it watches: each platform once, however many of its faults are allowed |
| 8 | [docker-compose.yml](../../examples/server/docker-compose.yml) | Its rights: the Docker socket and the network of the demo services, nothing else |

## How it works

```mermaid
flowchart LR
    I["Fault with run ID<br/>and end time"] --> R{"Run undoes it<br/>at the planned end?"}
    R -- "yes, the normal case" --> D["Gone"]
    R -- "nobody is left" --> W["Watchdog, every 15 s:<br/>past its end time?"]
    W -- "no" --> W
    W -- "yes" --> N{"Container held<br/>by a newer run?"}
    N -- "no" --> D
    N -- "yes" --> M["Only the old marker goes"]
```

- **It never asks whether an agent is alive.** It would have to guess. The end time says when nobody can need the fault any more.
- **Its own container is unhealthy when it is blind**, so a watchdog that can't do its job is visible in `docker ps`.

See what it did:

```powershell
docker compose -f examples/server/docker-compose.yml logs watchdog
```

## Review checklist

- [ ] No way to touch a fault before its end time, or one that isn't ours.
- [ ] The end time is always later than the run's own rollback.
- [ ] It works without the server, the database and the rollback record.
- [ ] A failure on one target or platform doesn't stop the others.

## Metrics

None: it needs no Prometheus. Its state is `/healthz` on port 8091 inside its container, and its log.

## Code review

Findings: [review guide](README.md#code-review-findings-on-the-watchdog-cr57).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | Nobody is told when it is down itself: that is only in `docker ps` | Docker restarts it after a crash. It doesn't run in a cluster: the faults there end by themselves ([design §23.1](../design.md#231-the-deployment-in-a-cluster)). When it removed a fault, it sends a message ([31](31-messages.md)) |
| 2 | Chaos Mesh faults still stay up to 15 minutes, by their own time limit | Accepted. The same end time could be used there later ([scaling decisions](../scaling-decisions.md#9-cleanup-when-the-only-agent-is-gone)) |
| 3 | It watches the faults that the config allows. A fault type taken off the list while such a fault is active is no longer watched after a restart | Change that list only when nothing runs |
| 4 | Two environments on the same Docker computer are both looked at, so the log may name the other environment | Harmless: only the name in the log |
| 5 | Not installed in a cluster | Not needed there: only pod kill and Chaos Mesh are used, and both end without it ([design §23.1](../design.md#231-the-deployment-in-a-cluster)) |

## Tests that prove it

| Test | Proves |
|---|---|
| `watchdog_test.go` (5) | On time and not before, repeats, health, a platform that hangs, faults without an end time |
| `expire_test.go` | The end time of every target, and that a slow run still undoes its fault first |
| `toxiproxy_test.go`: `TestSweepExpired…`, `TestRollbackFindsADatedToxicWithoutUndo` | The name carries everything; other toxics stay |
| `docker_test.go`: `TestSweepExpired…` (4) | Stop and pause, a newer run, failures, a container that is gone, a run that was faster |
| `wiring_test.go`: `TestEveryFaultEndsWithoutItsAgent` | A new fault can't forget its end time |
| `cli/watchdog_test.go` | What is watched in the example configuration |
| e2e S25, S26, 22 | [Scenarios §19](../scenarios.md#19-the-watchdog) |

## Decision

**Keep.** It is small, and it is the only part that still works when everything else is gone.
