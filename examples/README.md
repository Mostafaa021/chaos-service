# examples: things to try, and the test lab

[← Start page](../README.md) · [All main folders](../README.md#learn-the-code-folder-by-folder)

## What it is for

Nothing here is part of the tool itself. It is everything you need to have services to break on your own computer, plus experiments and settings to copy.

| Folder | What it is for | Open first |
|---|---|---|
| [mesh](mesh) | **The 10 demo services** in Docker, in four languages, with Toxiproxy and Prometheus. Stand-ins for your real services | [CONTRACT.md](mesh/CONTRACT.md), then [docker-compose.yml](mesh/docker-compose.yml) |
| [server](server) | The whole tool in Docker: web app, server, agent, watchdog, database | [docker-compose.yml](server/docker-compose.yml), then [chaosctl.yaml](server/chaosctl.yaml) |
| [experiments](experiments) | Experiments for the demo services. The first line of each says what to expect | [mesh-reviews-latency.yaml](experiments/mesh-reviews-latency.yaml) |
| [kubernetes](kubernetes) | A local cluster with the same 10 services, Chaos Mesh, and experiments for pods | [demo.yaml](kubernetes/demo.yaml), then [rbac.yaml](kubernetes/rbac.yaml) |
| [load/k6](load/k6) | Traffic to send by hand, without an experiment | [mesh.js](load/k6/mesh.js) |
| [storage/sqlserver](storage/sqlserver) | A SQL Server for the unit tests. The web app has its own | [docker-compose.yml](storage/sqlserver/docker-compose.yml) |
| [jenkins](jenkins) | Samples for a pipeline, and [a Jenkins in Docker](jenkins/local/docker-compose.yml) to try them | [Jenkinsfile](jenkins/Jenkinsfile) |

**The four versions of the demo service:** [Go](mesh/svc-go/main.go) (`gateway`, `pricing`, `notifications`, and the constant traffic), [.NET](mesh/svc-dotnet/Program.cs) (`users`, `orders`, `shipping`), [Java](mesh/svc-java/src/main/java/demo/Main.java) (`inventory`, `payments`), [Node.js](mesh/svc-node/server.js) (`catalog`, `reviews`). All follow the same contract, so nobody outside can tell which language is behind a name.

## Trace it

Follow one experiment through the lab, with the demo services running ([set it up](../README.md#set-it-up-on-your-computer)):

1. Read [mesh-reviews-latency.yaml](experiments/mesh-reviews-latency.yaml): it slows down the connection to `reviews`.
2. Find `reviews` in [docker-compose.yml](mesh/docker-compose.yml). Services that call it have `reviews@…?` in `DOWNSTREAMS`: `?` means they can do without it, `!` means they can't.
3. Those calls go through Toxiproxy: see [toxiproxy.json](mesh/toxiproxy.json). That is where the fault is put.
4. [chaosctl.yaml](mesh/chaosctl.yaml) lists `reviews` under `proxies`. Without that, the experiment would be refused.
5. Try it. The first two commands break nothing:

```powershell
go run ./cmd/chaosctl validate --config examples/mesh/chaosctl.yaml examples/experiments/mesh-reviews-latency.yaml
go run ./cmd/chaosctl run --config examples/mesh/chaosctl.yaml examples/experiments/mesh-reviews-latency.yaml --dry-run
go run ./cmd/chaosctl run --config examples/mesh/chaosctl.yaml examples/experiments/mesh-reviews-latency.yaml
```

6. Now compare [mesh-payments-latency.yaml](experiments/mesh-payments-latency.yaml): the same fault on an essential service, and it fails. That difference is what the tool is for.

## Review it

- **mesh:** same metric names in all four languages? Was the [setup for the cluster](kubernetes/mesh/services.yaml) changed too? A test compares both.
- **experiments:** does the first line still name the right result? Can the health check really fail?
- **server:** is every port only open on this computer? Do only the agent and the watchdog reach Docker?
- **kubernetes:** does every command name the cluster with `--context kind-chaos`? Your default may be a shared one.
- **everywhere:** no real password, only an `.env.example`.

More: [review 14, the services](../docs/review/14-demo-mesh.md) · [15, experiments](../docs/review/15-experiments-and-config.md) · [22, server](../docs/review/22-server-packaging.md) · [25, in the cluster](../docs/review/25-mesh-on-kind.md) · [18, k6 and Chaos Mesh](../docs/review/18-phase3-lab.md) · [37, pipelines](../docs/review/37-pipelines.md)
