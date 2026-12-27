# 25 · The 10 services in the cluster

🟦 Test lab + 🟪 Test code · Kubernetes manifests, Go `testing` · [`examples/kubernetes/mesh`](../../examples/kubernetes/mesh), [`prometheus.yaml`](../../examples/kubernetes/prometheus.yaml), [`internal/wiring/mesh_test.go`](../../internal/wiring/mesh_test.go) · 20 min · [back to the guide](README.md)

## Role

The demo's 10 services, in Go, .NET, Java and Node.js, on the local kind cluster. They call each other, so a tester sees **what a fault on one service does to the others**, which the single `payment-service` can't show.

If you drop it, the six Chaos Mesh faults still work on `payment-service`, but nothing spreads.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §32.10](../design.md#3210-the-10-services-in-the-cluster) | What differs from the Docker setup, why, and what was measured |
| 2 | [services.yaml](../../examples/kubernetes/mesh/services.yaml) | The nine services testers can pick; all follow one pattern |
| 3 | [edge.yaml](../../examples/kubernetes/mesh/edge.yaml), [prometheus.yaml](../../examples/kubernetes/prometheus.yaml) | What no fault may hit: the entrance, the load, the measuring |
| 4 | [rbac.yaml](../../examples/kubernetes/rbac.yaml) | One role with the agent's rights, bound in each opted-in namespace |
| 5 | [mesh_test.go:95](../../internal/wiring/mesh_test.go#L95) ★ | The two setups are compared, setting by setting |
| 6 | [cluster_test.go:551](../../test/e2e/cluster_test.go#L551) | C17–C22 |

## How it works

```mermaid
flowchart LR
    T["Fault on one of two<br/>payments copies"] --> P["payments answers late"]
    P --> O["orders waits for it:<br/>slow, but no error"]
    O --> G["gateway: some answers slow"]
    P -. "never calls it" .-x S["shipping: unchanged"]
```

Only one copy of the 10 services should run at a time. Stop the one in Docker first:

```powershell
docker compose -f examples/mesh/docker-compose.yml stop
```

Build the four images if they don't exist yet, then load them into the cluster. Repeat both after a change to a service:

```powershell
docker compose -f examples/mesh/docker-compose.yml build
```

```powershell
kind load docker-image chaos-mesh/svc-go:latest chaos-mesh/svc-dotnet:latest chaos-mesh/svc-java:latest chaos-mesh/svc-node:latest --name chaos
```

If the cluster was set up before 2026-12-23, remove the old Prometheus first, because the new one uses the same port:

```powershell
kubectl --context kind-chaos -n payments delete deploy/prometheus svc/prometheus cm/prometheus svc/payment-service-pods --ignore-not-found
```

Start everything. The order matters: the first file makes the namespace the last one needs.

```powershell
kubectl --context kind-chaos apply -f examples/kubernetes/prometheus.yaml -f examples/kubernetes/demo.yaml -f examples/kubernetes/rbac.yaml -f examples/kubernetes/mesh
```

```powershell
kubectl --context kind-chaos -n mesh rollout status deploy --timeout=180s
```

For the web app, start the cluster's agent as in [24](24-chaosmesh-injector.md#how-it-works). To go back to the services in Docker, stop the cluster:

```powershell
docker stop chaos-control-plane
```

```powershell
docker compose -f examples/mesh/docker-compose.yml start
```

## Review checklist

- [ ] A service changed in `docker-compose.yml` must change in `services.yaml` too. The test tells you which setting differs.
- [ ] Nothing in `mesh-edge` may ever get the opt-in label: a fault there would stop the load or the measuring, and every verdict would be worthless.
- [ ] Two copies halve the effect of a fault. Read a `Passed` as "the service copes with **one** bad copy", not as "it doesn't need this service".

## Metrics

The services have the same names and metrics as in Docker, so the ready-made checks are the same. How to follow a fault from one service to the next: [prometheus.md](../prometheus.md#the-cluster).

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | Five services have two copies here and one in Docker | **Accept**: with one copy no fault could hit them, because the last healthy copy is never touched |
| 2 | After a change to a service, its image must be loaded into the cluster again; nothing notices an old one | **Accept** for the local lab. A registry solves it when the app itself moves to a cluster |
| 3 | If the 10 services are not started in the cluster, the ready-made checks find no data and the run ends in `Error` before anything is broken | **Accept**: the reason says so |
| 4 | The demo's `catalog` gives up after 800 ms, exactly as long as `pricing` waits for calls it doesn't need. Also so in Docker | **Keep**: a real weakness that testers can find |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestClusterMeshMatchesTheDockerMesh` | Same images, settings and calls in both setups, at least two copies of each target, memory limits, and testers can pick exactly the nine |
| `TestExampleConfigs` | The command line and the server list the same services |
| e2e C16 | The form in the browser, also when the environment changes |
| e2e C17–C22 | [Scenario catalogue §16.5](../scenarios.md#165-the-10-services-in-the-cluster) |

## Decision

**Keep.** It is the first place where a tester sees a fault travel, and the rehearsal for running against real services in a cluster.
