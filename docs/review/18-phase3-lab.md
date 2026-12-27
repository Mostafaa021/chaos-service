# 18 · Phase 3 lab: k6 load and Chaos Mesh

🟩 Test tools (mandatory in the testing environment) · k6 2.4, Chaos Mesh 2.8.10, Helm 3, kind · [`examples/load/k6`](../../examples/load/k6), [`examples/kubernetes/chaos-mesh`](../../examples/kubernetes/chaos-mesh) · [back to the guide](README.md)

## Role

The **lab for Phase 3**, before any Phase 3 code exists. It gives the two Phase 3 items, the Chaos Mesh plugin and the k6 load plugin, something real to be built and tested against:

- **k6 load profiles** for the Docker mesh: smoke, ramp, spike, soak and step, run on demand as a Compose service. k6 pushes its own metrics into the mesh Prometheus, next to the services' `demo_*` metrics.
- **Chaos Mesh on the kind cluster**, with values that work on kind and 7 experiments against `payment-service`: pod kill, network delay, loss and partition, DNS error, CPU and memory stress.

chaosctl now drives Chaos Mesh ([24](24-chaosmesh-injector.md)); and k6 for extra traffic during a fault ([26](26-extra-traffic.md)). These profiles are still run by hand. The deeper explanation is in [design §32.8](../design.md#328-phase-3-lab-k6-and-chaos-mesh).

## Read in this order

| Step | File | What to look at |
|---|---|---|
| 1 | [docker-compose.yml: the stack anchors](../../examples/mesh/docker-compose.yml#L31) | One `build:` per stack. Why: the build race in [design §32.8](../design.md#328-phase-3-lab-k6-and-chaos-mesh) |
| 2 | [docker-compose.yml: `prometheus`](../../examples/mesh/docker-compose.yml#L171), [load/k6/docker-compose.yml](../../examples/load/k6/docker-compose.yml) | The remote-write receiver; k6 in its own project on the mesh network, so the mesh project never holds a container that exits |
| 3 | [mesh.js](../../examples/load/k6/mesh.js) | The host allow-list (design §15), number checks, the five profiles, the per-stage thresholds of `step` and why the whole-run abort is only a safety stop |
| 4 | [values.yaml](../../examples/kubernetes/chaos-mesh/values.yaml) | containerd socket, one controller, namespace opt-in |
| 5 | [demo.yaml: the `payments` namespace](../../examples/kubernetes/demo.yaml#L5) | The Chaos Mesh opt-in annotation next to chaosctl's opt-in label |
| 6 | [experiments/](../../examples/kubernetes/chaos-mesh/experiments) | One file per fault; each says in its header how its effect is proven |

## How it works

```mermaid
flowchart LR
    subgraph docker["Docker Compose: demo mesh"]
        K6["k6 (project chaos-load)<br/>smoke · ramp · spike · soak · step"] -- "HTTP /work" --> GW["gateway"]
        GW --> MESH["9 more services<br/>Go · .NET · Java · Node.js"]
        K6 -- "remote write<br/>k6_* metrics" --> P1["Prometheus :9090"]
        P1 -- "scrape demo_*" --> GW & MESH
    end
    subgraph kind["kind cluster kind-chaos"]
        CM["Chaos Mesh 2.8.10<br/>controller · daemon · DNS server"] -- "PodChaos · NetworkChaos<br/>DNSChaos · StressChaos" --> PS["payment-service ×3<br/>ns payments (opted in)"]
        LG["loadgen"] --> PS
        P2["Prometheus :19090"] -- "scrape" --> PS
    end
```

## Tests

There is no Go code in this step, so there are no unit tests. The proof is a run of every profile and every experiment, before, during and after, recorded in [scenarios §14](../scenarios.md#14-phase-3-lab-k6-and-chaos-mesh).

| What | Run | Result |
|---|---|---|
| Shipping gate | The full e2e suite on the changed mesh, both storage providers | 20/20 on [file](../reports/e2e-2026-12-21_165223-file.md) and [SQL Server](../reports/e2e-2026-12-21_171309-sqlserver.md); no fault left, every container running |
| Compose build-race fix | `svc-go` image deleted, then the e2e suite's own `docker compose up -d --build --wait` | Each of the 4 images built once; 17 containers healthy |
| Never pull the service images (CR9) | All 4 images deleted, then a plain `up -d --wait` | 0 pull attempts, 4 built, 17 healthy |
| Chaos Mesh install | `helm upgrade … -f values.yaml` | Controller, daemon, dashboard and DNS server running; daemon on the containerd socket |
| 7 Chaos Mesh experiments | [scenarios CM1–CM7](../scenarios.md#141-chaos-mesh-on-kind) | Every fault had a measured effect and recovered; no object left; `payment-service` 3/3 after each. Memory stress left a zombie (open point 5) |
| Namespace opt-in | [scenarios CM8](../scenarios.md#141-chaos-mesh-on-kind) | A namespace without the annotation: nothing selected, pod untouched |
| k6 allow-list and 5 profiles | [scenarios LP1–LP9](../scenarios.md#142-k6-load-profiles-on-the-mesh) | Unknown host and bad numbers refused; smoke, ramp, spike, soak pass; step reports per-stage results and the capacity (~125 req/s from k6 on a warm mesh); k6 runs outside the mesh project |
| k6 metrics | `curl localhost:9090/api/v1/label/__name__/values` | 41 `k6_*` series, e.g. `k6_http_reqs_total`, `k6_http_req_duration_p95` ([prometheus.md](../prometheus.md#k6-metrics)) |
| Go checks (nothing changed, run anyway) | `go build`, `go vet ./...`, `go vet -tags e2e ./test/...`, `go test ./...` | All pass |

## Code review

Findings CR9–CR12, all fixed: [review guide](README.md#code-review-findings-on-the-phase-3-lab-cr9cr12).

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | chaosctl cannot drive Chaos Mesh or k6 yet: no admission, blast-radius limit, rollback record or verdict around them | ✅ Chaos Mesh: done, [24](24-chaosmesh-injector.md). ✅ k6: done, [26](26-extra-traffic.md) |
| 2 | The Chaos Mesh dashboard keeps its token login, and there is no ServiceAccount for it in the repo | **Defer**: lab users can use `kubectl`; add a read-only dashboard account when someone needs the UI |
| 3 | Chaos Mesh is installed cluster-wide with its own broad RBAC; chaosctl's least-privilege [rbac.yaml](../../examples/kubernetes/rbac.yaml) covers only the agent | **Decide** before a shared cluster: Chaos Mesh's `clusterScoped: false` mode limits it to one namespace |
| 4 | The e2e suite does not run the k6 profiles or the Chaos Mesh experiments | ✅ Chaos Mesh: the cluster suite C01–C16 ([24](24-chaosmesh-injector.md)). ✅ k6 through the app: S16–S24, C23, C24 ([26](26-extra-traffic.md), [27](27-traffic-limit.md)); the lab profiles stay outside the suite |
| 5 | Memory stress leaves a **zombie** `memStress` process in the target pod ([scenarios CM7](../scenarios.md#141-chaos-mesh-on-kind)). It holds no memory or CPU; its parent is the service, PID 1 in a distroless container, which never reaps children. Many stress runs on one pod would pile up process-table entries | ✅ Solved: the demo pods set `shareProcessNamespace`, so the pause process clears it away. The cluster suite checks after every scenario that no stress process is left |

## Decision

**Keep. Both tools are mandatory in the testing environment**, and each can be [replaced by another tool that does the same job](../components.md#mandatory-but-replaceable). The lab costs nothing at runtime (k6 only runs when asked; Chaos Mesh only on the kind cluster) and it turns both Phase 3 plugins from a design into something with a working target.
