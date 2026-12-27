# 07 · Prometheus metrics adapter

🟧 Adapter · Go `net/http` · [`internal/plugins/metrics/prometheus`](../../internal/plugins/metrics/prometheus) · 100 lines · [back to the guide](README.md)

## Role

The runner's **only eyes**. Every steady-state check is a PromQL query, and this adapter turns each into exactly **one number**, or a typed error that says *why* there is no number. The runner never sees HTTP or JSON.

It is the only metrics source today, and every experiment needs one, so it is **mandatory** for real use.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [prometheus.go:21-28](../../internal/plugins/metrics/prometheus/prometheus.go#L21) | Client with a 10s timeout |
| 2 | [prometheus.go:45-100](../../internal/plugins/metrics/prometheus/prometheus.go#L45) | `Query`: the whole adapter, one function |
| 3 | [plugin.go:172-183](../../internal/plugins/plugin.go#L172) | The 4 errors it returns (from [02](02-plugin-contract.md)) |

## How it works

```mermaid
flowchart TB
    Q["Query(expr)"] --> H["GET /api/v1/query?query=…"]
    H -- "network error, timeout" --> U["ErrMetricsUnavailable<br/>(pre-check retries)"]
    H -- "HTTP 5xx / not JSON" --> U
    H --> S{"status == success?"}
    S -- no --> BQ["ErrBadQuery<br/>(syntax error etc.)"]
    S -- yes --> T{"result type"}
    T -- scalar --> V["value"]
    T -- "vector, 0 series" --> ND["ErrNoData<br/>(NEVER zero)"]
    T -- "vector, >1 series" --> BQ2["ErrBadQuery:<br/>aggregate it with sum(...)"]
    T -- "vector, 1 series" --> V
    T -- "matrix / string" --> BQ3["ErrBadQuery"]
    V --> N{"NaN or Inf?"}
    N -- yes --> NAN["ErrNotANumber"]
    N -- no --> OK["float64"]
```

What the runner does with each answer:

| Result | During PreCheck | During Observe | During Verify |
|---|---|---|---|
| a number | compare to bounds | compare, abort rules | must be in bounds |
| `ErrMetricsUnavailable` | retry ×3, then Error | gap | gap, keep waiting |
| `ErrNoData` | **Error** (nothing injected) | gap | gap |
| `ErrBadQuery`, `ErrNotANumber` | Error | gap | gap |

Why each rule matters:

- **No data is not zero.** `rate(errors[1m]) / rate(requests[1m])` with no traffic returns *no series*. Treating that as 0 % errors would pass a run that measured nothing.
- **More than one series is rejected.** A check must be one number. If a query returns one series per pod, the experiment author must say how to combine them (`sum`, `max`).
- **NaN is not a number.** `0/0` is NaN. Comparisons with NaN are always false, so it would never violate `max` and would silently pass.

## Review checklist

- [ ] Is a 10s timeout right for your Prometheus? Long queries over big ranges can be slower.
- [ ] Does your Prometheus need **authentication** (bearer token, mTLS)? This adapter sends none: you'd add it here and in the config ([04](04-safety.md)).
- [ ] Queries run as **instant** queries at "now". Prometheus scrapes every 5–15s, so each value lags by one scrape plus the `rate` window. Does `observation.interval` match your scrape interval?

## Open points

None blocking. Authentication is a real-environment question (see the checklist).

## Tests that prove it

| Test | Proves |
|---|---|
| `TestQuery` | Table test against a fake Prometheus (`httptest`): vector, scalar, empty, NaN, +Inf, many series, bad query (400), server error (503) |
| `TestUnreachable` | Connection refused → `ErrMetricsUnavailable` |
| e2e 10 | A real query with no data → Error, nothing injected |
| e2e 13 | Prometheus stopped mid-run → blind → Inconclusive, rolled back |

## Decision

**Keep. Mandatory.** If your organisation also uses Datadog or CloudWatch, add another `MetricSource`: the interface already allows it, and the runner won't change.
