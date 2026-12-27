# 14 · Demo mesh: the four-stack test lab

🟦 Test lab (dummy, never deployed) · Go, .NET 10, Java 25, Node 24, Docker Compose, Toxiproxy 2.12, Prometheus 3.5 · [`examples/mesh`](../../examples/mesh) · [back to the guide](README.md)

## Role

A **fake microservice system to aim chaos at**, so chaosctl can be proven end to end without touching a real application. The 10 services are **mocks**: in your environment or cluster, [your actual services replace them](../components.md#from-the-mock-services-to-your-own). It has:

- **10 services, 14 containers.** catalog, pricing, inventory and orders run 2 replicas each.
- **Four stacks**, to prove chaosctl doesn't care what a service is written in. It only sees containers, proxies and metrics.
- **A load generator** at 30 requests/s, so metrics are never empty.
- **Toxiproxy** in front of every service that gets called, so latency can be injected on any dependency.
- **Prometheus**, scraping every container every 5s.

Nothing here ships. It is the stand-in for "a real application" in [components §6](../components.md#6-dummies-and-test-doubles). The deeper explanation is in [code-walkthrough §8](../code-walkthrough.md) and [design §32](../design.md).

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [CONTRACT.md](../../examples/mesh/CONTRACT.md) | **The spec every stack implements**: env vars, `/work`, critical `!` vs optional `?` downstreams, metric names, labels and buckets |
| 2 | [docker-compose.yml:1-60](../../examples/mesh/docker-compose.yml#L1) | The call graph table, and one anchor per stack (one `build:` per stack, [design §32.8](../design.md#328-phase-3-lab-k6-and-chaos-mesh)); every service opted in via `x-common` |
| 3 | [docker-compose.yml:61-150](../../examples/mesh/docker-compose.yml#L61) | Each service: its stack, replicas and `DOWNSTREAMS` (all through `toxiproxy:200xx`); **gateway is not opted in on purpose** |
| 4 | [docker-compose.yml:152-169](../../examples/mesh/docker-compose.yml#L152) | Toxiproxy's two settings that matter (below) |
| 5 | [svc-go/main.go](../../examples/mesh/svc-go/main.go) | The reference implementation; also the load generator (`MODE=loadgen`) |
| 6 | [svc-dotnet/Program.cs](../../examples/mesh/svc-dotnet/Program.cs), [svc-java/…/Main.java](../../examples/mesh/svc-java/src/main/java/demo/Main.java), [svc-node/server.js](../../examples/mesh/svc-node/server.js) | The same contract in the other three stacks. Compare the downstream call and the SIGTERM handling |
| 7 | [toxiproxy.json](../../examples/mesh/toxiproxy.json), [prometheus.yml](../../examples/mesh/prometheus.yml) | One proxy per called service; scrape config |

## How it works

```mermaid
flowchart LR
    LG["loadgen (Go)<br/>30 req/s"] --> GW["gateway (Go)<br/>NOT opted in"]
    GW -- "!" --> U["users (.NET)"]
    GW -- "!" --> CA["catalog ×2 (Node)"]
    GW -- "!" --> OR["orders ×2 (.NET)"]
    GW -- "?" --> RV["reviews (Node)"]
    CA -- "!" --> PR["pricing ×2 (Go)"]
    CA -- "!" --> IN["inventory ×2 (Java)"]
    CA -- "?" --> RV
    PR -- "?" --> U
    PR -- "?" --> IN
    IN -- "?" --> SH["shipping (.NET)"]
    OR -- "!" --> PA["payments (Java)"]
    OR -- "!" --> IN
    OR -- "!" --> SH
    OR -- "?" --> NO["notifications (Go)"]
    OR -- "?" --> RV
    PA -- "!" --> U
    PA -- "?" --> NO
    PA -- "?" --> RV
    U -- "?" --> NO
    SH -- "?" --> NO
    RV -- "?" --> U
    classDef go fill:#e0f7fa,stroke:#00838f
    classDef dotnet fill:#ede7f6,stroke:#5e35b1
    classDef java fill:#fff3e0,stroke:#ef6c00
    classDef node fill:#e8f5e9,stroke:#2e7d32
    class LG,GW,PR,NO go
    class U,OR,SH dotnet
    class IN,PA java
    class CA,RV node
```

`!` = critical: if the call fails, the caller returns 503. `?` = optional: if it fails, the caller falls back and still answers 200. Every arrow goes through Toxiproxy, so every arrow can be slowed down.

What every stack must do the same way (from the contract), and why chaosctl cares:

| Rule | Why it matters for chaos |
|---|---|
| Identical metric names, labels and histogram buckets | One PromQL query works whatever the stack; Prometheus can't tell them apart |
| **A new TCP connection per downstream call** (no keep-alive) | Toxiproxy re-resolves DNS on each connection, so traffic spreads over both replicas. With keep-alive, a caller could stick to one replica |
| A per-call timeout (`UPSTREAM_TIMEOUT`) | A paused replica must turn into a timeout, not a hang forever |
| Exit promptly on SIGTERM | `docker stop` and rollback timings stay predictable. Node as PID 1 ignores SIGTERM unless handled |
| `demo_service_info{stack=…}` | The e2e suite checks each service runs on the stack it should |

The two Toxiproxy settings, each found by measuring a failure ([design §32.6](../design.md)):

| Setting | Problem without it |
|---|---|
| `LOG_LEVEL: error` | Toxiproxy logged ~600 connections/s, saturated a CPU, and caused a 2.8 % error rate **with no fault injected** |
| `sysctls: net.ipv4.tcp_syn_retries: "1"` | Toxiproxy dials upstreams synchronously. A dial to a just-stopped replica hung > 60s and froze the whole proxy, so stopping 1 of 2 replicas caused a 50–60 % outage |

Measured per stack:

| Stack | Memory | `docker stop` | start → healthy |
|---|---|---|---|
| Go | ~9 MiB | 2.1 s | ~7 s |
| .NET 10 | ~25 MiB | 3.0 s | ~7 s |
| Java 25 | ~83 MiB | 2.3 s | ~8.5 s |
| Node 24 | ~27 MiB | 1.9 s | ~7 s |

## Review checklist

- [ ] Do the four stacks cover the stacks your company actually runs? (Python is the obvious next one.)
- [ ] Each implementation is about 200–270 lines. Read **one** non-Go version against CONTRACT.md rather than all three.
- [ ] Is the mesh a fair stand-in for your real services? Real services use connection pools (keep-alive), retries and circuit breakers, which make faults behave differently.

## Open points

None for chaosctl. Remember that the Toxiproxy settings are **test-lab** settings: they say nothing about how chaosctl behaves against real applications.

## Tests that prove it

e2e scenario 00 checks, through Prometheus, that each service runs on its stack, exposes the 14 histogram buckets, serves traffic, and that **all 12 cross-stack pairs** carry successful calls. Scenarios 04–07 run one container fault per stack.

## Decision

**Keep, and move to a separate project** (`chaos-lab`, see [components §5](../components.md#5-what-should-become-separate-projects)). It is the only proof that chaosctl works without a real application. It pulls in four toolchains the product doesn't need, and teams can also use it to learn chaos safely.
