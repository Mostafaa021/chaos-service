# For the DevOps team: what to run, and where

[← Start page](../README.md) · [How to install, command by command](../deploy/README.md)

The chaos service breaks something on purpose in a test environment, for example it kills a pod, and measures whether the services cope. This page shows its parts, the images, the connections and the rights it needs.

## In short

| Question | Answer |
|---|---|
| Kubernetes or Docker Compose? | **Kubernetes**, as soon as more than one person uses it. Compose is for trying it on one computer ([why](#kubernetes-or-docker-compose)) |
| Which images do we build? | **Two:** `chaosctl` (server and agent) and `chaos-web` (web app) |
| What do we install from others? | **Chaos Mesh**, for network, name lookup, CPU and memory faults. Killing pods works without it |
| What must be there already? | SQL Server, Prometheus, an Ingress controller with a certificate, and a registry |
| What about Toxiproxy? | **Not in the cluster.** Chaos Mesh slows down and cuts connections there. Toxiproxy belongs to the setup on one computer |
| And k6, the watchdog, the 10 demo services? | k6 is inside the image `chaosctl`. The other two are not needed in the cluster |

## Kubernetes or Docker Compose?

| | Kubernetes | Docker Compose |
|---|---|---|
| **Use it for** | **Your testers and your services** | Trying the tool with the 10 demo services |
| Installed with | One Helm chart, [deploy/helm/chaos](../deploy/helm/chaos) | [examples/server](../examples/server/docker-compose.yml) |
| It can break | Pods in the namespaces you list: kill, network, name lookup, CPU, memory | Containers on the same computer: stop them, or disturb connections that go through Toxiproxy |
| When a part fails | Kubernetes starts it again. A second agent undoes a fault if the first one is lost | It starts again on the same computer. If the computer is off, everything is off |
| Rights it needs | An account that is limited to those namespaces | The Docker socket, which means full control of that computer |
| Address | `https`, with your host name | `http://localhost:8088`, only from the same computer |
| Database | Your SQL Server, with your backups | A Developer edition in a container. Its licence doesn't allow production use |

The chart is [proven on a local cluster](scenarios.md#23-the-tool-in-a-cluster), not yet on a real one. Begin with a test cluster, one namespace and a dry run, which breaks nothing.

## What runs where

```mermaid
flowchart TB
  U["Testers' browsers, Jenkins"] -->|https| I["Ingress controller"]
  subgraph K["Kubernetes cluster"]
    I
    subgraph C["Namespace chaos: our Helm chart"]
      W["web ×1<br/>image chaos-web"]
      S["server ×1<br/>image chaosctl"]
      A["agent ×2<br/>image chaosctl"]
    end
    API["Kubernetes API"]
    PR["Prometheus"]
    subgraph M["Namespace chaos-mesh: its own Helm chart"]
      CC["controller ×3"]
      CD["daemon<br/>one on each node"]
      DN["DNS server ×1"]
    end
    subgraph T["Namespaces of your services, opted in"]
      P["your services"]
    end
  end
  DB[("SQL Server<br/>outside of the cluster")]
  TE["Microsoft Teams<br/>optional"]
  I --> W --> S
  A -->|"asks for work"| S
  S --> DB
  S -.-> TE
  A -->|"is it healthy?"| PR -->|measures| P
  A -->|"kill a pod, order a fault"| API
  CC -->|"reads the order"| API
  CC --> CD -->|"disturbs the pods"| P
  DN -->|"wrong answers<br/>during a DNS fault"| P
  classDef ours fill:#dbeafe,stroke:#1d4ed8,color:#111827
  classDef mesh fill:#dcfce7,stroke:#15803d,color:#111827
  classDef yours fill:#f3f4f6,stroke:#6b7280,color:#111827
  class W,S,A ours
  class CC,CD,DN mesh
  class I,API,PR,P,DB,TE,U yours
```

🟦 You build and install it · 🟩 You install it from the Chaos Mesh project · ⬜ You have it already

| Part | Its job | If it is down |
|---|---|---|
| **web** | Shows the pages and passes requests to the server | Nobody can open the app. Runs go on |
| **server** | Accounts, rules, waiting line, results | An agent that can't reach it for 40 seconds undoes its fault by itself |
| **agent** | Runs the experiment: causes the fault, watches, undoes it | The second agent undoes the fault |
| **Chaos Mesh** | Carries out the network, name lookup, CPU and memory faults | Only killing pods works |
| **SQL Server** | Keeps accounts, experiments and results | The server waits until it is back |

## The images

```mermaid
flowchart LR
  subgraph R["This repository"]
    D1["Dockerfile"]
    D2["web/Dockerfile"]
  end
  K6["k6<br/>copied in from its public image"] --> I1
  D1 --> I1["chaosctl"]
  D2 --> I2["chaos-web"]
  subgraph G["Your registry"]
    I1
    I2
  end
  I1 --> S["server<br/>chaosctl serve"]
  I1 --> A["agent<br/>chaosctl agent"]
  I1 -.-> J["Jenkins stage<br/>chaosctl run --server"]
  I2 --> W["web<br/>nginx and the app"]
  classDef ours fill:#dbeafe,stroke:#1d4ed8,color:#111827
  class I1,I2,S,A,W ours
```

Server and agent are the same image with another command, so both always have the same version.

| Image | From | Pods | Asks for, each pod | At most |
|---|---|---|---|---|
| `chaos-web` | You build it from [web](../web/Dockerfile) | web ×1 | 10m CPU, 32 MiB | 128 MiB |
| `chaosctl` | You build it from [Dockerfile](../Dockerfile) | server ×1 | 50m CPU, 64 MiB | 512 MiB |
| `chaosctl` | The same image | agent ×2 | 100m CPU, 128 MiB | 1 GiB |
| `chaos-mesh:v2.8.10` | Chaos Mesh, `cr.chaos-mesh.dev/chaos-mesh` | controller ×3 | 25m CPU, 256 MiB | No limit set |
| `chaos-daemon:v2.8.10` | The same | One on each node | Nothing set | No limit set |
| `chaos-coredns:v0.2.8` | The same | DNS server ×1 | 100m CPU, 70 MiB | No limit set |

- The computer that builds the images needs Docker Hub, for the base images `golang`, `alpine`, `node`, `nginxinc/nginx-unprivileged` and `grafana/k6`, and the Go and npm packages.
- **Give every build a new version.** With the same version, an update changes nothing.
- The 1 GiB of an agent is enough for about 1,000 extra requests per second ([measured](scaling-decisions.md#1-traffic-from-more-than-one-machine)).

**You don't need these images in the cluster:**

| Image | Why not |
|---|---|
| `ghcr.io/shopify/toxiproxy` | A service must call its dependency **through** Toxiproxy, so the address in every service would have to change. With Chaos Mesh, the services stay as they are |
| A watchdog | It removes forgotten Toxiproxy and Docker faults. Chaos Mesh ends its faults by itself, and Kubernetes replaces a killed pod |
| `grafana/k6` | Already inside `chaosctl` |
| `chaos-mesh/svc-*`, load generator | They stand in for your services on a computer |
| `chaos-dashboard` | A web page of Chaos Mesh that this tool doesn't use. Its chart installs it by default and opens a port on every node, so our settings leave it out |

If you want Toxiproxy in the cluster later, for example for a dependency outside of it: an agent can use it, but this wasn't tried in a cluster, the chart doesn't install it, and it needs the watchdog too.

## Connections to allow

```mermaid
flowchart LR
  U["Browser, Jenkins"] -->|443| I["Ingress"]
  X["Agents of<br/>other clusters"] -->|"443, only /agent/"| I
  I -->|8080| W["web"]
  I -->|"8080, only for<br/>other clusters"| S
  W -->|8080| S["server"]
  A["agent"] -->|8080| S
  S -->|1433| DB[("SQL Server")]
  S -.->|443| TE["Teams"]
  A -->|443| API["Kubernetes API"]
  A -->|"9090, or yours"| PR["Prometheus"]
  A -.->|"the addresses you list"| L["services that get<br/>extra traffic"]
```

Dotted: only if you use it. Three things to know:

- **Nobody connects to an agent.** It only calls out, so a cluster behind a firewall needs no opening for it.
- **The chart limits who may come in**, with NetworkPolicies: only web and agents reach the server. Set `networkPolicy.ingressNamespace` so that only the Ingress reaches web. Outgoing connections aren't limited. If your cluster blocks them, allow the arrows that leave `web`, `server` and `agent`, and name lookup.
- **Chaos Mesh** needs its own connections: the Kubernetes API calls the controller (port 10250), the controller calls the daemons (31767) and the DNS server (9288), and pods ask the DNS server (port 5353) during a DNS fault.

## What each part may do

| Part | Rights in the cluster | Secrets | Runs as |
|---|---|---|---|
| web | None | None | Normal user, read-only file system |
| server | None | Database address, agent tokens, Teams address | The same |
| agent | In the namespaces you list: read and evict pods, read workloads and disruption budgets, create and delete three kinds of Chaos Mesh objects. In the whole cluster: read namespaces, to see the opt-in | Its own token | The same |
| **Chaos Mesh daemon** | **Privileged on every node**, and sees all its processes | Its own certificates | `root` |

**Ask your security team about the last row first.** Without Chaos Mesh, killing pods still works, and everything else can follow later.

- Our three parts fit the strictest [Pod Security level](https://kubernetes.io/docs/concepts/security/pod-security-standards/), `restricted`. The namespace `chaos-mesh` needs `privileged`.
- A namespace can only be hit after its owner opted in, for this tool with a label and for Chaos Mesh with an annotation.
- Whoever installs the chart needs the right to create a ClusterRole. For Chaos Mesh, also custom resources and webhooks.

## Who does what, and in which order

```mermaid
flowchart TB
  A1["1 · DevOps<br/>build two images and<br/>push them to the registry"]
  B1["2 · Database administrator<br/>create the database,<br/>the tables and a login"]
  A2["3 · DevOps<br/>create the namespace<br/>and its Secret"]
  A3["4 · DevOps<br/>install Chaos Mesh"]
  C1["5 · Owner of each service<br/>opt the namespace in"]
  A4["6 · DevOps<br/>install our chart, create<br/>the first administrator"]
  E1["7 · QA<br/>add the testers in the app,<br/>begin with a dry run"]
  A1 --> B1 --> A2 --> A3 --> C1 --> A4 --> E1
  classDef ours fill:#dbeafe,stroke:#1d4ed8,color:#111827
  classDef yours fill:#f3f4f6,stroke:#6b7280,color:#111827
  class A1,A2,A3,A4 ours
  class B1,C1,E1 yours
```

Every command is in the [installation guide](../deploy/README.md).

**Decide before you start:**

- [ ] Which test cluster, and which namespaces may be hit?
- [ ] Which registry, and who pushes a new version?
- [ ] Which SQL Server, and who creates the tables?
- [ ] Which host name, and which certificate?
- [ ] The address of Prometheus, as seen from inside the cluster. It must measure errors and response times of the services
- [ ] May Chaos Mesh run there, with a privileged daemon?
- [ ] Do the services have at least two copies and health checks? Otherwise nothing is killed: a run is refused or skipped

**Later:** [updates and changes](../deploy/README.md#update-and-change) · [a second cluster gets only agents](../deploy/README.md#one-more-cluster) · [Jenkins](../README.md#start-an-experiment-from-a-pipeline) · [remove it](../deploy/README.md#remove)

## The setup on one computer

This is what Docker Compose starts today. It is the place for Toxiproxy, and it needs no cluster. The agent causes and undoes the faults; the watchdog only removes those that were forgotten. Blue and the database are the Compose project `chaos-server`, the rest is `chaos-mesh`:

```mermaid
flowchart LR
  U["Browser<br/>localhost:8088"] --> W["web"] --> S["server"] --> DB[("SQL Server<br/>Developer edition")]
  A["agent"] -->|"asks for work"| S
  WD["watchdog"]
  A -->|"is it healthy?"| PR["Prometheus"]
  A --> TX["Toxiproxy<br/>between the services"]
  A --> DK["Docker on<br/>this computer"]
  WD --> TX
  WD --> DK
  PR -->|measures| SV["10 demo services"]
  TX -->|"slows or cuts<br/>connections"| SV
  DK -->|"stops containers"| SV
  classDef ours fill:#dbeafe,stroke:#1d4ed8,color:#111827
  classDef tool fill:#dcfce7,stroke:#15803d,color:#111827
  classDef yours fill:#f3f4f6,stroke:#6b7280,color:#111827
  class W,S,A,WD ours
  class TX tool
  class U,DB,PR,SV,DK yours
```

| | Image | Port on the computer |
|---|---|---|
| web | `chaos-service/web` | 8088 |
| server | `chaos-service/chaosctl` | 8089, only for developers |
| agent, watchdog | `chaos-service/chaosctl` | None |
| Database | `mcr.microsoft.com/mssql/server:2022-latest` | None |
| Toxiproxy | `ghcr.io/shopify/toxiproxy:2.12.0` | 8474 |
| Prometheus | `prom/prometheus:v3.5.0` | 9090 |
| gateway, the entrance of the demo services | `chaos-mesh/svc-go` | 8080 |

How to start it: [README, part A](../README.md#a-the-web-app-and-server).
