# Components of the chaos service

Every piece in this repository, classified by:

- **its role** in the chaos service;
- **the stack** it is built with;
- **whether you need it to run chaos against a real application**, or it exists only to test the tool;
- **which project it belongs in**, if you split the repository.

To review the code itself, follow [review/README.md](review/README.md). It has one file per component, in the order to read them.

## Contents

1. [Categories](#1-categories)
2. [System map](#2-system-map)
3. [Every component at a glance](#3-every-component-at-a-glance)
4. [Running chaos against a real application](#4-running-chaos-against-a-real-application)
5. [What should become separate projects](#5-what-should-become-separate-projects)
6. [Dummies and test doubles](#6-dummies-and-test-doubles)
7. [Decision sheet: keep, defer or drop](#7-decision-sheet-keep-defer-or-drop)
8. [How people use it: scenarios and request flows](#8-how-people-use-it-scenarios-and-request-flows)

---

## 1. Categories

| Category | Meaning | Ships to real use? |
|---|---|---|
| 🟥 **Core** | The chaos engine. Without it there is no product. | Yes, always |
| 🟧 **Adapter** | Connects the core to one real system: a fault type or a metrics backend. You need **at least one fault adapter** for the platform your apps run on, **plus the metrics adapter**. | Yes, the ones you need |
| 🟩 **Test tool** | Toxiproxy, Chaos Mesh, k6: outside tools that make the faults and the load. **Mandatory in the testing environment**, but each can be [replaced](#mandatory-but-replaceable) by another tool that does the same job. | Testing environment |
| 🟨 **Integration** | Packages the core or plugs it into CI. | Yes, if you use Jenkins / containers |
| 🟦 **Test lab (dummy)** | A fake system to aim chaos at, so the tool can be proven without touching a real app. | Never |
| 🟪 **Test code** | Unit tests with fakes, and the end-to-end suite. | Never (runs in CI only) |
| ⬜ **Docs** | Design, flows, walkthrough, this file. | Kept with the core |

---

## 2. System map

```mermaid
flowchart TB
    subgraph people["Ways in"]
        WEB["🟥 web app<br/>Angular, served by nginx"]
        CLI["🟥 cli: chaosctl<br/>commands, flags, signals"]
        JF["🟨 Jenkinsfile<br/>chaos stage"]
    end
    subgraph server["🟥 Server mode (Go)"]
        API["api<br/>HTTP, sessions, live events"]
        CTL["control<br/>queue, leases, accounts"]
        AGT["agent<br/>runs next to the targets"]
    end
    DOG["🟥 watchdog<br/>removes forgotten faults"]
    subgraph core["🟥 Core (Go)"]
        RUN["runner<br/>state machine, verdict"]
        SAF["safety<br/>config, admission, lock"]
        BL["blast<br/>target selection"]
        RB["rollback<br/>record + executor"]
        REC["recovery<br/>undo an abandoned run"]
        EXP["experiment<br/>YAML / JSON model"]
        REP["report<br/>JSON, JUnit, text"]
        PC["plugin contracts<br/>Injector, MetricSource, LoadGenerator"]
        STO["storage port<br/>records · reports · locks<br/>+ queue, accounts (optional half)"]
    end
    subgraph stores["🟧 Storage providers: pick one"]
        FS["file<br/>one machine, no server"]
        SQL["sqlserver<br/>shared, needed by the server"]
    end
    subgraph adapters["🟧 Adapters (Go)"]
        PROM["prometheus<br/>metrics"]
        K8S["kubernetes<br/>pod-kill"]
        DOCK["docker<br/>container-stop"]
        TOXI["toxiproxy<br/>latency"]
        CMA["chaosmesh<br/>network, DNS, CPU, memory"]
        K6A["k6<br/>extra traffic"]
    end
    subgraph tools["🟩 Test tools: mandatory in the testing environment, replaceable"]
        TP["Toxiproxy"]
        CM["Chaos Mesh"]
        K6["k6"]
    end
    subgraph targets["What chaos is aimed at"]
        MESH["🟦 today: 10 mock services<br/>and the kind cluster"]
        REAL["later: your actual services<br/>in your environment or cluster"]
    end
    PR["Prometheus"]
    DB[("SQL Server")]

    WEB -- "/api" --> API
    JF --> CLI
    CLI -- "run --server, abort" --> API
    CLI -- "run, cleanup" --> RUN & SAF & REC & REP & STO
    CLI -. "serve and agent start<br/>the same program" .-> API & AGT
    API --> CTL --> SAF & STO
    AGT -- "HTTP, outbound only" --> API
    AGT --> RUN & SAF & REC
    RUN --> BL & RB & PC & EXP
    CLI -. "watchdog starts<br/>the same program" .-> DOG --> PC
    REC --> RB & PC
    SAF --> STO & EXP
    FS & SQL -. implement .-> STO
    PROM & K8S & DOCK & TOXI & CMA & K6A -. implement .-> PC
    SQL --> DB
    PROM -- reads --> PR
    TOXI --> TP
    CMA --> CM
    K6A --> K6
    K8S & DOCK --> MESH
    TP & CM & K6 --> MESH
    PR -- scrapes --> MESH
    MESH -. "replaced by" .-> REAL
    classDef planned stroke-dasharray:5 5
    class REAL planned
```

---

## 3. Every component at a glance

### 🟥 Core: the chaos engine (Go 1.27)

| # | Component | Path | Built with | Role in the chaos service | Real app? | How it is proven |
|---|---|---|---|---|---|---|
| 1 | **Experiment model** | [`internal/experiment`](../internal/experiment) | Go, `gopkg.in/yaml.v3` (strict) | Reads the experiment YAML that teams write: target, fault, blast radius, steady-state checks, abort rules, recovery. Rejects typos and lists every problem at once. | **Mandatory** | Unit tests, used by every e2e scenario |
| 2 | **Plugin contracts** | [`internal/plugins/plugin.go`](../internal/plugins/plugin.go) | Go interfaces | The `Injector`, `MetricSource` and `LoadGenerator` interfaces the adapters implement, plus the plugin registry. This is what keeps the core independent of Docker and Kubernetes. | **Mandatory** | Compiled against 4 real adapters and fakes |
| 3 | **Rollback record & executor** | [`internal/rollback`](../internal/rollback) | Go | The safety promise: the record of what is about to be injected is **stored before** anything is touched (if it can't be stored, nothing is injected), then undone in reverse order with retries and a sweep, even after a crash. Where it is stored is the storage port's business (25). | **Mandatory** | Unit tests, e2e 13–15, 18 |
| 4 | **Safety** | [`internal/safety`](../internal/safety) | Go, YAML | Environments file and guardrails, admission checks (incl. the kube-context allow-list and the time windows) before anything is touched, and the per-target lock. An expired lock is only taken over if its run is provably clean. | **Mandatory** | Unit tests (one table-driven over 5 lock-holder states), e2e 11, 12, 17 |
| 5 | **Blast radius** | [`internal/blast`](../internal/blast) | Go (pure function) | Chooses which targets get hit: opt-in, readiness, count or percent, `minHealthyRemaining`, seeded and reproducible. | **Mandatory** | Unit tests (incl. `maxTargets` in every mode, and no full outage without `allowFullOutage`), runner tests, e2e 04–08 |
| 6 | **Runner** | [`internal/runner`](../internal/runner) | Go | The run lifecycle: pre-check → inject → observe → abort → roll back → verify → verdict and exit code. Steady-state checks can tolerate a short blip with `for:`. A fault that vanishes mid-run, or a platform that can't be reached while checking recovery, gives `Inconclusive`, never a false verdict. | **Mandatory** | Unit tests of every path, all e2e |
| 7 | **Report** | [`internal/report`](../internal/report) | Go, `encoding/xml`, JSON | JSON report (full timeline), JUnit XML for Jenkins, and the human summary with manual undo steps. | **Mandatory** (JUnit only with CI) | Unit tests, all e2e |
| 8 | **CLI** (`chaosctl`) | [`cmd/chaosctl`](../cmd/chaosctl), [`internal/cli`](../internal/cli) | Go, `spf13/cobra` | The entry point: `run` (alone, or with `--server` through the chaos server), `abort`, `validate`, `query`, `cleanup`, `runs`, `prune`, `storage setup`, `report`, `plugins`, and the processes of server mode: `serve`, `agent`, `watchdog`, `user`. Idempotency keys, signals (Ctrl+C / Jenkins abort), exit codes. [`internal/wiring`](../internal/wiring) builds the adapters, for the CLI and the agent. | **Mandatory** | e2e; unit tests for `run --server`, `abort`, `cleanup`, `serve`, `user`, `watchdog` and the kill switch |
| 32 | **Server core** | [`internal/control`](../internal/control) | Go, `bcrypt` | The rules of the shared service: what a run must pass before it is queued, whose turn it is, leases with fencing tokens, the kill switch, accounts and roles, teams that own services and approve runs on them. Knows neither HTTP nor a database. | **Mandatory for the server** | Unit tests, 35-test conformance suite on memory and SQL Server, e2e S01–S37 |
| 33 | **HTTP API** | [`internal/api`](../internal/api) | Go `net/http` | `/api` for people (session cookie) and pipelines (token), `/agent` for agents (token). Roles, same-site check, one error format, live events that resume. | **Mandatory for the server** | API tests, e2e S01–S37 |
| 34 | **Agent** | [`internal/agent`](../internal/agent), [`internal/agentproto`](../internal/agentproto) | Go | Takes queued runs of one environment and drives the same runner next to the targets. Outbound calls only. Rolls back by itself when it loses the server or its lease. | **Mandatory for the server** | Agent tests over real HTTP, e2e S06–S10, S20, S21, S24 |
| 35 | **Recovery** | [`internal/recovery`](../internal/recovery) | Go | Undoes a run whose runner is gone: rollback from the record, sweep by run ID, then a look at the target. Used by `cleanup` and by the agent. | **Mandatory** | `cleanup` tests, agent tests, e2e 15, 18, S06, S14 |
| 40 | **Watchdog** | [`internal/watchdog`](../internal/watchdog) | Go | Removes faults that outlived their run, from the end time each fault carries. No server, database or record needed. One next to the agents of an environment. | **Mandatory** where Toxiproxy or Docker faults are used and one agent is all there is; recommended everywhere | 5 unit tests on the test clock, plugin tests, e2e S25, S26, 22 |
| 42 | **Messages** | [`internal/notify`](../internal/notify), [`internal/control/messages.go`](../internal/control/messages.go) | Go, Microsoft Teams workflows (Adaptive Cards) | Tells people when somebody has to approve a run, a fault may still be active, a weakness was found, everything was stopped, or a schedule starts something soon or could not start it. A port, with Microsoft Teams as the first way. The watchdog uses it too. | Optional: without it people must look into the app | Unit tests with a stand-in, e2e S26, S30 |
| 44 | **Results and audit log** | [`history.ts`](../web/src/app/shared/history.ts), [`results.ts`](../web/src/app/pages/results.ts), [`audit.ts`](../web/src/app/pages/audit.ts) | Angular, Go, SQL | Finds old runs by name, result, environment, person or day, and shows who did what. Both as a file for Excel | Helpful, not needed for a run | [Review](review/33-results-and-audit.md), e2e S31, S15 |
| 45 | **Safety rules in the app** | [`rules.go`](../internal/safety/rules.go), [`safety-rules.ts`](../web/src/app/pages/safety-rules.ts) | Go, SQL, Angular | An administrator makes an environment stricter than the settings file: longest run, share and number of targets, faults, opening hours. Counts at once, also for `chaosctl run` on the same database | Helpful, not needed for a run | [Review](review/34-safety-rules.md), e2e S32, S15 |
| 46 | **Scheduler** | [`schedules.go`](../internal/control/schedules.go), [`schedules.ts`](../web/src/app/pages/schedules.ts) | Go, SQL, Angular | Starts saved experiments by itself: on chosen days, at a time or at a random moment, one or one of several. Part of the server; the database lets one server start each run. The same checks as a start by hand | Helpful, not needed for a run | [Review](review/35-schedules.md), e2e S33, S15 |
| 47 | **Agents in other clusters** | [`agent.go`](../internal/agent/agent.go), [`deploy/helm/chaos`](../deploy/helm/chaos) | Go, Helm | One server for several clusters: a further cluster gets only agents, which come in over https. Each environment names its cluster, and an agent in the wrong one gets no work | Only with more than one cluster | [Review](review/36-several-clusters.md), e2e D09–D11 |
| 37 | **Web app** | [`web/src`](../web/src/app) | Angular 22, Angular Material, ngx-formly, uPlot, TypeScript | The pages testers use: build an experiment in a form, dry-run, start, watch live, abort, stop everything, undo a failed rollback, manage users. A client of the HTTP API without rules of its own; the form of a fault is built from its plugin. | For people without a terminal | Unit tests, and browser tests (e2e S15, C16) |
| 25 | **Storage port** | [`internal/storage`](../internal/storage) | Go interface + provider registry | One interface for everything chaosctl keeps: run records, reports, target locks. A second, optional one (`ControlStore`) adds what the server needs: queue, accounts, saved experiments, live events, kill switch. Providers register by name; `chaosctl.yaml` picks one (`storage.provider`). The core never knows which database is behind it, so SQL, NoSQL or graph stores plug in without touching the runner. Every provider must pass the same conformance suite. | **Mandatory** | Conformance suites ([`storagetest`](../internal/storage/storagetest)) run against every provider: 13 tests, and 21 more for `ControlStore` |

### 🟧 Adapters (Go)

| # | Component | Path | Built with | Role | Real app? | How it is proven |
|---|---|---|---|---|---|---|
| 9 | **Prometheus metrics** | [`internal/plugins/metrics/prometheus`](../internal/plugins/metrics/prometheus) | Go `net/http`, Prometheus HTTP API | Turns each steady-state query into one number, and maps every failure to a typed error ("no data" is never zero). | **Mandatory**: the only metrics source, and every experiment needs one | Unit tests (fake server), all e2e |
| 10 | **Kubernetes pod-kill** | [`internal/plugins/injector/kubernetes`](../internal/plugins/injector/kubernetes) | Go, `k8s.io/client-go` v0.37 | Evicts pods in opted-in namespaces, as far as their disruption budgets allow it; the controller recreates them. Kube-context allow-list, UID precondition. The run records the context it used, so cleanup talks to the same cluster. | **Mandatory if your apps run on Kubernetes** | Unit tests with the fake clientset (incl. a scale-down during the run), and **real runs on a kind cluster** ([design §32.7](design.md#327-kubernetes-on-kind)): Passed, not opted in, disallowed context, cleanup after a context switch, least-privilege agent pod |
| 11 | **Docker container-stop** | [`internal/plugins/injector/docker`](../internal/plugins/injector/docker) | Go, `moby/moby/client` | Stops or pauses labelled containers; starts or unpauses them on rollback. A marker volume carries the run ID, so `cleanup` can find the container even with no record, and a crash after restart is told apart from our fault. | Only if apps run on **plain Docker / Compose** (VMs, local envs). Needed by the test lab | Unit tests, e2e 04–08, 11, 18, 19 |
| 26 | **File storage** | [`internal/storage/file`](../internal/storage/file) | Go, JSON files, atomic rename + hard-link locks | The default provider: everything in `--state-dir`. No setup. One machine only: two agents with different dirs don't see each other's locks or records | Fine for a laptop, not for the server; **not for ephemeral CI agents** | Conformance suite, all e2e (file run) |
| 27 | **SQL Server storage** | [`internal/storage/sqlserver`](../internal/storage/sqlserver) | Go, `microsoft/go-mssqldb`, T-SQL | Shared provider: records, reports and locks in tables of one schema. chaosctl creates and updates them itself, or an administrator does it, and then its login only reads and writes rows. Every agent sees the same locks and records. The only provider with the server's queue, accounts and kill switch | **Mandatory for the server**, recommended for CI and teams (any machine can clean up any run) | Both conformance suites against a real SQL Server 2022, also with a login of few rights, all e2e (SQL Server run, server run) |
| 12 | **Toxiproxy faults** | [`internal/plugins/injector/toxiproxy`](../internal/plugins/injector/toxiproxy) | Go `net/http`, Toxiproxy REST API | Disturbs the connections to a dependency through a Toxiproxy proxy: slow, no answer, cut, narrow, in small pieces. Each toxic is named `chaos-<runID>-<fault>-until-<end time>`, so a sweep can always find it. | **Mandatory in the testing environment** while Toxiproxy is the tool for it there; [replaceable](#mandatory-but-replaceable). The app's calls must go through a Toxiproxy proxy | Unit tests, e2e 01–03, 09, 13–15, 22, 24–27 |
| 39 | **Chaos Mesh faults** | [`internal/plugins/injector/chaosmesh`](../internal/plugins/injector/chaosmesh) | Go, client-go (dynamic client), Chaos Mesh | Six faults on pods: lose packets, slow network, cut off from a service, failed name lookup, busy processor, full memory. One object per pod, named after the run, with a time limit of its own. chaosctl picks the pods; Chaos Mesh only applies the fault. | **Mandatory in the testing environment** if your apps run on Kubernetes; [replaceable](#mandatory-but-replaceable) | Unit tests, cluster e2e C01–C16, C25, C26 |
| 41 | **k6 traffic** | [`internal/plugins/load/k6`](../internal/plugins/load/k6) | Go, k6 2.4 as a child process | Sends extra requests to an allowed address: steady, growing or as a rush while a fault is active, or in steps to find how much a service can take. Its script is built in, it gets no secrets, and it dies with its container ([review](review/26-extra-traffic.md)) | Optional: only for experiments with extra traffic; [replaceable](#mandatory-but-replaceable) | Unit tests, some with the real k6; e2e 20, 21, S16–S24, C23, C24 |

### 🟨 Integration

| # | Component | Path | Built with | Role | Real app? | How it is proven |
|---|---|---|---|---|---|---|
| 13 | **chaosctl image** | [`Dockerfile`](../Dockerfile) | `golang:1.27-alpine` → `alpine:3.22`, non-root user 65532 | Packages chaosctl. Jenkins, the server, the agent and the watchdog all run this one image. Not distroless: a Jenkins agent container needs a shell and `sleep`. | **Mandatory if you run it from CI or use the server** | Built (158 MB, of which k6 is about 66), run as an agent pod on kind, and in the server e2e scenarios |
| 43 | **Helm chart** | [`deploy/helm/chaos`](../deploy/helm/chaos) | Helm 3, Kubernetes manifests | Installs web app, server and agents in a cluster: two agents, rights only in the listed namespaces, no root, TLS at the Ingress. In a further cluster only agents. The database and the secrets are yours ([how to install](../deploy/README.md)) | **Mandatory to run it in a cluster** | Unit tests on the rendered chart, e2e D01–D11 on kind |
| 36 | **Server example** | [`examples/server`](../examples/server) | Docker Compose, SQL Server 2022 Developer | Web app, server, agent, watchdog and database on one machine, next to the mesh, with ready-made health checks in its config. Published on localhost only | The setup testers use today. In a cluster: 43 | e2e S01–S30 run exactly this |
| 38 | **Web image** | [`web/Dockerfile`](../web/Dockerfile), [`web/nginx`](../web/nginx) | `node:24-alpine` → `nginx-unprivileged`, user 101 | Serves the app and forwards `/api` to the server. Runs with a read-only file system. The server's address is a setting, so the same image fits a cluster | **Mandatory for the web app** | Built and probed in CI, e2e S15 |
| 14 | **Jenkins chaos stage** | [`examples/jenkins`](../examples/jenkins) | Jenkins declarative pipeline, Kubernetes agent | Stage to copy into the pipeline of a service. [Jenkinsfile](../examples/jenkins/Jenkinsfile): start a saved experiment on the server, JUnit, exit code to build result, abort. [Jenkinsfile.local](../examples/jenkins/Jenkinsfile.local): the same without a server. [local](../examples/jenkins/local): a Jenkins in Docker to try it | **Mandatory if you use Jenkins** | The first: e2e J01–J05 in a real Jenkins, its commands also S34–S36. The script of the second ran in a pod with few rights on kind, not in a real Jenkins |

### 🟦 Test lab: dummies (never deployed)

**The 10 services are mocks.** They stand in for real microservices, so the tool can be proven without touching a real app. In your environment or cluster, **your actual services take their place**: [what changes](#from-the-mock-services-to-your-own).

| # | Component | Path | Built with | Role | Real app? |
|---|---|---|---|---|---|
| 15 | **Demo service contract** | [`examples/mesh/CONTRACT.md`](../examples/mesh/CONTRACT.md) | Markdown spec | Defines what every dummy service does, whatever its language. | No |
| 16 | **Go dummy service** (+ load generator) | [`examples/mesh/svc-go`](../examples/mesh/svc-go) | Go 1.26, `net/http`, `client_golang` | gateway, pricing ×2, notifications; and `loadgen`, which sends 30 req/s | No |
| 17 | **.NET dummy service** | [`examples/mesh/svc-dotnet`](../examples/mesh/svc-dotnet) | .NET 10, ASP.NET Core, `prometheus-net` | orders ×2, users, shipping | No |
| 18 | **Java dummy service** | [`examples/mesh/svc-java`](../examples/mesh/svc-java) | Java 25, JDK `HttpServer` + virtual threads, `client_java` 1.x, Maven | inventory ×2, payments | No |
| 19 | **Node.js dummy service** | [`examples/mesh/svc-node`](../examples/mesh/svc-node) | Node 24, `node:http`, `prom-client` | catalog ×2, reviews | No |
| 20 | **Mesh infrastructure** | [`docker-compose.yml`](../examples/mesh/docker-compose.yml), [`toxiproxy.json`](../examples/mesh/toxiproxy.json), [`prometheus.yml`](../examples/mesh/prometheus.yml) | Docker Compose, Toxiproxy 2.12, Prometheus 3.5 | Runs the 17 containers, one proxy per called service, and scraping | No |
| 21 | **Mesh config & experiments** | [`examples/mesh/chaosctl.yaml`](../examples/mesh/chaosctl.yaml), [`examples/experiments/mesh-*.yaml`](../examples/experiments) | YAML | The `mesh` environment and the experiments the e2e suite runs | No, but they are **the best templates** for real experiments |
| 22 | **Kubernetes example experiment** | [`examples/experiments/kubernetes-pod-kill.yaml`](../examples/experiments/kubernetes-pod-kill.yaml) | YAML | Template for a real pod-kill experiment in staging | Template |
| 28 | **Local SQL Server** | [`examples/storage/sqlserver`](../examples/storage/sqlserver) | Docker Compose, SQL Server 2022 Developer | A database for the SQL Server provider's tests and the e2e SQL run. Password in a git-ignored `.env` | No. Real use points at your own SQL Server |
| 29 | **kind lab** | [`examples/kubernetes`](../examples/kubernetes) | kind, Kubernetes manifests, Prometheus | A one-node cluster with `payment-service` ×3, load, Prometheus, and the least-privilege RBAC for chaosctl | No, but `rbac.yaml` is **the template** for real clusters |
| 40 | **The 10 services in the cluster** | [`examples/kubernetes/mesh`](../examples/kubernetes/mesh), [`prometheus.yaml`](../examples/kubernetes/prometheus.yaml) | Kubernetes manifests | The same services as 15–20 on the kind cluster, two copies of each, so that a Chaos Mesh fault on one can be seen in the others. Compared with the Docker setup by a test; cluster e2e C17–C23 | No |

### 🟩 Test tools: the testing environment

Toxiproxy (part of the mesh, 20, driven by adapter 12), k6 and Chaos Mesh are **mandatory in the testing environment**.

| # | Component | Path | Built with | Role | Real app? |
|---|---|---|---|---|---|
| 30 | **k6 load profiles** | [`examples/load/k6`](../examples/load/k6): [`mesh.js`](../examples/load/k6/mesh.js) and its own [`docker-compose.yml`](../examples/load/k6/docker-compose.yml) on the mesh network | k6 2.4 (`grafana/k6` image), JavaScript | Smoke, ramp, spike, soak and step load into the gateway, on demand. Refuses a target host outside `ALLOWED_HOSTS` (§15). Pushes `k6_*` metrics to the mesh Prometheus, tagged `testid=<profile>`. `step` is a preview of capacity mode | **Mandatory in the testing environment**. Run by hand; for traffic during a fault, chaosctl starts k6 itself (41) |
| 31 | **Chaos Mesh lab** | [`examples/kubernetes/chaos-mesh`](../examples/kubernetes/chaos-mesh) | Chaos Mesh 2.8.10 (Helm), Kubernetes CRDs | Chaos Mesh on the kind cluster with lab values (containerd socket, one controller, namespace opt-in by annotation) and 7 experiments against `payment-service`: pod kill, network delay, loss, partition, DNS error, CPU and memory stress | **Mandatory in the testing environment**. These experiments run by hand; through the app: 39 |

#### Mandatory but replaceable

**What is mandatory is the job, not the product.** The core knows only a contract, never the tool behind it. So another tool that does the same job can take its place, the same way SQL Server could be switched to PostgreSQL.

| Job | Tool today | Could be replaced by (examples) | What a switch takes |
|---|---|---|---|
| Keep records, locks and the queue | SQL Server | PostgreSQL | Write a provider for the [storage port](../internal/storage/storage.go) that passes the conformance suites, then set `storage.provider`. Experiments don't change |
| Slow down a dependency | Toxiproxy | Chaos Mesh, Envoy or Istio fault injection | Write an `Injector` ([plugin contract](../internal/plugins/plugin.go)), allow it in `guardrails.allowedFaults`, and name it in the experiments |
| Break the network, DNS, CPU or memory on Kubernetes | Chaos Mesh | LitmusChaos | The same: an `Injector` |
| Send load | k6 | JMeter, Gatling, Locust | Write a `LoadGenerator` ([plugin contract](../internal/plugins/plugin.go)), and let `spec.load.type` accept its name |

```mermaid
flowchart LR
    CORE["🟥 core<br/>runner · safety · rollback"]
    CORE --> ST{{"storage port"}}
    CORE --> IN{{"fault contract"}}
    CORE --> LD{{"load contract"}}
    ST --> MS["SQL Server ✅"]
    ST -.-> PG["PostgreSQL"]
    IN --> TX["Toxiproxy ✅"]
    IN --> CM["Chaos Mesh ✅"]
    IN -.-> OF["another fault tool"]
    LD --> K6["k6 ✅"]
    LD -.-> OL["another load tool"]
```

Solid = built, dashed = possible or planned. Three limits to know:

- **None of the replacements exists yet.** Shared storage has one provider, SQL Server. A PostgreSQL provider must be written first, including `ControlStore` if the server is to use it.
- **Storage is switched in the config; a fault tool is not only that.** An experiment names its fault (`toxiproxy.latency`) and that fault's parameters, so changing the tool means changing those lines too. A new kind of target also needs adding to the experiment model.
- **The demo mesh and the e2e suite use Toxiproxy directly.** Replacing it there means changing the mesh's Compose file and the suite's "no fault left" check.

### 🟪 Test code

| # | Component | Path | Built with | Role |
|---|---|---|---|---|
| 23 | **Unit tests + fakes** | `internal/**/*_test.go` | Go `testing`, `httptest`, client-go fake clientset | Each package tested in isolation, in seconds, with no Docker (§6) |
| 24 | **End-to-end suite** | [`test/e2e`](../test/e2e/e2e_test.go) | Go `testing` (build tag `e2e`), real binary, real mesh | 30 scenarios with the CLI, on SQL Server or file storage (`E2E_STORAGE`), 37 through the server (`E2E_SUITE=server`, SQL Server only), 38 on the local cluster (`E2E_SUITE=cluster`), 12 of them with the Helm chart, 7 on a cluster with several nodes (`E2E_SUITE=nodes`), 5 on one cluster that is there already (`E2E_SUITE=pods`), and 5 in a real Jenkins (`E2E_SUITE=jenkins`). After every one it checks that no fault is left (toxics, Docker markers), every container is healthy, and the error rate is back to baseline. Writes a dated report to [docs/reports/](reports/) |

### ⬜ Docs

| Component | Path | Role |
|---|---|---|
| Design | [design.md](design.md) | What and why, all phases (33 sections) |
| Request flows | [request-flows.md](request-flows.md) | Actors, entry points, what happens per request |
| Code walkthrough | [code-walkthrough.md](code-walkthrough.md) | How the service was built and how the code works |
| DevOps guide | [devops-guide.md](devops-guide.md) | What to run in a company: parts, images, connections, rights, order |
| Prometheus how-to | [prometheus.md](prometheus.md) | Checking Prometheus, running queries, the metrics of the lab |
| E2E reports | [reports/](reports/) | One dated Markdown file per e2e run |
| Components | this file | Classification and decisions |
| Review guide | [review/](review/README.md) | One file per component, in review order |

---

## 4. Running chaos against a real application

### What you must take from this repository

```mermaid
flowchart LR
    subgraph must["Mandatory"]
        A["🟥 Core 1–8, 25, 35"]
        S2["🟧 ONE storage provider<br/>file (one machine)<br/>or SQL Server (shared)"]
        B["🟧 Prometheus adapter 9"]
        C["🟧 ONE fault adapter<br/>for your platform"]
    end
    subgraph ci["Mandatory with CI"]
        D["🟨 Dockerfile 13"]
        E["🟨 Jenkins stage 14"]
    end
    subgraph srv["For a shared service"]
        H["🟥 Server mode 32–34<br/>needs SQL Server"]
        W["🟥 Web app 37, 38"]
        I["🟨 Server example 36<br/>(local setup)"]
    end
    subgraph tst["Mandatory in the testing environment, each replaceable"]
        F["🟩 Toxiproxy + its adapter 12<br/>latency"]
        F2["🟩 Chaos Mesh 31 + its adapter 39<br/>network, DNS, CPU, memory"]
        F3["🟩 k6 30<br/>load"]
    end
    subgraph never["Never in real use"]
        G["🟦 mock services, 🟪 tests"]
    end
    must --> ci
    must --> srv
    must --> tst
```

Which fault adapter is "mandatory" depends on where your apps run:

| Your apps run on… | Fault adapter you need | Status |
|---|---|---|
| **Kubernetes** (staging cluster) | `kubernetes.pod-kill` (10) | Proven on a real (kind) cluster, image and RBAC included. **First run in your staging is the pilot** |
| **Docker / Compose on VMs** | `docker.container-stop` (11) | Proven end to end on 4 runtimes |
| **Any platform, slow or broken connections to a dependency** | `toxiproxy.*` (12) | Works, but the app must call its dependency **through** a Toxiproxy proxy. That's an app config change. It is part of the testing environment's setup |
| **Kubernetes, network, DNS, CPU and memory faults** | `chaosmesh.*` (39), with Chaos Mesh installed (31) | Proven on the kind cluster, with measured effects |

### What the real application must provide

chaosctl only works on apps that meet these. They come from the safety rules, not from the code's convenience.

| # | The app / environment must… | Why | Without it |
|---|---|---|---|
| 1 | Expose **Prometheus metrics** (error rate, latency) that Prometheus scrapes | Steady state is measured, never guessed | Pre-check ends **Error**, nothing injected |
| 2 | Be **opted in**: namespace label `chaos.company/enabled=true` (Kubernetes) or container label (Docker), or the proxy listed in config (Toxiproxy) | Owners decide; chaosctl never touches anything else | **Rejected** `TARGET_NOT_OPTED_IN` |
| 3 | Have **readiness / health checks** | Only healthy targets are hit, and recovery waits for them | Targets count as not ready → **Skipped** |
| 4 | Run **≥ 2 replicas** for kill/stop faults (with `minHealthyRemaining: 1`) | Never take a service fully down | **Skipped**, nothing touched |
| 5 | For Kubernetes: pods managed by a **controller** (Deployment, StatefulSet) | A bare pod would not come back | Bare pods are excluded |
| 6 | Live in an environment listed in `chaosctl.yaml`, on an **allowed kube context** | Prod can't be hit by mistake | Refused before any API call |

### From the mock services to your own

The 10 mock services (gateway, orders, payments and so on) only exist in the lab. In your environment or cluster, chaos is aimed at your actual services. The core doesn't change: it never knows which service it is testing.

```mermaid
flowchart LR
    C["chaosctl or agent<br/>same core, same rules"]
    subgraph lab["Lab: this repository"]
        M["10 mock services<br/>+ loadgen"]
    end
    subgraph real["Your environment or cluster"]
        R["your actual services<br/>+ real or generated traffic"]
    end
    C -- "today" --> M
    C -. "replaced by" .-> R
```

| In the lab | In your environment | What you do |
|---|---|---|
| 10 mock services | Your actual services | Nothing in their code, if they meet the [requirements above](#what-the-real-application-must-provide). They don't have to follow the mocks' `CONTRACT.md` |
| `mesh` environment in `chaosctl.yaml` | Your own environment | Add its Prometheus address, allowed kube contexts and proxies |
| Opt-in labels in the Compose file | A label on your namespace or container | The owner of each service opts it in |
| `mesh-*.yaml` experiments | One set of experiments per service | Copy a template; change the target, the queries and the limits |
| Queries on `demo_*` metrics | Queries on your services' own metrics | Try them first with `chaosctl query` |
| Toxiproxy between all mocks | Toxiproxy in front of the dependencies you want to slow down | Point your service at the proxy instead of the dependency |
| `loadgen`, 30 requests/s | Real traffic. More of it during a fault: list your address under `load.targets` of the environment | Without traffic the queries return no data, and nothing is injected |

The mocks stay in the repository even then: the end-to-end suite uses them to prove every change to the tool before it reaches your services.

### Chaos in a pipeline, without the server

The normal way is through the server: [scenario C](#c-cicd-pipeline-jenkins). A team that has no server can let the pipeline be the runner:

```mermaid
flowchart LR
    J["Jenkins pipeline<br/>of service X"] -->|"chaos stage (14)"| C["chaosctl container (13)<br/>core + adapters"]
    C -->|"pod-kill via client-go"| K["Kubernetes staging<br/>namespace opted in"]
    C -->|"PromQL"| P["Prometheus<br/>(existing)"]
    C -->|"records, locks, reports"| W[("SQL Server<br/>(shared storage)")]
    C -->|"JUnit + JSON"| J
    T["experiment YAML<br/>in service X's repo"] --> C
```

**Use shared storage in CI.** With file storage the record lives in the agent's workspace: if the pod is killed hard and the workspace is thrown away, the record goes with it. Toxiproxy toxics and Docker faults can still be found by run ID (`cleanup --run-id ID --fault TYPE`), but nothing else is left to read. With `storage.provider: sqlserver` the record, the report and the target lock live in the database, so any machine can clean up any run, and two pipelines can never hit the same target at once ([design §33](design.md#33-storage)).

---

## 5. What should become separate projects

```mermaid
flowchart TB
    subgraph P1["Project 1: chaos-service (the product)"]
        a1["cmd/, internal/ (core, server, agent, adapters)"]
        a6["web/ (Angular app)"]
        a2["Dockerfile, Jenkinsfile template,<br/>examples/server (Compose for one machine)"]
        a3["docs/"]
        a4["unit tests"]
        a5["test/e2e (acceptance test of the core)"]
    end
    subgraph P2["Project 2: chaos-lab (test lab)"]
        b1["the 10 mock services:<br/>svc-go, svc-dotnet, svc-java, svc-node"]
        b2["docker-compose, toxiproxy.json, prometheus.yml"]
        b3["CONTRACT.md, chaosctl.yaml (mesh env)"]
        b4["mesh-*.yaml experiments"]
        b5["kind + Chaos Mesh lab, k6 profiles"]
    end
    subgraph P3["In each service's own repo"]
        c1["chaos/experiments/*.yaml"]
        c2["Jenkins chaos stage (copied from the template)"]
    end
    a5 -- "CHAOS_LAB_DIR or git submodule" --> P2
    P3 -- "uses the chaosctl image" --> P1
```

| Project | Contains | Why separate |
|---|---|---|
| **chaos-service** (core) | Components 1–14, 22–27 and 32–40, docs | What gets released and versioned. Go only, plus Node for building the web app |
| **chaos-lab** (dummy) | Components 15–21, 28–31 | Four language toolchains and Docker images that have nothing to do with the product. Teams can also use it to learn chaos safely |
| **Each service's repo** | Its own experiments and its Jenkins stage | Owners own their hypotheses ([design §5](design.md)). With a server they are saved in the app; the [stage without one](../examples/jenkins/Jenkinsfile.local) reads them from `chaos/experiments/*.yaml` |

**Why the e2e suite stays in the core project:** it is the core's acceptance test, and it imports `internal/` packages for scenario 14 (in-process abort). Go forbids importing another module's `internal/` packages, so the suite can't move out without exposing a public API. It would point at the lab with an env var or a git submodule.

**The testing environment uses both projects:** the core from the first, and Toxiproxy, Chaos Mesh and k6 with their settings from the second.

**Not needed yet:** splitting the adapters into their own module. The plugin contract (2) already isolates them. The agent carries all of them in the same image as the server. Splitting would pay off only if agents had to ship fewer adapters.

---

## 6. Dummies and test doubles

Everything here exists only to test chaosctl. None of it is deployed.

| Dummy | Where | Pretends to be | Used by |
|---|---|---|---|
| 10 mock services (4 stacks) | `examples/mesh/svc-*` | Real microservices with critical and optional dependencies. [Replaced by your own](#from-the-mock-services-to-your-own) in a real environment | e2e |
| `loadgen` | `svc-go` (`MODE=loadgen`) | Real user traffic (30 req/s) | e2e: metrics are never empty |
| Toxiproxy + `toxiproxy.json` | compose | A network you can slow down | e2e, Toxiproxy adapter |
| Prometheus + `prometheus.yml` | compose | The real monitoring stack | e2e |
| `mesh` environment | `examples/mesh/chaosctl.yaml` | A real environment config | e2e |
| `mesh-no-data.yaml`, `mesh-too-long.yaml`, `mesh-gateway-stop.yaml` | `examples/experiments` | Deliberately broken or forbidden experiments | e2e 10–12 |
| Fake injector + fake metrics | `internal/runner/runner_test.go` | Any adapter, with scripted failures (rollback fails, metrics vanish…) | 27 runner tests |
| `httptest` fake Toxiproxy | `toxiproxy_test.go` | The Toxiproxy API | 7 tests |
| `fakeAPI` | `docker_test.go` | The Docker daemon, with marker volumes | 8 tests |
| client-go fake clientset | `podkill_test.go` | A Kubernetes cluster, with Deployments and ReplicaSets | 5 tests |
| kind cluster + `payment-service` | `examples/kubernetes` | A real Kubernetes staging cluster | Manual pod-kill runs, agent pod |
| Memory store | [`internal/storage/memory`](../internal/storage/memory) | SQL Server, for the API and agent tests. Passes the same conformance suites; never offered as a provider | API, agent and control tests |
| Local SQL Server | `examples/storage/sqlserver` | The team's shared database | Conformance suite, e2e SQL run |
| `failingStore` | `runner_test.go` | A database that fails a save | Runner never injects an unrecorded intent |
| `httptest` fake Prometheus | `prometheus_test.go` | The Prometheus API, including bad answers | 2 tests |
| Recording injector | `rollback_test.go` | An adapter whose rollback fails N times | 6 tests |
| Fake `EventSource`, fake HTTP backend | `web/src/**/*.spec.ts` | The live stream and the API, including lost answers | 49 tests of the web app |
| `verifyInjector` | `internal/recovery/recovery_test.go` | An adapter whose target is still faulty, clean, or can't be checked | `cleanup` keeps or lifts NeedsManualIntervention |

---

## 7. Decision sheet: keep, defer or drop

My recommendation is in the last column. Each line links to the review file that has the detail behind it.

| # | Component | Mandatory for real use? | What you lose if you drop it | Recommendation |
|---|---|---|---|---|
| 1 | [Experiment model](review/01-experiment.md) | Yes | Everything | **Keep** |
| 25 | [Storage port](review/17-storage.md) | Yes | Pluggable persistence; records would be tied to one machine's disk | **Keep** |
| 26 | [File storage](review/17-storage.md) | Laptop only | Zero-setup local runs | **Keep** as the default |
| 27 | [SQL Server storage](review/17-storage.md) | For CI and teams | Shared locks, records that survive the agent | **Keep**; [replaceable](#mandatory-but-replaceable) by another provider such as PostgreSQL, once someone writes it |
| 2 | [Plugin contracts](review/02-plugin-contract.md) | Yes | Adapters would leak into the runner; no fakes for tests | **Keep** |
| 3 | [Rollback](review/03-rollback.md) | Yes | The "never leave a fault active" guarantee | **Keep** |
| 4 | [Safety](review/04-safety.md) | Yes | Guardrails, opt-in, prod protection, double-run protection | **Keep** |
| 5 | [Blast radius](review/05-blast-radius.md) | Yes | Could take down every replica | **Keep** |
| 6 | [Runner](review/06-runner.md) | Yes | The engine | **Keep** |
| 7 | [Report](review/11-report.md) | Yes (JUnit only with Jenkins) | Evidence of what happened | **Keep** |
| 8 | [CLI](review/12-cli.md) | Yes | The way in for terminals, scripts and Jenkins, and the binary of the server and agent | **Keep**. `runs`, `prune` and `plugins` are nice-to-have; `storage setup` is needed where the login may not create tables |
| 32–33 | [Server core](review/19-control.md), [HTTP API](review/20-api.md) | For a team without terminals | Shared queue, accounts, kill switch, live view, and the web app | **Keep** |
| 34–35 | [Agent, recovery](review/21-agent.md) | With the server | Nobody would run queued experiments, or undo those of a dead agent | **Keep** |
| 32 | [Teams and approvals](review/29-teams-and-approvals.md) | When several teams share the tool. Off until a service has an owner | Every engineer could test every allowed service without asking | **Keep** |
| 4 | [Time windows](review/30-time-windows.md) | When experiments must only run at certain hours. Off until an environment has windows | A run could start in the middle of the night | **Keep** |
| 44 | [Results and audit log](review/33-results-and-audit.md) | When people look for old runs, or ask who did what | Only the newest ten results can be found | **Keep** |
| 45 | [Safety rules in the app](review/34-safety-rules.md) | When limits change with the calendar, such as a release week | A new settings file and a restart for every change | **Keep** |
| 46 | [Scheduler](review/35-schedules.md) | When the same weakness should be tested again and again, or by surprise | Somebody has to remember it | **Keep** |
| 47 | [Agents in other clusters](review/36-several-clusters.md) | When services in more than one cluster are tested | A tool with its own accounts and results for each cluster | **Keep** |
| 42 | [Messages in Microsoft Teams](review/31-messages.md) | When people don't look into the app all day. Off until an address is set | An approval that nobody notices | **Keep** |
| 40 | [Watchdog](review/28-watchdog.md) | Where Toxiproxy or Docker faults are used | A fault would stay when the only agent is gone | **Keep** |
| 37–38 | [Web app and its image](review/23-web-app.md) | For testers without terminals | Forms, live view, undo steps; the API alone would remain | **Keep** |
| 36 | [Server example](review/22-server-packaging.md) | The local setup | The way testers get the service today | **Keep** |
| 43 | [Helm chart](review/32-cluster-deployment.md) | To run the tool in a cluster | The setup on one machine stays the only one | **Keep** |
| 9 | [Prometheus](review/07-prometheus.md) | Yes | No steady state means no verdict | **Keep** |
| 10 | [Kubernetes pod-kill](review/10-kubernetes-injector.md) | If on Kubernetes | Chaos on the real platform | **Keep**; proven on kind, pilot on one staging service |
| 11 | [Docker container-stop](review/09-docker-injector.md) | Only on plain Docker | The lab and e2e depend on it | **Keep** (lab), optional for real use |
| 12 | [Toxiproxy faults](review/08-toxiproxy-injector.md) | **Yes, in the testing environment** | Tests with a slow, silent or cut dependency, and most e2e scenarios | **Keep**; [replaceable](#mandatory-but-replaceable) by another tool for the same faults |
| 39 | [Chaos Mesh faults](review/24-chaosmesh-injector.md) | On Kubernetes, in the testing environment | Network, DNS, CPU and memory faults with admission, limits, rollback and a verdict | **Keep** |
| 13 | [Dockerfile](review/13-packaging-and-jenkins.md) | With CI | Jenkins can't run chaosctl | **Keep** (built and run) |
| 14 | [Jenkinsfile](review/13-packaging-and-jenkins.md) | With Jenkins | CI integration | **Keep as a template** |
| 15–21 | [Test lab](review/14-demo-mesh.md) | No | The only proof the tool works without a real app | **Keep, move to a separate project**. In your environment [your actual services](#from-the-mock-services-to-your-own) replace the 10 mocks |
| 22 | [Experiments & config](review/15-experiments-and-config.md) | Templates | Examples for teams | **Keep** |
| 23–24 | [Unit + e2e tests](review/16-e2e-suite.md) | No (CI only) | Confidence to change anything | **Keep** |
| 30–31 | [k6 and Chaos Mesh](review/18-phase3-lab.md) | **Yes, in the testing environment** | Load tests, and network, DNS, CPU and memory faults on Kubernetes | **Keep**; both [replaceable](#mandatory-but-replaceable). chaosctl drives both ([24](review/24-chaosmesh-injector.md), [26](review/26-extra-traffic.md)); the lab profiles still run by hand |

---

## 8. How people use it: scenarios and request flows

There are **two entry points: the `chaosctl` command and the chaos server's HTTP API**. Both run the same engine: the server's agents drive the same runner as the command does. The engine and its safety rules are the same in every scenario; what changes is who starts the run, where the process lives, and where its state is kept.

| Scenario | Who | Starts a run with | Where the runner runs | Where state lives | Abort | Exists today? |
|---|---|---|---|---|---|---|
| [A. Tester at a terminal](#a-tester-at-a-terminal) | Tester, SRE, developer | `chaosctl run` by hand | The tester's machine | Files in `.chaosctl/`, or the shared database | Ctrl+C | ✅ Yes |
| [B. Scripts](#b-scripts-game-days-and-automation) | Tester or SRE automating a game day | A shell / PowerShell script calling `chaosctl` | Wherever the script runs | Shared database recommended | Ctrl+C / kill → `cleanup` | ✅ Yes |
| [C. CI/CD pipeline](#c-cicd-pipeline-jenkins) | The pipeline, after each deploy to staging | `chaosctl run NAME --server` in a Jenkins stage | An agent next to the targets | The server's database | Jenkins abort → SIGTERM → the server ends the run | ✅ Yes. Also [without a server](#chaos-in-a-pipeline-without-the-server) |
| [D. Angular web UI](#d-angular-web-ui) | Testers and teams who prefer forms to YAML | A form in the browser | An agent next to the targets | The server's database | A button | ✅ Yes, on one machine or in a cluster |

```mermaid
flowchart LR
    T["A. tester<br/>terminal"] --> CLI
    S["B. script"] --> CLI
    J["C. Jenkins stage"] --> CLIS["chaosctl run --server"] --> API
    U["D. Angular UI"] --> API["chaosctl serve + agents<br/>HTTP API, queue"]
    H["HTTP calls"] --> API
    API --> ENG
    CLI["chaosctl"] --> ENG["the same engine:<br/>admission · lock · runner · rollback"]
    ENG --> ST[("storage<br/>file or SQL Server")]
    ENG --> PR["Prometheus"]
    ENG --> TG["targets<br/>Kubernetes · Docker · Toxiproxy"]
```

### The full request flow, from the tester's command to the verdict

This is what happens for **every** run, whichever scenario started it. Steps 1–6 decide whether anything may be touched at all; nothing is injected until all of them pass.

```mermaid
sequenceDiagram
    autonumber
    actor T as Tester / script / Jenkins
    participant C as chaosctl (cli)
    participant St as storage
    participant A as safety (admission + lock)
    participant R as runner
    participant P as Prometheus
    participant I as fault adapter
    participant X as target (pod / container / proxy)

    T->>C: chaosctl run exp.yaml --idempotency-key K
    C->>C: load chaosctl.yaml + experiment, validate (typos, bounds)
    C->>St: open (file or SQL Server), FindRunByKey(K)
    alt key already used
        St-->>C: previous run
        C-->>T: same verdict and exit code again, nothing injected
    end
    C->>A: admission: environment, kube context, fault allowed, guardrails, kill switch
    A-->>C: Rejected? → report + exit 2, nothing touched
    C->>St: TryLock(target) (shared across agents with SQL Server)
    St-->>C: busy? → Rejected TARGET_BUSY, exit 2
    C->>R: Run
    R->>St: save record (fails → Error, nothing injected)
    R->>P: pre-check every steady-state query
    P-->>R: unhealthy → Skipped / no data → Error
    R->>I: resolve targets → blast radius (opt-in, ready, maxTargets, minHealthyRemaining)
    loop each selected target
        R->>St: save intent (fails → stop, never inject unrecorded)
        R->>I: Inject
        I->>X: kill pod / stop container / add toxic (tagged with the run ID)
        R->>St: mark applied
    end
    loop every 5s for spec.duration
        R->>I: is the fault still in place?
        R->>P: steady-state + abort queries
        P-->>R: abort rule / metrics lost / Ctrl+C → stop early
    end
    R->>I: Rollback each item (reverse order, retries) + Sweep by run ID
    R->>St: mark rolled back
    R->>P: verify recovery within spec.recovery.within
    R->>St: final record, release lock (kept if a fault may still be active)
    C->>St: save JSON report
    C-->>T: summary + exit code 0 Passed · 1 Failed · 2 Inconclusive/Skipped/Rejected · 3 Error · 4 NeedsManualIntervention
```

### A. Tester at a terminal

The tester writes or copies an experiment YAML, then works in small steps, each safe on its own:

```powershell
chaosctl validate chaos/experiments/payment-pod-kill.yaml          # typos, guardrails, opt-in: touches nothing
chaosctl query chaos/experiments/payment-pod-kill.yaml             # are the queries returning data, and healthy now?
chaosctl run chaos/experiments/payment-pod-kill.yaml --local --dry-run   # which targets would be hit
chaosctl run chaos/experiments/payment-pod-kill.yaml --local       # the real run
chaosctl runs                                                      # history: the newest 50
chaosctl report r20261211-033910-79a4                              # the full JSON of one run
```

```mermaid
flowchart LR
    W["write YAML"] --> V["validate"] --> Q["query"] --> D["run --dry-run"] --> R["run"] --> H["runs / report"]
    V -- "error" --> W
    Q -- "NO DATA / out of bounds" --> W
    D -- "wrong targets" --> W
```

If the terminal dies mid-run (laptop closed, process killed), the fault may stay. `chaosctl cleanup --all` (or `--run-id`) undoes it from the record. With SQL Server storage, any machine can run that cleanup, not only the one that started the run.

### B. Scripts: game days and automation

`chaosctl` was built to be scripted: **the exit code is the contract**, every run has a stored JSON report, and `--json-events` prints one JSON object per event for tools that want to follow a run live.

A game-day script that runs several experiments in order and stops at the first one that does not pass:

```powershell
$experiments = 'payment-pod-kill.yaml', 'payment-latency.yaml', 'orders-pod-kill.yaml'
:gameday foreach ($e in $experiments) {
    chaosctl run "chaos/experiments/$e" --local --idempotency-key "gameday-2026-12-11:$e" --report "reports/$e.json"
    $code = $LASTEXITCODE
    switch ($code) {
        0 { "PASS  $e" }
        1 { "FAIL  ${e}: the service did not tolerate the fault"; break gameday }  # a plain break would only leave the switch
        4 { "PAGE  ${e}: rollback failed, a fault may still be active"; chaosctl cleanup --all; exit 4 }
        default { "SKIP  $e (exit $code): not conclusive, see the report" }
    }
}
```

```mermaid
sequenceDiagram
    participant S as script
    participant C as chaosctl
    participant St as storage
    S->>C: run exp 1 (idempotency key)
    C-->>S: exit 0
    S->>C: run exp 2
    C-->>S: exit 1 (Failed)
    S->>S: stop the game day, keep reports
    Note over S,St: rerunning the script after a crash is safe:<br/>the same keys return the first results instead of injecting again
    S->>C: chaosctl report RUN_ID / runs
    C->>St: read
```

Rules for scripts: always pass an `--idempotency-key` (makes a retried script safe), treat exit 4 as an alarm, and run `chaosctl cleanup` in the script's error path.

### C. CI/CD pipeline (Jenkins)

The pipeline runs an experiment after every deploy to staging, so a change that breaks resilience fails the build. The template is [examples/jenkins/Jenkinsfile](../examples/jenkins/Jenkinsfile), every step is in [request flow 5.8](request-flows.md#58-jenkins-pipeline-run).

```mermaid
sequenceDiagram
    autonumber
    actor Dev as Developer
    participant J as Jenkins
    participant Pod as agent pod (chaosctl image)
    participant S as Chaos server
    participant A as Chaos agent in the cluster

    Dev->>J: push → pipeline
    J->>J: deploy service X to staging
    J->>Pod: start agent pod, chaos stage
    Pod->>S: start the saved experiment (token, key = job:build:experiment)
    S->>A: run it: rules, health checks, fault, rollback
    A-->>S: events, result
    S-->>Pod: the same, live
    Pod-->>J: exit code + JUnit XML + JSON report
    J-->>Dev: SUCCESS (0) / FAILURE (1, 4) / UNSTABLE (2, 3)
    alt build aborted
        J->>Pod: SIGTERM
        Pod->>S: end the run
        S->>A: undo the fault
        J->>Pod: post { aborted }: chaosctl abort --idempotency-key (does nothing twice)
    end
    alt agent pod killed hard
        Note over S,A: the run goes on and ends as planned
    end
```

What the pipeline needs:

| Need | How |
|---|---|
| The chaosctl image | [Dockerfile](../Dockerfile): Alpine + non-root user (Jenkins needs a shell in the container) |
| The address of the app | The one people use, for example `https://chaos.example.com` |
| A pipeline account | An administrator adds it on the page **Users**, puts it into the team that owns the service, and creates its token. The token becomes a "secret text" credential |
| An experiment | Saved in the app. The stage names it |

Other CI systems (GitHub Actions, GitLab CI, Azure DevOps) work the same way: run the image, map the exit code to the job result, and run `chaosctl abort` with the same key when the job is cancelled.

### D. Angular web UI

The server side is `chaosctl serve`, its agents and the database ([design §12](design.md#12-runner-crash-leases--fencing), [review 19](review/19-control.md)–[22](review/22-server-packaging.md)). The app is [design §21](design.md#21-ui-angular), [review 23](review/23-web-app.md). Open it at http://localhost:8088 ([how to start it](review/22-server-packaging.md#how-it-works)).

```mermaid
sequenceDiagram
    autonumber
    actor T as Tester
    participant UI as Angular UI
    participant API as chaos server
    participant DB as database
    participant Ag as agent (runs the same runner)
    participant X as targets + Prometheus

    T->>UI: fill the experiment form (generated from GET /api/plugins)
    UI->>API: POST /api/experiments/dry-run
    Note over API,Ag: queued like a run, but without a lock or waiting
    API-->>UI: resolved targets, blast radius, live query values
    T->>UI: Start
    UI->>API: POST /api/runs (Idempotency-Key)
    API->>API: admission (same rules as the CLI)
    API->>DB: lock the target, queue the run
    Ag->>API: claim the run (60 s lease, renewed every 10 s)
    Ag->>X: pre-check → inject → observe → rollback → verify
    Ag->>API: events, record, report (with the fencing token)
    API->>DB: stored only if the token is current
    API-->>UI: live events over SSE
    T->>UI: Abort (optional) → POST /api/runs/{id}/abort
    UI-->>T: verdict + report
```

Scripts can send the same HTTP calls ([design §25](design.md#25-api)).
