# chaos-service

**A tool that breaks our own services on purpose, in a controlled way, to find weaknesses before real failures do.**

You choose a service, a problem (it gets slow, it stops, it loses network) and what "still healthy" means. The tool checks that the system is healthy, causes the problem for a short time, watches what happens, **always undoes it**, and tells you whether the system coped.

It can also raise the traffic step by step and tell you how much a service can take.

This practice is called *chaos engineering*. You don't need to know it, or any of the tools below, to read this page.

> **Where it stands (2026-12-24):** it runs on one computer or in Kubernetes, for one cluster or several, with a web app for testers and a command line, against 10 demo services. So far only local clusters are tried, not a shared environment, and it must not be used on production. Details: [What exists and what comes next](#what-exists-and-what-comes-next).

## Contents

| If you want to… | Read |
|---|---|
| **Use the web app as a tester** | [Guide for testers](docs/tester-guide.md) |
| **Run it for a team, as DevOps** | [Guide for the DevOps team](docs/devops-guide.md): the parts, images, connections and rights, with diagrams |
| Understand the idea and who gains from it | [Why this tool](#why-this-tool) · [What it can break](#what-it-can-break) |
| Know what works today | [What exists and what comes next](#what-exists-and-what-comes-next) |
| See how it works inside | [How an experiment works](#how-an-experiment-works) · [Architecture](#architecture) |
| Know the technologies | [Tools and stack](#tools-and-stack) |
| Run it on your computer | [Set it up on your computer](#set-it-up-on-your-computer) |
| Look something up | [Command line reference](#command-line-reference) · [Tests](#tests) · [Documentation](#documentation) · [Layout](#layout) · [Words used here](#words-used-here) · [Licence](#licence) |

## Why this tool

An application made of many small services has many ways to fail. One slow service can make the services that call it slow too, until customers see errors. Code usually has protection against this (time limits, retries, fallbacks), but nobody knows whether it works until something really breaks.

This tool lets you find out on a quiet afternoon instead of during an outage.

**An example.** The `orders` service calls `payments`. What happens to customers if `payments` needs 2 seconds to answer?

| Without the tool | With the tool |
|---|---|
| You guess, or wait for the day it happens | You make `payments` 2 seconds slow for up to 90 seconds in a test environment |
| You learn from customer complaints | The error rate is measured the whole time. If it gets too high, the tool stops and undoes the fault by itself |
| You repair under pressure | You get a report: **Failed**, `orders` gives up waiting and answers with errors. You fix it and run the same experiment again |

**Who gains what:**

| Who | What they get |
|---|---|
| **Testers / QA** (the first users) | A web app to build and repeat failure tests, without a terminal or knowledge of Kubernetes |
| **Developers** | Proof that time limits, retries and fallbacks work, and a way to repeat a failure as often as needed |
| **Operations** | A known answer to "what happens when X goes down?", and how long recovery takes |
| **Managers and product owners** | Fewer surprises in production, and a written result for each weakness found |

**The questions it answers:**

- What happens when a service or something it depends on goes down or gets slow?
- Does a problem stay in one service, or spread to others?
- Does the system still cope when a rush of requests arrives at the same time?
- How fast does it recover?
- How many requests per second can it take before it breaks?

**The rule above all others:** the tool must never cause an outage it didn't intend. When in doubt it stops and undoes the fault.

## What it can break

| Problem | In plain words | Where | Made by | Status |
|---|---|---|---|---|
| Slow connection | Every answer from a service comes later | Docker | Toxiproxy | ✅ |
| No answer | A service never answers, and whoever asks it waits | Docker | Toxiproxy | ✅ |
| Cut connections | The connection to a service breaks off at once | Docker | Toxiproxy | ✅ |
| Narrow line | Only a little data gets through per second | Docker | Toxiproxy | ✅ |
| Answers in small pieces | An answer arrives in drops, with pauses | Docker | Toxiproxy | ✅ |
| Stop or freeze a container | A copy of a service disappears or hangs | Docker | Docker | ✅ |
| Kill a pod | The same, on Kubernetes | Kubernetes | Kubernetes | ✅ |
| Slow network | Every packet a service sends is delayed | Kubernetes | Chaos Mesh | ✅ |
| Lose packets | Part of the network traffic never arrives | Kubernetes | Chaos Mesh | ✅ |
| Cut off from a service | Two services can't reach each other | Kubernetes | Chaos Mesh | ✅ |
| Name lookup fails | A service can't find the address of another (DNS) | Kubernetes | Chaos Mesh | ✅ |
| Busy CPU | The processor has no time left | Kubernetes | Chaos Mesh | ✅ |
| Full memory | The memory is nearly used up | Kubernetes | Chaos Mesh | ✅ |
| Extra traffic during any fault | Steady, growing, or a sudden rush of requests | Both | k6 | ✅ |
| How much traffic a service can take | Raise the traffic until it breaks | Both | k6 | ✅ |
| Scale to 0 | All copies of a service are gone at once | Kubernetes | Kubernetes | ⬜ planned |

Every case, with its expected result and proof: [scenario catalogue](docs/scenarios.md).

## What exists and what comes next

✅ works today · 🔄 partly there · ⬜ not started

```mermaid
flowchart LR
  P1["✅ Phase 1<br/>Command line"] --> P2["✅ Phase 2<br/>Server and web app"]
  P2 --> P3["✅ Phase 3<br/>More faults and traffic"]
  P3 --> P4["✅ Phase 4<br/>Settings and schedules"]
  P4 --> P5["✅ Phase 5<br/>Jenkins automation"]
  classDef done fill:#d4edda,stroke:#2e7d32,color:#1b5e20
  classDef doing fill:#fff3cd,stroke:#f9a825,color:#5d4037
  classDef todo fill:#eeeeee,stroke:#9e9e9e,color:#424242
  class P1,P2,P3,P4,P5 done
```

| Phase | Already exists | Still to come |
|---|---|---|
| **1 · Command line** ✅ | `chaosctl` runs an experiment from a file · kill pods, stop containers, slow down or cut connections · health checks from Prometheus · guaranteed undo, also after a crash · files or SQL Server as storage · 10 demo services · end-to-end tests | Small optional improvements |
| **2 · Server and web app** ✅ | Web app for testers · accounts with three roles · waiting line for runs · live view · "Stop everything" button · agents that take over from each other · teams that approve experiments on their services · opening hours per environment · messages in Microsoft Teams · [installation in a cluster](deploy/README.md), web app and server in pods of their own | Installing it in your real cluster: needs its name, a host name with certificate and a database |
| **3 · More faults and traffic** ✅ | Six Chaos Mesh faults · the 10 services in a local Kubernetes cluster · extra traffic during a fault, with a limit an administrator sets · how much traffic a service can take · a [guide for testers](docs/tester-guide.md) · a watchdog that undoes a fault when the only agent is gone | — |
| **4 · Settings, schedules, clusters** ✅ | Find old results · a log of who did what · both as a file for Excel · make the safety rules of an environment stricter in the app · experiments that start by themselves, at a time or by surprise · one app for [several clusters](deploy/README.md#one-more-cluster) | Trying it with your real clusters |
| **5 · Jenkins automation** ✅ | A pipeline starts a saved experiment after each deploy and stops the release if a weakness is found · accounts for pipelines with a token that can do nothing else · a [stage to copy](examples/jenkins/Jenkinsfile), proven in a real Jenkins that [you can start on your computer](#start-an-experiment-from-a-pipeline) | Adding the stage to your real pipelines |

**Designed, not built:** a page where an administrator adds real services in the app instead of in the settings file ([design](docs/design.md#221-services-added-in-the-app)).

Today everything runs **on one computer**, on purpose: it should work well there first. The live checklist is [progress.md](docs/progress.md), and choices to revisit when the tool grows are in [scaling-decisions.md](docs/scaling-decisions.md). What we still need to find out is in [open questions](docs/design.md#31-open-questions).

## How an experiment works

An experiment says **what to break**, **for how long**, and **what must stay true** meanwhile. Every run follows the same path:

```mermaid
flowchart TD
  A["1 · Is it allowed?<br/>environment, limits, opening hours,<br/>target free, approved by its team"] -- no --> R["Refused<br/>nothing was broken"]
  A -- yes --> B["2 · Is the system healthy now?"]
  B -- no --> S["Skipped<br/>nothing was broken"]
  B -- yes --> C["3 · Write down how to undo it"]
  C --> D["4 · Cause the problem"]
  D --> E["5 · Watch the health checks"]
  E -- "time is over" --> F["6 · Undo the problem, always"]
  E -- "too bad, or someone pressed Stop" --> F
  F --> G["7 · Is it healthy again?"]
  G --> P["Passed<br/>the system coped"]
  G --> X["Failed<br/>a weakness was found"]
  G --> I["No verdict<br/>ended early or measurements missing"]
  F -- "undo didn't work" --> M["Needs attention<br/>a person must look"]
```

With extra traffic, the traffic starts after step 2 and the health is checked again before anything is broken.

To find **how much traffic a service can take**, nothing is broken at all: the traffic grows step by step and stops at the first step where a health check breaks. The result is **Measured**, for example "holds 100 extra requests/s, breaks at 125". With a goal, it is **Passed** or **Failed**.

An experiment is a form in the web app, or a small file for the command line:

```yaml
apiVersion: chaos/v1
kind: Experiment
metadata: { name: mesh-reviews-latency, team: catalog }
spec:
  environment: mesh                      # where: the demo services in Docker
  target: { kind: toxiproxy }
  fault:                                 # what to break: answers from "reviews" come 1 second later
    type: toxiproxy.latency
    params: { proxy: reviews, latencyMs: 1000, jitterMs: 100 }
  duration: 45s                          # for how long
  steadyState:                           # what must stay true: at most 1 % errors at the entrance
    - name: gateway-error-rate
      query: (sum(rate(demo_http_requests_total{service="gateway",code=~"5.."}[30s])) or vector(0)) / sum(rate(demo_http_requests_total{service="gateway"}[30s]))
      max: 0.01
  abortWhen:                             # stop early when it gets much worse
    - { ref: gateway-error-rate, max: 0.10, for: 15s }
  recovery: { within: 60s }              # how fast it must be healthy again
```

### What keeps it safe

| Protection | What it does |
|---|---|
| **Opt-in** | Only services marked by their owner can be hit. Everything else is refused |
| **Approval** | A service can belong to a team. If someone else starts an experiment on it, the run waits until that team has approved it |
| **Opening hours** | An environment can allow experiments only at certain times, for example while people are at work. A run must also end within them |
| **Limits** | A longest duration, a largest number of targets, and a list of allowed faults per environment. An administrator can make them stricter in the app at any time, never looser than the settings file |
| **Never the last copy** | A fault that stops, kills or disturbs copies of a service leaves healthy copies alone. The faults on a connection (slow, no answer, cut, narrow, in pieces) are different: they affect everyone who calls the service |
| **Undo first** | How to undo a fault is saved **before** it is caused. If that can't be saved, nothing happens |
| **Early stop** | A run ends as soon as a health check crosses its stop limit |
| **Stop everything** | Any signed-in person can stop all runs of the app at once. Only an administrator can allow new ones |
| **Crash safety** | If an agent dies in the middle of a run, another one undoes its fault. If an agent loses the server for 40 seconds, it undoes its fault by itself |
| **One at a time** | A target can't be hit by two experiments together |
| **No blame for a deploy** | If somebody deploys or deletes the tested service in Kubernetes during a run, the run ends, undoes its fault and says so, instead of reporting a weakness |

> **And if everything is gone?** No fault stays forever. A slow connection or a stopped container carries an end time, and the **watchdog**, a small separate program, removes it 2 to 3 minutes after the planned end at the latest, even if the agent, the server and the database are all down. Chaos Mesh faults have their own time limit, about 15 minutes, and Kubernetes replaces a killed pod by itself.

## Architecture

### The big picture

```mermaid
flowchart LR
    T(["Testers"]) --> WEB["Web app<br/>Angular"]
    WEB --> SRV["Chaos server<br/>accounts · rules · waiting line"]
    SRV --> DB[("SQL Server")]
    AG["Agent<br/>one or more per environment"] -- "asks for work, reports back" --> SRV
    D(["Developers, scripts"]) --> CLI["chaosctl run<br/>works without a server"]
    subgraph env["Testing environment"]
        TOOLS["🟩 Toxiproxy · Chaos Mesh<br/>Docker and Kubernetes"]
        K6["🟩 k6"]
        SVC["🟦 10 mock services"]
        PROM["Prometheus"]
        REAL["your actual services"]
    end
    AG & CLI -- "cause and undo faults" --> TOOLS --> SVC
    WD["Watchdog"] -- "removes forgotten faults" --> TOOLS
    AG & CLI -- "start and stop" --> K6 -- "extra traffic" --> SVC
    AG & CLI -- "is it healthy?" --> PROM -- "measures" --> SVC
    SVC -. "replaced by" .-> REAL
    classDef planned stroke-dasharray:5 5
    class REAL planned
```

| Part | Its job | Why it is separate |
|---|---|---|
| **Web app** | The pages people use. It has no rules of its own | In a cluster it is its own pod, without any secret |
| **Chaos server** | Accounts, saved experiments, schedules, safety rules, whose turn it is | It never touches a target itself, so breaking into it isn't enough to break a service |
| **Agent** | Runs the experiment next to the services: causes, watches, undoes | Only the agent needs access to Docker or the cluster. It calls the server, never the other way round. So it can also run in another cluster |
| **Watchdog** | Removes a fault whose agent is gone, after the fault's end time | It must work when everything else is down, so it depends on nothing else |
| **`chaosctl run`** | The same engine without server and web app | For developers and pipelines |
| **SQL Server** | Accounts, experiments, waiting line, results, undo records | Shared, so another agent can finish what one started |

- 🟩 **Toxiproxy, Chaos Mesh and k6 are mandatory in the testing environment.** Each can be replaced by another tool that does the same job, much like changing the database ([how](docs/components.md#mandatory-but-replaceable)).
- 🟦 **The 10 services are mocks.** They stand in for your actual services, in your environment or cluster ([how to switch](docs/components.md#from-the-mock-services-to-your-own)).

### What happens when a tester presses Start

```mermaid
sequenceDiagram
    actor T as Tester
    participant W as Web app
    participant S as Chaos server
    participant A as Agent
    participant X as Fault tool
    participant P as Prometheus
    T->>W: Start
    W->>S: start this experiment
    S->>S: check role, limits, target free
    Note over S: a service of another team:<br/>that team must approve first
    S-->>W: waiting for its turn
    A->>S: any work for me?
    S-->>A: this run is yours
    A->>P: healthy now?
    P-->>A: yes
    A->>S: save how to undo it
    A->>X: cause the fault
    loop every few seconds
        A->>P: still healthy?
        A->>S: I'm alive, here are the numbers
        S-->>W: live view
    end
    A->>X: undo the fault
    A->>P: healthy again?
    A->>S: result and report
    S-->>W: Passed, Failed or no verdict
```

Closing the browser changes nothing: the run belongs to the server and the agent.

### Inside the program

The server, the agent, the watchdog and the command line are **one Go program**, `chaosctl`, started in different ways. In the middle are the rules. Everything that touches the outside world is a replaceable part around it.

```mermaid
flowchart TB
    subgraph ways["Ways to start it"]
        SERVE["chaosctl serve"]
        AGENT["chaosctl agent"]
        RUN["chaosctl run"]
        DOG["chaosctl watchdog"]
    end
    subgraph core["Core: knows no database and no tool"]
        CTL["control<br/>queue, accounts"]
        RNR["runner<br/>the steps of an experiment"]
        SAF["safety · blast · rollback<br/>limits, targets, undo"]
        PORTS["ports<br/>fault · metrics · traffic · storage"]
    end
    subgraph parts["Replaceable parts"]
        F["Faults<br/>Docker · Kubernetes<br/>Toxiproxy · Chaos Mesh"]
        M["Metrics<br/>Prometheus"]
        L["Traffic<br/>k6"]
        ST["Storage<br/>files · SQL Server"]
        NEW["another tool<br/>or database"]
    end
    SERVE --> CTL
    AGENT & RUN --> RNR
    DOG --> PORTS
    CTL & RNR --> SAF
    CTL & RNR & SAF --> PORTS
    F & M & L & ST -. "plug into" .-> PORTS
    NEW -. "plug into" .-> PORTS
    classDef planned stroke-dasharray:5 5
    class NEW planned
```

This is why a new fault tool or database can be added without changing the rules. A new storage must pass the same set of tests as the existing ones ([storage design](docs/design.md#33-storage)).

### The 10 demo services

They imitate a small shop. They are written in four languages, to prove that the tool doesn't care how a service is built. They call each other at random, so a problem in one can be seen in others.

```mermaid
flowchart LR
  LG["load generator<br/>30 requests/s"] --> GW["gateway<br/>Go"]
  GW --> US["users<br/>.NET"] & CA["catalog<br/>Node.js"] & OR["orders<br/>.NET"]
  GW -.-> RE["reviews<br/>Node.js"]
  CA --> PR["pricing<br/>Go"] & IN["inventory<br/>Java"]
  OR --> PA["payments<br/>Java"] & IN & SH["shipping<br/>.NET"]
  PA --> US
  SH -.-> NO["notifications<br/>Go"]
```

Solid: the caller can't answer without it. Dotted: the caller has a fallback. Only the main calls are drawn; [all of them](docs/design.md#321-the-services). The same services run in Docker or in a local Kubernetes cluster.

More depth: [design](docs/design.md) · [map of all components](docs/components.md#2-system-map) · [every request step by step](docs/request-flows.md).

## Tools and stack

**What the tool is built with:**

| Technology | What it is | What we use it for |
|---|---|---|
| **Go** 1.27 | Programming language | `chaosctl`: command line, server, agent and watchdog in one program |
| **Angular** 22, TypeScript | Framework for web pages | The web app, with Angular Material (look), ngx-formly (fault forms) and uPlot (live chart) |
| **nginx** | Web server | Delivers the web app and passes its requests to the server |
| **SQL Server** 2022 | Database | Accounts, experiments, waiting line, results. The command line alone can use plain files |

**The tools it works with:**

| Tool | What it is | What we use it for |
|---|---|---|
| **Docker**, Docker Compose | Runs programs in isolated boxes ("containers"); Compose starts many together | Runs everything on one computer. Also a target: containers can be stopped |
| **Kubernetes** | Runs containers on many machines and replaces those that die. A running copy is a "pod" | The kind of environment real services live in. Pods can be killed |
| **kind** | A small Kubernetes inside one Docker container | A free local cluster to test on |
| **Helm** | Installer for Kubernetes | Installs this tool in a cluster, and Chaos Mesh |
| **Toxiproxy** | Sits between two services and passes their traffic on | Makes a connection slow |
| **Chaos Mesh** | Causes faults inside Kubernetes | Network, name lookup, CPU and memory faults |
| **k6** | Sends many requests to a service | Extra traffic during a fault, and finding how much a service can take |
| **Prometheus** | Collects numbers from services every few seconds | Decides what "healthy" means: error rate, response time |
| **Microsoft Teams** (optional) | Chat for companies | A message in a channel when somebody has to approve a run or look at a problem |

**Tests and automation:** Go tests, Vitest and Playwright (a real browser) for the web app, GitHub Actions on every pull request.
**Works with:** Jenkins, or any other tool that builds and releases software: it starts experiments with [one command](#start-an-experiment-from-a-pipeline).

## Set it up on your computer

| I want to… | Follow | You need |
|---|---|---|
| Try the web app (**start here**) | [A](#a-the-web-app-and-server) | Docker |
| Use the command line | [B](#b-the-command-line) | Docker, Go 1.27+ |
| Try the Kubernetes faults | [C](#c-the-local-kubernetes-cluster) | A, plus kind, kubectl, Helm, Node.js 24 |
| Run the tool itself in a cluster, or in several | [deploy/README.md](deploy/README.md), overview with diagrams: [DevOps guide](docs/devops-guide.md) | A cluster (yours, or the one of C), kubectl, Helm |

**Before you start:**

- Install [Docker Desktop](https://www.docker.com/products/docker-desktop/) (Windows, macOS) or Docker with Compose (Linux), and [Git](https://git-scm.com). We run it with about 8 GB of memory for Docker.
- You don't need .NET, Java or Node.js for the demo services: they are built inside Docker. The first build downloads a lot and takes a while.
- Run every command from the root folder of this repository. They work in PowerShell and in a Linux or macOS shell, unless a comment says otherwise.
- These ports must be free: 8080, 8088, 8089, 8474, 9090. For the cluster also 19090.

```powershell
git clone https://github.com/Mostafaa021/chaos-service.git
cd chaos-service
```

### A. The web app and server

**1. Start the 10 demo services**, with Toxiproxy, Prometheus and a constant flow of requests:

```powershell
docker compose -f examples/mesh/docker-compose.yml up -d --build --wait
```

**2. Create your settings file:**

```powershell
cp examples/server/.env.example examples/server/.env
```

Open `examples/server/.env` and replace these two values. The file is ignored by Git: never commit it.

| Setting | What to enter |
|---|---|
| `MSSQL_SA_PASSWORD` | A new password: 8 or more characters with upper case, lower case and digits. Only letters, digits, `-` and `_` |
| `CHAOS_AGENT_TOKEN` | 32 or more random characters |

**3. Start the web app, server, agent, watchdog and database.** This uses SQL Server Developer edition, which Microsoft licenses for development and testing only; starting it accepts its terms (`ACCEPT_EULA` in the Compose file).

```powershell
docker compose -f examples/server/docker-compose.yml up -d --build --wait
```

**4. Create your account.** It asks for a password:

```powershell
docker compose -f examples/server/docker-compose.yml exec server chaosctl user add YOURNAME --role admin
```

**5. Open http://localhost:8088** and sign in.

> **Only on your own computer:** the agent and the watchdog may control Docker, which gives them full power over the machine.

#### Your first experiment

*"Reviews are nice to have. If they get slow, the shop must still work."*

1. Choose **New experiment** and give it a name. Environment: `mesh`.
2. **What to break:** fault **Slow connection**, proxy `reviews`, latency `1000` milliseconds.
3. **For how long:** `45s`.
4. **Health checks:** **Error rate** of service `gateway`, at most `0.01` (1 %).
5. **Dry run** shows what would be hit and the current numbers. Nothing is broken.
6. **Save and start**, then watch it live. **Abort** ends it early and undoes the fault.

Expected: **Passed**, because `gateway` has a fallback for `reviews`. Everything else a tester can do, with pictures: [guide for testers](docs/tester-guide.md).

#### Roles

| Role | May do |
|---|---|
| `viewer` | See everything, and press **Stop everything** |
| `engineer` | Also create, start, plan and abort experiments, and approve runs on the services of their team |
| `admin` | Also manage users, teams, traffic limits and safety rules, approve for any team, and allow runs again after **Stop everything** |

### B. The command line

It needs only the demo services (step 1 of A), not the server.

```powershell
go build -o bin/chaosctl.exe ./cmd/chaosctl      # Linux, macOS: -o bin/chaosctl, and leave out .exe below
```

```powershell
# Check a file: touches nothing
bin/chaosctl.exe validate --config examples/mesh/chaosctl.yaml examples/experiments/mesh-reviews-latency.yaml

# Show what would be hit: breaks nothing
bin/chaosctl.exe run --config examples/mesh/chaosctl.yaml examples/experiments/mesh-reviews-latency.yaml --dry-run

# Run it. Ctrl+C stops it and undoes the fault
bin/chaosctl.exe run --config examples/mesh/chaosctl.yaml examples/experiments/mesh-reviews-latency.yaml
```

More examples are in [examples/experiments](examples/experiments). Some are refused on purpose: `mesh-too-long` breaks a safety limit, and the `mesh-traffic-*` ones need the web app's settings.

### C. The local Kubernetes cluster

Do A first. The cluster then appears in the web app as a second environment, `cluster`. Install [kind](https://kind.sigs.k8s.io), [kubectl](https://kubernetes.io/docs/tasks/tools/), [Helm](https://helm.sh) and [Node.js 24](https://nodejs.org).

> **Always name the cluster**, as every command here does (`--context kind-chaos`). Your `kubectl` may point to a real, shared cluster.

**1. Stop the demo services in Docker.** Run them in one place at a time, because both together overload the computer:

```powershell
docker compose -f examples/mesh/docker-compose.yml stop
```

**2. Create the cluster and put the service images into it:**

```powershell
kind create cluster --name chaos --config examples/kubernetes/kind-config.yaml
kind load docker-image chaos-mesh/svc-go:latest chaos-mesh/svc-dotnet:latest chaos-mesh/svc-java:latest chaos-mesh/svc-node:latest --name chaos
```

**3. Install Chaos Mesh:**

```powershell
helm repo add chaos-mesh https://charts.chaos-mesh.org
helm install chaos-mesh chaos-mesh/chaos-mesh --version 2.8.10 -n chaos-mesh --create-namespace -f examples/kubernetes/chaos-mesh/values.yaml --kube-context kind-chaos --wait
```

**4. Start the services and Prometheus in the cluster:**

```powershell
kubectl --context kind-chaos apply -f examples/kubernetes/prometheus.yaml -f examples/kubernetes/demo.yaml -f examples/kubernetes/rbac.yaml -f examples/kubernetes/mesh
kubectl --context kind-chaos -n mesh rollout status deploy --timeout=180s
```

**5. Give the agent its own limited access to the cluster.** It is valid for 30 days; run it again after that:

```powershell
node scripts/cluster-agent.mjs
```

**6. Set `CHAOS_CLUSTER_AGENT_TOKEN`** in `examples/server/.env` to another 32 or more random characters, then start the second agent:

```powershell
docker compose -f examples/server/docker-compose.yml -f examples/server/docker-compose.cluster.yml up -d --build --wait
```

Why each piece is set up this way: [cluster](docs/design.md#327-kubernetes-on-kind), [Chaos Mesh](docs/design.md#328-phase-3-lab-k6-and-chaos-mesh), [the 10 services](docs/design.md#3210-the-10-services-in-the-cluster).

### Addresses, stopping and problems

| Address | What |
|---|---|
| http://localhost:8088 | Web app |
| http://localhost:8089/healthz | Chaos server: is it alive? |
| http://localhost:8080/work | Entrance of the demo services |
| http://localhost:9090 | Prometheus of the demo services in Docker |
| http://localhost:19090 | Prometheus in the cluster |

Stop everything and keep your data:

```powershell
docker compose -f examples/server/docker-compose.yml stop
docker compose -f examples/mesh/docker-compose.yml stop
docker stop chaos-control-plane      # only if you made the cluster
```

What did the watchdog clean up? If its log has no line `removed a fault that outlived its run`, it had nothing to do:

```powershell
docker compose -f examples/server/docker-compose.yml logs watchdog
```

| Problem | Likely reason |
|---|---|
| `network chaos-mesh_default not found` | The demo services were never started: do step 1 of A |
| `set CHAOS_AGENT_TOKEN in .env` or a similar message | `examples/server/.env` is missing or incomplete |
| `field … not found in type safety.Config` in a log | The program is older than its settings file, for example after `git pull`. Build it again: step 3 of A, which keeps your data |
| A port is already in use | Another program has it. The ports of the web app and server can be changed in `.env` (`CHAOS_PORT`, `CHAOS_API_PORT`) |
| A run ends in **Error** before anything is broken | No measurements: the services of that environment aren't running |
| The watchdog is `unhealthy` in `docker ps` | It can't reach Toxiproxy or Docker: are the demo services running? Its log says which |
| A run is **Skipped** | The system was already unhealthy, too few healthy copies would be left, or a disruption budget protects the service (the owner's rule for how many pods must stay). The reason says which |
| `this account may not evict pods` | The rights of the agent are older than the program: `kubectl --context kind-chaos apply -f examples/kubernetes/rbac.yaml`, or upgrade the Helm chart |
| `kind load` says `content digest … not found` | See the [workaround](docs/design.md#328-phase-3-lab-k6-and-chaos-mesh) |

## Command line reference

| Command | What it does |
|---|---|
| `chaosctl run FILE` | Run an experiment and always undo it. Ctrl+C aborts and undoes |
| `chaosctl run FILE --dry-run` | Find the targets and check the measurements; break nothing |
| `chaosctl run NAME --server URL` | Run an experiment that is saved in the app, show it live and wait for its result ([for pipelines](#start-an-experiment-from-a-pipeline)) |
| `chaosctl abort --server URL --idempotency-key K` | End the run with this key and wait until its fault is undone. Or give the ID of the run |
| `chaosctl validate FILE...` | Check files against the format and the safety limits |
| `chaosctl query FILE` | Show the current values of an experiment's health checks (or `--env E --promql Q`) |
| `chaosctl cleanup --run-id ID \| --idempotency-key K \| --all` | Undo what a crashed or killed run left behind |
| `chaosctl runs` | List the newest 50 runs, and name every run that still needs a cleanup. `--before ID` shows older ones, `--limit 0` all |
| `chaosctl prune --older-than 90d` | Remove runs that ended long ago, with their reports ([how](#remove-old-runs)). `--dry-run` only counts them |
| `chaosctl storage setup` | Create or update the tables in the database, with a login that may do that. `--print-sql` prints the SQL instead ([when](#settings)) |
| `chaosctl report RUN_ID` | The stored report of a run, as JSON |
| `chaosctl watchdog` | Remove faults that are past their end time, until it is stopped. `--env NAME` limits it to one environment |
| `chaosctl notify test` | Send a test message to Microsoft Teams |
| `chaosctl plugins` | All faults and their settings |
| `chaosctl serve` / `agent` / `user add NAME --role ROLE` | The server, its agents and its accounts |

**Exit codes**, for pipelines: `0` Passed, or Measured · `1` Failed · `2` no verdict, skipped, refused or cancelled · `3` Error · `4` needs a person, the fault may still be active.

### Start an experiment from a pipeline

A pipeline, for example in Jenkins, starts a saved experiment after it installed a new version for testing, and stops the release if the experiment finds a weakness.

1. On the page **Users**, an administrator adds an account with the role `pipeline` and creates its token. Save the token as a secret of the pipeline.
2. The pipeline gives the token to `chaosctl` in the variable `CHAOS_TOKEN` and runs the experiment by its name:

   ```sh
   chaosctl run payments-latency --server https://chaos.example.com \
     --idempotency-key "$JOB_NAME:$BUILD_NUMBER" --junit reports/chaos.xml
   ```

3. The exit code decides: only `0` goes on to production.

The complete stage for Jenkins, also for a build that is stopped: [examples/jenkins/Jenkinsfile](examples/jenkins/Jenkinsfile). How it works: [design §17](docs/design.md#17-jenkins-integration).

**Try it with a Jenkins on your computer.** The app must be running. The first start downloads about 210 MB.

1. Create the account and its token, as in step 1 above. Save an experiment in the app if you have none.
2. Make the settings file, and set the token and a password of your choice in it:

   ```powershell
   Copy-Item examples/jenkins/local/.env.example examples/jenkins/local/.env
   ```

3. Start Jenkins:

   ```powershell
   docker compose -f examples/jenkins/local/docker-compose.yml up -d --build --wait
   ```

4. Open http://localhost:8085 and sign in as `admin`. Open the job **chaos**, choose **Build with Parameters**, and enter the name of the experiment.

To remove this Jenkins with its builds:

```powershell
docker compose -f examples/jenkins/local/docker-compose.yml down -v
```

### Remove old runs

Results stay until somebody removes them. This removes every run that ended more than 90 days ago: its record, its report, and its result in the app. It can't be undone, so count first:

```powershell
docker compose -f examples/server/docker-compose.yml exec server chaosctl prune --older-than 90d --dry-run
```

```powershell
docker compose -f examples/server/docker-compose.yml exec server chaosctl prune --older-than 90d
```

It may run while people test. A run whose fault may still be active always stays, and so does the audit log. Without the server, use `chaosctl prune` with your own `--config` or `--state-dir`; in a cluster, see [deploy/README.md](deploy/README.md#update-and-change).

### Settings

**Storage.** By default the command line keeps files in `--state-dir`. To share runs and target locks between machines, use a SQL Server ([a local one to try](examples/storage/sqlserver)):

```yaml
# chaosctl.yaml
storage:
  provider: sqlserver
  dsnEnv: CHAOSCTL_SQLSERVER_DSN   # the name of the variable with the address, never the address itself
```

chaosctl creates its tables when it starts, if its login may do that. In a company, let an administrator do it once per version: `chaosctl storage setup`, or the SQL that `chaosctl storage setup --print-sql` prints. Then the login of chaosctl only needs to read and write rows. The steps: [deploy/README.md](deploy/README.md#install), number 2.

**Opening hours.** Without them, experiments may run at any time. A run must start and end inside, in the app and on the command line:

```yaml
# chaosctl.yaml
environments:
  mesh:
    windows:
      timezone: Africa/Cairo
      open:
        - { days: [sun, mon, tue, wed, thu], from: "08:00", to: "18:00" }
```

If the file has none, an administrator can set them in the app: page **Safety rules**. There the other limits can be made stricter too. `chaosctl run` obeys these rules when it uses the same database.

**Messages in Microsoft Teams** are optional. They say when a run waits for an approval, needs attention or found a weakness, when everything was stopped, and when a schedule starts an experiment soon or could not start it.

1. In Teams, open the menu **…** next to a channel and choose **Workflows**. Search for "Send webhook alerts to a channel", save it, and copy its address.
2. Write the address into `examples/server/.env`. It is a secret: whoever has it can post into the channel.

   ```
   CHAOS_MSTEAMS_WEBHOOK='https://…'
   ```

3. Restart the server and the watchdog, and send a test message:

   ```powershell
   docker compose -f examples/server/docker-compose.yml up -d --build --wait
   ```

   ```powershell
   docker compose -f examples/server/docker-compose.yml exec server chaosctl notify test
   ```

The command says which channel it used. The link in a message opens only on this computer, because the app runs only here. A team can have a channel of its own: the part `notify` in [chaosctl.yaml](examples/server/chaosctl.yaml).

## Tests

| What | Command | Needs |
|---|---|---|
| Unit tests | `go test ./...` | Go; with Helm the chart is tested too |
| Web app: once | `npm --prefix web ci` | Node.js 24 |
| Web app: lint, tests | `npm --prefix web run lint` and `npm --prefix web test` | |
| Command line, end to end | `go test -tags e2e -timeout 60m -count=1 -v ./test/e2e/` | Docker, [k6](https://grafana.com/docs/k6/latest/set-up/install-k6/) |
| Server and web app, end to end | The same with `E2E_SUITE=server` | Docker, Node.js |
| Cluster, end to end | The same with `E2E_SUITE=cluster` | The cluster of C, Helm, demo services in Docker stopped |
| Several nodes, end to end | The same with `E2E_SUITE=nodes` | Docker, kind; it makes its own cluster of three nodes, from the image of the cluster of C |
| One cluster, basic cases | The same with `E2E_SUITE=pods` | Kubernetes turned on in Docker Desktop (kubeadm), or the cluster of C with `E2E_KUBE_CONTEXT=kind-chaos`. It refuses clusters that are not on this computer |
| A real Jenkins, end to end | The same with `E2E_SUITE=jenkins` | Docker; the first run downloads Jenkins and its plugins, about 210 MB |
| Doc links, anchors, tables | `python scripts/check-docs.py` | Python |
| Diagrams | `npm --prefix scripts/mermaid-check ci`, then `node scripts/mermaid-check/check.mjs` | Node.js |

`E2E_SUITE` is an environment variable: `$env:E2E_SUITE = "server"` in PowerShell, `E2E_SUITE=server` in front of the command elsewhere. The end-to-end tests run the real program, and check after every scenario that no fault is left and everything is healthy. Each run writes a dated report to [docs/reports](docs/reports/). Which suites a change needs, and how to run them on SQL Server: [CLAUDE.md](CLAUDE.md#shipping-gate) and [review 16](docs/review/16-e2e-suite.md).

[GitHub Actions](.github/workflows/ci.yml) checks every pull request: build, unit tests with a real SQL Server, web app and docs. The end-to-end tests run locally.

## Documentation

| Read | To learn |
|---|---|
| [Guide for testers](docs/tester-guide.md) | Use the web app, step by step, without technical knowledge |
| [Guide for the DevOps team](docs/devops-guide.md) | What to run and where: parts, images, connections and rights, with diagrams |
| [In a cluster](deploy/README.md) | Install, update and remove the tool in Kubernetes, command by command |
| [Progress](docs/progress.md) | What is done, in progress and planned |
| [Scenario catalogue](docs/scenarios.md) | Every case the tool covers, its result and proof |
| [Design](docs/design.md) | How each part works and why it was built that way |
| [Request flows](docs/request-flows.md) | Who uses it, and what happens step by step for every request |
| [Components](docs/components.md) | Every part: its role, its stack, whether it is mandatory, what can replace it |
| [Code walkthrough](docs/code-walkthrough.md) | The code explained step by step, with links to the lines |
| [Prometheus how-to](docs/prometheus.md) | Run and write health check queries |
| [Scaling decisions](docs/scaling-decisions.md) | Choices to revisit when the tool grows |
| [Review guide](docs/review/README.md) | One file per component, for reviewers |
| [Demo service contract](examples/mesh/CONTRACT.md) | What every demo service must do, in every language |

### Learn the code, folder by folder

Each main folder has one `README.md`: what the folder and everything in it is for, how to trace a real case through it, and what to check in a review. A good order:

| Step | Open | You will know |
|---|---|---|
| 1 | This page, up to [Architecture](#architecture), and [your first experiment](#your-first-experiment) | What the tool does, and how it feels |
| 2 | [examples](examples/README.md) | What an experiment looks like, and which services it breaks |
| 3 | [cmd](cmd/README.md) | Where the program starts |
| 4 | [internal](internal/README.md) | **The program itself.** Follow one experiment through the code |
| 5 | [web](web/README.md) | The web app |
| 6 | [test](test/README.md) | How it is proven |
| 7 | [deploy](deploy/README.md#review-and-trace-this-folder) | How it is installed in a cluster |
| 8 | [docs](docs/README.md), [scripts](scripts/README.md) | Where to look things up, and the helpers |

**Contributing:** the working rules are in [CLAUDE.md](CLAUDE.md), for people and for Claude. One of them: [a change isn't finished until its documents and this README are up to date](CLAUDE.md#keep-the-documents-up-to-date).

## Layout

```
cmd/chaosctl/                      # the program starts here
internal/
  cli/                             # the commands
  api/ control/                    # chaos server: HTTP, and its rules, waiting line and accounts
  agent/ agentproto/               # chaos agent: runs experiments next to the targets
  runner/                          # the steps of an experiment
  safety/ blast/                   # limits, target lock; which targets are hit
  rollback/ recovery/              # undo a fault; undo the run of a lost agent
  watchdog/                        # remove faults that nobody undid
  notify/                          # messages to people: the port, and msteams/
  experiment/ report/              # the experiment file; the results
  storage/                         # storage port, its tests, and the providers file/ and sqlserver/
  plugins/                         # ports for faults, metrics and traffic
    injector/                      #   docker, kubernetes, toxiproxy, chaosmesh
    metrics/prometheus/  load/k6/
  wiring/                          # puts the parts together
web/                               # Angular app, its browser tests (e2e/) and image
deploy/                            # install the tool in a cluster: guide and Helm chart
examples/
  mesh/                            # the 10 demo services in Docker, one folder per language
  server/                          # web app, server, agent, watchdog and database for one computer
  experiments/                     # sample experiments
  kubernetes/                      # local cluster: the services, Chaos Mesh, access rights
  load/k6/                         # traffic profiles to run by hand
  storage/sqlserver/               # local SQL Server for tests
  jenkins/                         # stage to copy into a Jenkins pipeline, and a Jenkins to try it
test/e2e/                          # end-to-end tests
scripts/                           # doc checks, pictures of the tester guide, access for the cluster agent
docs/                              # see Documentation
```

## Words used here

| Word | Meaning |
|---|---|
| **Service** | One small program of a larger application, such as `payments` |
| **Fault** | The problem we cause on purpose |
| **Target** | What the fault hits: a container, a pod or a connection |
| **Experiment** | The description: what to break, for how long, what must stay healthy |
| **Run** | One execution of an experiment |
| **Dry run** | A rehearsal that shows what would happen and breaks nothing |
| **Health check** (steady state) | A number that must stay within limits, such as the error rate |
| **Traffic limit** | The most extra requests per second a service takes before a health check breaks. Also: the most an administrator allows |
| **Rollback** | Undoing the fault |
| **Blast radius** | How many copies of a service a fault may hit |
| **Environment** | A place with services to test, such as `mesh` (Docker) or `cluster` (Kubernetes) |
| **Mesh** | Services that call each other; here, the 10 demo services. Not to be confused with the tool **Chaos Mesh** |
| **Agent** | The part that carries out experiments, next to the services |
| **Watchdog** | The safety net: removes a fault when no agent is left to undo it |
| **Latency** | How long an answer takes |
| **p99** | The slowest 1 % of requests take at least this long |

## Licence

[MIT](LICENSE): anyone may use, change and share this code, also in a product, as long as the copyright notice stays with it. It comes without any warranty.

This covers the code in this repository. The tools it works with, such as SQL Server, k6, Toxiproxy and Chaos Mesh, are separate programs with licences of their own.
