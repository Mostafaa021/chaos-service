# Checking Prometheus and running queries

chaosctl decides every verdict from Prometheus numbers. Before you trust a verdict, or write a new experiment, look at the same numbers yourself. This page shows four ways, from the quickest to the most scriptable.

| Where | Prometheus URL | Started by |
|---|---|---|
| Demo mesh (Docker Compose) | <http://localhost:9090> | `docker compose -f examples/mesh/docker-compose.yml up -d --wait` |
| kind cluster | <http://localhost:19090> | [examples/kubernetes/prometheus.yaml](../examples/kubernetes/prometheus.yaml) (see [design §32.7](design.md#327-kubernetes-on-kind)) |
| A real environment | `environments.<name>.prometheus.url` in your `chaosctl.yaml` | Your monitoring team |

```mermaid
flowchart LR
    S["services<br/>/metrics"] -- "scraped every 5s" --> P["Prometheus"]
    P --> UI["1. Web UI<br/>localhost:9090"]
    P --> Q["2. chaosctl query"]
    P --> API["3. HTTP API<br/>curl / scripts"]
    P --> R["4. chaosctl run<br/>(pre-check, observe, verify)"]
```

---

## 1. The web UI (look around)

Open <http://localhost:9090> in a browser.

1. **Status → Target health** first. Every target must be **UP**. On the mesh there are 14 targets (one per service container) in job `demo-mesh`. A target that is DOWN gives no data, and chaosctl then ends a run with **Error** before injecting anything.
2. **Query** tab: type an expression, press **Execute**. **Table** shows the value now; **Graph** shows it over time. Use Graph with a range of 15 min to see what an experiment did.
3. Start typing a metric name (`demo_`) to see every metric with autocomplete.

## 2. `chaosctl query` (check an experiment's queries)

Runs each steady-state query of an experiment **once**, against the Prometheus of the experiment's environment, with the same rules as a run. It injects nothing.

```powershell
go run ./cmd/chaosctl query examples/experiments/mesh-reviews-latency.yaml --config examples/mesh/chaosctl.yaml
```

```text
prometheus http://localhost:9090 · env mesh · 05:45:15

CHECK                VALUE              BOUNDS    RESULT
gateway-error-rate   0                  max 0.01  ok
gateway-p99-seconds  1.765312499999999  max 2     ok
```

An ad-hoc expression needs `--env`:

```powershell
go run ./cmd/chaosctl query --env mesh --promql "sum by (service) (rate(demo_http_requests_total[1m]))" --config examples/mesh/chaosctl.yaml
```

| Exit | Meaning | What a run would do |
|---|---|---|
| 0 | Every check returned data and is within bounds | Pass the pre-check |
| 1 | A check is out of bounds | **Skipped**: "already unhealthy" |
| 3 | A query failed or returned **no data** | **Error**: nothing injected |

Run it before committing a new experiment. It catches a typo in a metric name (`NO DATA`) in one second, instead of at the next pipeline run.

## 3. The HTTP API (scripts)

Every UI query is a call to `/api/v1/query`. This is also what chaosctl calls.

```powershell
curl.exe -s "http://localhost:9090/api/v1/query" --data-urlencode "query=sum(rate(demo_http_requests_total{service=\"gateway\"}[1m]))"
```

```json
{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1765424715.3,"29.5"]}]}}
```

Useful endpoints:

| Endpoint | Answers |
|---|---|
| `/api/v1/query?query=…` | The value now |
| `/api/v1/query_range?query=…&start=…&end=…&step=15s` | Values over a time range (what the Graph tab draws) |
| `/api/v1/targets` | Which targets are up |
| `/api/v1/series?match[]=demo_http_requests_total` | Which series exist, with all their labels |
| `/api/v1/label/code/values` | Every value of one label (here: `200`, `500`, `503`) |

An empty `result: []` means **no data**. It is not zero: see [the trap below](#the-one-trap-no-data-is-not-zero).

## 4. Watch a run live

Keep the Graph tab open on the experiment's query while `chaosctl run` is going. The run prints every sample it takes (`error-rate = 0.002 (max 0.01) ok`), so you can compare both.

For a run that already finished, every sample is in its report: `chaosctl report RUN_ID` prints the JSON, with each phase's samples, min, max and gaps.

---

## The demo mesh's metrics

Every service, in every stack, exposes the same metrics ([CONTRACT.md](../examples/mesh/CONTRACT.md)):

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `demo_http_requests_total` | counter | `service`, `code` (`200`, `500`, `503`) | Requests served |
| `demo_http_request_duration_seconds_bucket` | histogram (14 buckets) | `service`, `le` | How long requests took |
| `demo_downstream_calls_total` | counter | `service`, `downstream`, `outcome` (`ok`, `error`, `timeout`, `fallback`) | Calls to other services, by result |
| `demo_service_info` | gauge (always 1) | `service`, `stack`, `runtime` | Which stack runs each service |

### Queries worth knowing

| Question | PromQL |
|---|---|
| Requests per second, per service | `sum by (service) (rate(demo_http_requests_total[1m]))` |
| Gateway error rate (what the experiments check) | `(sum(rate(demo_http_requests_total{service="gateway",code=~"5.."}[30s])) or vector(0)) / sum(rate(demo_http_requests_total{service="gateway"}[30s]))` |
| Gateway p99 latency, seconds | `histogram_quantile(0.99, sum by (le) (rate(demo_http_request_duration_seconds_bucket{service="gateway"}[30s])))` |
| Which calls are failing or falling back | `sum by (service, downstream, outcome) (rate(demo_downstream_calls_total{outcome!="ok"}[1m])) > 0` |
| How callers of `payments` end: `timeout` = they waited until their limit, `error` = cut or failed | `sum by (outcome) (rate(demo_downstream_calls_total{downstream="payments"}[20s]))` |
| How often callers do without `reviews` | `sum(rate(demo_downstream_calls_total{downstream="reviews",outcome="fallback"}[20s])) or vector(0)` |
| The slowest 1 % of `orders`: rises when `payments` is slow, narrow or in pieces, also without errors | `histogram_quantile(0.99, sum by (le) (rate(demo_http_request_duration_seconds_bucket{service="orders"}[20s])))` |
| Which stack runs each service | `max by (service, stack) (demo_service_info)` |
| Is every target up? | `up == 0` (empty = all up) |
| Containers per service that are scraped | `count by (service) (demo_service_info)` |

On kind the 10 services have the same names, so the queries are the same. The small demo there is `payment-service`: replace `service="gateway"` with `service="payment-service"`.

### The cluster

The environment `cluster` has a Prometheus of its own, on the kind node. It scrapes every pod of the 10 services and `payment-service`, every 2 s, and adds the label `pod`. The checks of the Chaos Mesh experiments, and how to run one by hand:

| Check | PromQL |
|---|---|
| Requests per second that arrive | `sum(rate(demo_http_requests_total{service="payment-service"}[30s]))` |
| The same per pod: a pod that is cut off drops to 0 | `sum by (instance) (rate(demo_http_requests_total{service="payment-service"}[30s]))` |
| Error rate | `(sum(rate(demo_http_requests_total{service="payment-service",code=~"5.."}[30s])) or vector(0)) / sum(rate(demo_http_requests_total{service="payment-service"}[30s]))` |

```powershell
docker exec chaos-control-plane curl -s -G localhost:30090/api/v1/query --data-urlencode 'query=sum(rate(demo_http_requests_total[30s]))'
```

For the 10 services, what one copy sees of its callers and what it calls:

| Question | PromQL |
|---|---|
| Is `orders` slow because of `payments`? Compare the slowest 1 % | `histogram_quantile(0.99, sum by (service, le) (rate(demo_http_request_duration_seconds_bucket{service=~"orders\|shipping"}[30s])))` |
| Which copy fails to reach `pricing`? | `sum by (pod, outcome) (rate(demo_downstream_calls_total{downstream="pricing",outcome!="ok"}[30s]))` |

**A service's own metrics don't show its slow network.** The service measures its own work, and the delay comes after that. What shows is less traffic, because callers give up, and the time of the services that call it. The end-to-end suite therefore also measures response times from outside the pod.

### Extra traffic

An experiment with extra traffic ([design §15](design.md#15-load-generation-edge-cases)) shows k6's own numbers in the live view and the report. They don't go to Prometheus. What arrived is counted by the service that got it, together with the normal 30 requests per second:

| Question | PromQL |
|---|---|
| How much arrives at the gateway? | `sum(rate(demo_http_requests_total{service="gateway"}[10s]))` |
| Does the gateway still answer without errors? | `(sum(rate(demo_http_requests_total{service="gateway",code=~"5.."}[30s])) or vector(0)) / sum(rate(demo_http_requests_total{service="gateway"}[30s]))` |
| Does the rush reach the services behind it? | `sum by (service) (rate(demo_http_requests_total[10s]))` |

```powershell
bin/chaosctl query --config examples/mesh/chaosctl.yaml --env mesh --promql 'sum(rate(demo_http_requests_total{service=\"gateway\"}[10s]))'
```

A search for the traffic limit ([design §15.9](design.md#159-how-much-traffic-it-can-take)) uses the same queries to judge each step. They look back 30 seconds, which is why the first 30 seconds of a step don't count. To follow one by hand, watch these while it runs:

| Question | PromQL |
|---|---|
| Which step is it at? (minus the usual 30) | `sum(rate(demo_http_requests_total{service="gateway"}[10s])) - 30` |
| Which service gets slow first? | `histogram_quantile(0.99, sum by (le, service) (rate(demo_http_request_duration_seconds_bucket[30s])))` |
| Which service gives errors first? | `sum by (service) (rate(demo_http_requests_total{code=~"5.."}[30s]))` |

### The ready-made health checks

In the server, a tester picks a service and a check instead of writing PromQL. The checks are templates in the environment's config ([examples/server/chaosctl.yaml](../examples/server/chaosctl.yaml)); the server puts the service's name in place of `$service`. The result is an ordinary steady-state check, stored in the experiment, so a run reads the same query that you can try by hand.

| Check | PromQL for `gateway` | Default limit |
|---|---|---|
| Error rate | `(sum(rate(demo_http_requests_total{service="gateway",code=~"5.."}[30s])) or vector(0)) / sum(rate(demo_http_requests_total{service="gateway"}[30s]))` | at most 0.01 (1 %) |
| Slowest 1% of requests | `histogram_quantile(0.99, sum by (le) (rate(demo_http_request_duration_seconds_bucket{service="gateway"}[30s])))` | at most 1 s, may be broken for up to 10 s |
| Requests per second | `sum(rate(demo_http_requests_total{service="gateway"}[30s]))` | at least 0.5, may be broken for up to 10 s |

Three ways to see what they return now, without injecting anything:

- `chaosctl query --env mesh --promql "…"` ([above](#2-chaosctl-query-check-an-experiments-queries));
- `GET /api/check-templates?environment=mesh` on the server lists them with the query filled in for every service;
- a **dry run** (`POST /api/experiments/dry-run`) evaluates every check of an experiment through the agent and shows the value next to its limit.

### Reading `rate(…[30s])`

`rate` averages over the window in brackets. With `[30s]`, a 3-second outage shows as a smaller bump that lasts about 30 seconds. That is why the replica-stop experiments allow 10 % ([design §32.6](design.md#326-lesson-from-the-polyglot-mesh-the-test-harness-can-be-the-bottleneck)), and why a `for:` on a steady-state check does not help much with short blips: the window has already spread them out. A shorter window reacts faster but is noisier.


## k6 metrics

k6 ([design §32.8](design.md#328-phase-3-lab-k6-and-chaos-mesh)) pushes its own numbers into the mesh Prometheus by remote write, so a load run and the services' `demo_*` metrics are on one timeline. Series only exist while a run is going or just after; every one carries `testid=<profile>`, and `step` runs also carry `stage=<req/s>` (or `ramping` between stages).

| Metric | Type | Meaning |
|---|---|---|
| `k6_http_reqs_total` | counter | Requests k6 sent |
| `k6_http_req_failed_rate` | gauge (0–1) | Share of k6's requests that failed |
| `k6_http_req_duration_p95`, `_p99`, `_avg`, `_max` | gauge, seconds | Latency as k6 saw it, end to end (`K6_PROMETHEUS_RW_TREND_STATS`) |
| `k6_dropped_iterations_total` | counter | Requests k6 should have sent but couldn't: k6 or the mesh fell behind |
| `k6_vus` | gauge | Virtual users in use: climbs when responses slow down |

| Question | PromQL |
|---|---|
| Load k6 is sending, per profile | `sum by (testid) (rate(k6_http_reqs_total[20s]))` |
| Did the gateway keep up during a step run? | `(sum(rate(demo_http_requests_total{service="gateway",code=~"5.."}[20s])) or vector(0)) / sum(rate(demo_http_requests_total{service="gateway"}[20s]))` next to `sum(rate(k6_http_reqs_total{testid="step"}[20s]))` |
| k6's view of p95 latency | `max by (testid) (k6_http_req_duration_p95)` |
| Errors per step stage (the capacity is the last stage near 0) | `max by (stage) (k6_http_req_failed_rate{testid="step"})` |
| Is the generator saturated? | `rate(k6_dropped_iterations_total[1m]) > 0` |

Graph the first two together over a `step` run to read the capacity: the last request rate before the error rate leaves zero.

**Windows with WSL:** if `localhost:19090` (the kind Prometheus) suddenly answers nothing, WSL's port relay may also be listening on `127.0.0.1:19090`. Ask the kind node directly instead: `docker exec chaos-control-plane curl -s localhost:30090/api/v1/query --data-urlencode "query=up"`.

## The one trap: no data is not zero

```promql
sum(rate(demo_http_requests_total{code=~"5.."}[30s])) / sum(rate(demo_http_requests_total[30s]))
```

When there have been **no** 5xx at all, no 5xx series exists, so this returns no data, and chaosctl ends the run in **Error**. That is on purpose: chaosctl never guesses. Say explicitly that no errors means 0:

```promql
(sum(rate(demo_http_requests_total{code=~"5.."}[30s])) or vector(0))
  / sum(rate(demo_http_requests_total[30s]))
```

The denominator has no `or vector(0)`: a service with **no traffic** must still return no data, because "0 errors out of 0 requests" proves nothing. [design §32.5](design.md#325-lesson-from-the-first-live-run-write-error-rate-queries-for-zero-errors) has the story.
