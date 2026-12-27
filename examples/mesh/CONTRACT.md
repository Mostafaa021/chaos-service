# Demo service contract

Every service in the demo mesh, whatever language it is written in, behaves
exactly as described here. chaosctl, the experiments and the e2e suite only
rely on this contract, so a Go, .NET, Java or Node.js service can take any
place in the call graph.

| Stack   | Folder        | Runtime / HTTP server             | HTTP client                          | Metrics library          |
|---------|---------------|-----------------------------------|--------------------------------------|--------------------------|
| Go      | `svc-go/`     | Go 1.26, `net/http`               | `net/http` (keep-alives off)         | `client_golang`          |
| .NET    | `svc-dotnet/` | .NET 10, ASP.NET Core (Kestrel)   | `HttpClient` + `Connection: close`   | `prometheus-net`         |
| Java    | `svc-java/`   | Java 25, JDK `HttpServer` + virtual threads | `java.net.http.HttpClient` + `Connection: close` | `prometheus-metrics` (client_java 1.x) |
| Node.js | `svc-node/`   | Node 24, `node:http`              | `node:http` with `agent: false`      | `prom-client`            |

## Configuration (environment variables)

| Variable           | Default | Meaning |
|--------------------|---------|---------|
| `SERVICE_NAME`     | `svc`   | Name used in metrics and responses |
| `MODE`             | `service` | `service`, `gateway` (Go also supports `loadgen`) |
| `PORT`             | `8080`  | Listen port |
| `DOWNSTREAMS`      | empty   | Comma list of `name@host:port` followed by `!` (critical) or `?` (optional) |
| `CALL_PROBABILITY` | `0.7`   | Service mode: chance to call each downstream on a request |
| `MAX_HOPS`         | `5`     | Do not call further once `X-Hops` reaches this |
| `UPSTREAM_TIMEOUT` | `800ms` | Per downstream call. Go duration syntax: `800ms`, `1200ms`, `2s` |
| `WORK_MIN_MS` / `WORK_MAX_MS` | `5` / `30` | Simulated own work, uniform |

## `GET /work`

1. Read `X-Hops` (missing → 0).
2. Sleep a uniform random time in `[WORK_MIN_MS, WORK_MAX_MS]` ms.
3. Choose downstreams, only if `hops < MAX_HOPS`:
   - gateway mode: `k` distinct downstreams at random, `k` uniform in `1..min(3, n)`;
   - service mode: each downstream independently with probability `CALL_PROBABILITY`.
4. Call the chosen ones **in parallel**: `GET http://host:port/work` with
   `X-Hops: hops+1`, timeout `UPSTREAM_TIMEOUT`, and a **new TCP connection per
   call** (so Toxiproxy re-resolves DNS and spreads calls over replicas).
   Outcome: `ok` (status < 500), `timeout`, or `error` (anything else).
5. Any failed **critical** call → `503` with body `"<name>: critical dependency <dep> failed"`.
   A failed **optional** call is a fallback: response stays `200` with header `X-Degraded: true`.
6. Otherwise `200` with a one-line text body.

## Other endpoints

- `GET /healthz` → `200 ok` (used by Docker `HEALTHCHECK`).
- `GET /metrics` → Prometheus text format.
- `SIGTERM` → exit promptly (within a second), so `docker stop` does not wait for its kill timeout.

## Metrics (identical names and labels in every stack)

| Metric | Type | Labels |
|--------|------|--------|
| `demo_http_requests_total` | counter | `service`, `code` |
| `demo_http_request_duration_seconds` | histogram, buckets `.005 .01 .025 .05 .1 .25 .5 .75 1 1.5 2 3 5` | `service` |
| `demo_downstream_calls_total` | counter | `service`, `downstream`, `outcome` = `ok`\|`error`\|`timeout`\|`fallback` |
| `demo_service_info` | gauge, always 1 | `service`, `stack` = `go`\|`dotnet`\|`java`\|`node`, `runtime` |

Request metrics are recorded once per `/work` request, after the response code is known.
