# 15 · Example experiments and config

🟦 Test lab + templates · YAML · [`examples/experiments`](../../examples/experiments), [`examples/mesh/chaosctl.yaml`](../../examples/mesh/chaosctl.yaml) · 11 + 1 files · [back to the guide](README.md)

## Role

Two kinds of files:

- **`chaosctl.yaml`**: the environments and guardrails file ([04](04-safety.md)). It defines the `mesh` environment for the lab, plus a `staging` environment that shows what a real one looks like (the lab never uses it). The server example has its own copy with ready-made health checks: [examples/server/chaosctl.yaml](../../examples/server/chaosctl.yaml) ([22](22-server-packaging.md)).
- **Experiments**: the files the e2e suite runs. Each one is a deliberate case: one expected to pass, one expected to fail, and several broken or forbidden on purpose. They are also **the best templates** for teams writing real experiments.

## Read in this order

| Step | File | What to look at |
|---|---|---|
| 1 | [chaosctl.yaml](../../examples/mesh/chaosctl.yaml) | `mesh` (Prometheus, Toxiproxy with the opted-in proxy list, Docker) and `staging` (Kubernetes contexts); guardrails 10m / 50 % / 3 targets / 7 faults |
| 2 | [mesh-payments-latency.yaml](../../examples/experiments/mesh-payments-latency.yaml) | The fullest example: steady state, abort rule, recovery |
| 3 | [mesh-inventory-stop.yaml](../../examples/experiments/mesh-inventory-stop.yaml) | A replica fault with blast radius, and the comment explaining `max: 0.10` |
| 4 | [kubernetes-pod-kill.yaml](../../examples/experiments/kubernetes-pod-kill.yaml) | **The template for real use on staging** |
| 5 | The rest | Skim: each one exists for one scenario (table below) |

## How it works

Every lab experiment measures the same thing: the **gateway's 5xx rate** over 30s. That's what a user would see.

```
(sum(rate(demo_http_requests_total{service="gateway",code=~"5.."}[30s])) or vector(0))
  / sum(rate(demo_http_requests_total{service="gateway"}[30s]))
```

The `or vector(0)` matters: with no errors at all, the numerator has no series, and the division would return *no data*. With it, zero errors is a real 0, while *no traffic at all* still returns no data and correctly fails the pre-check.

| File | Fault | Expected | Scenario | What it proves |
|---|---|---|---|---|
| `mesh-reviews-latency` | +1000 ms ± 100 on **optional** reviews | **Passed** | 02, 09, 13, 14 | Fallbacks work: a slow optional dependency doesn't hurt users |
| `mesh-payments-latency` | +2000 ms on **critical** payments | **Failed** (abort rule) | 01, 03, 15 | A real resilience gap is caught and the run stops early |
| `mesh-payments-no-answer` | **critical** payments never answers | **Failed** (abort rule) | 24 | `orders` stops waiting after 1.2 s, but can't work without the answer |
| `mesh-reviews-cut` | connections to **optional** reviews cut | **Passed** | 25, 22 | Callers fall back at once |
| `mesh-payments-narrow-line` | 1 KB per second to payments | **Passed** | 26 | A little slower is still fine |
| `mesh-payments-small-pieces` | answers of payments in pieces of 20 bytes | **Failed** | 27 | Slow without one error: only the check of the response time finds it |
| `mesh-inventory-stop` | stop 1 of 2 (Java) | Passed | 04 | Failover on Java |
| `mesh-orders-stop` | stop 1 of 2 (.NET) | Passed | 05 | Failover on .NET |
| `mesh-catalog-stop` | stop 1 of 2 (Node.js) | Passed | 06 | Failover on Node.js |
| `mesh-pricing-pause` | **pause** 1 of 2 (Go) | **Failed** | 07 | A frozen replica is worse than a dead one: callers wait for their timeout |
| `mesh-payments-stop` | stop, single replica | Skipped | 08, 16 | `minHealthyRemaining` refuses to take a service down |
| `mesh-no-data` | latency, with a query matching nothing | Error | 10 | Empty is never zero |
| `mesh-gateway-stop` | stop the gateway | Rejected | 11 | Not opted in → never touched |
| `mesh-too-long` | 1h duration | Rejected | 12 | Guardrails |
| `kubernetes-pod-kill` | pod kill on staging | (not run by the suite) | none | Template; pod kill itself was proven on kind ([10](10-kubernetes-injector.md)) |

## Review checklist

- [ ] The three replica-stop experiments allow **10 %** errors, the others **1–5 %**. The reason is the harness (Toxiproxy), not chaosctl ([design §32.6](../design.md)). Is the comment in each file clear enough that nobody copies 10 % into a real experiment without thinking?
- [ ] Is "gateway 5xx rate" the right default hypothesis for real teams, or should the template also include a latency check (p99)?
- [ ] Guardrails: 10 minutes, 50 %, 3 targets. Right for staging?

## Open points

1. ~~If steady-state checks get a `for:`, the replica-stop experiments could go back to 5 %.~~ **Settled:** `for:` exists ([06 open point 2](06-runner.md#open-points)), but they keep 10 %. A `[30s]` rate window already spreads a short blip over about 30 s, so `for` can't remove it.

## Tests that prove it

`chaosctl validate examples/experiments/*.yaml` accepts every file except `mesh-too-long`, which is rejected by the guardrail on purpose. The e2e suite runs every `mesh-*` file.

## Decision

**Keep.** The `mesh-*` files and the `mesh` environment move with the lab ([14](14-demo-mesh.md)). Keep `kubernetes-pod-kill.yaml` and the `staging` part of the config in the core project, as templates for teams.
