# The chaos service in a Kubernetes cluster

How to install, update and remove the tool in a cluster, with the Helm chart in [`helm/chaos`](helm/chaos). An overview for the DevOps team, with diagrams of the parts, images and connections: [DevOps guide](../docs/devops-guide.md). To try it on your own computer first, see [Try it locally](#try-it-locally). Why it is built this way: [design §23.1](../docs/design.md#231-the-deployment-in-a-cluster).

You get a web app, a server and two agents. The database is not part of it. If you want to test services in a second cluster too, install this once and then [add the other cluster](#one-more-cluster).

## What you need

| | Details |
|---|---|
| A cluster, and the right to add roles to it | Kubernetes 1.29 or newer |
| [Helm](https://helm.sh) 3 and `kubectl` | On your computer |
| A SQL Server database | Reachable from the cluster. An empty database, and somebody who may create tables and a login there. SQL Server 2016 or newer; tested with 2022 |
| A registry for two images | One the cluster can pull from |
| A host name with a certificate | For example `chaos.example.com`, and an Ingress controller in the cluster |
| Prometheus | It already measures the services you want to test |
| Chaos Mesh | Only for the network, name lookup, CPU and memory faults ([how to install it](#chaos-mesh)) |

## Install

> **Always name the cluster** with `--context` and `--kube-context`. In these commands it is `MY-CLUSTER`.

**1. Build the two images and push them.** Give every build a new version. With the same version, an update changes nothing:

```powershell
docker build --build-arg VERSION=1.0.0 -t registry.example.com/chaosctl:1.0.0 .
docker build -t registry.example.com/chaos-web:1.0.0 web
docker push registry.example.com/chaosctl:1.0.0
docker push registry.example.com/chaos-web:1.0.0
```

**2. Set up the database.** The tool's own login should only read and write rows, so a database administrator creates the tables. This writes the SQL into a file. It doesn't connect to anything:

```powershell
docker run --rm registry.example.com/chaosctl:1.0.0 storage setup --print-sql --provider sqlserver > setup.sql
```

The administrator runs `setup.sql` in the database of the tool, here `chaos`, and then creates the login:

```sql
CREATE LOGIN [chaos_app] WITH PASSWORD = 'A-STRONG-PASSWORD', DEFAULT_DATABASE = [chaos];
CREATE USER [chaos_app] FOR LOGIN [chaos_app];
GRANT SELECT, INSERT, UPDATE, DELETE ON SCHEMA::[chaos] TO [chaos_app];
```

If the login of the tool may create tables, skip this step: the server then creates them at its first start.

**3. Write the secrets into a file `chaos.env`**, outside of the repository, without quotes. In the password, characters such as `@` or `/` must be written as `%40` or `%2F`:

```
CHAOSCTL_SQLSERVER_DSN=sqlserver://chaos_app:PASSWORD@sql.example.com:1433?database=chaos&encrypt=true
CHAOS_AGENT_TOKEN=32 or more random characters
CHAOS_MSTEAMS_WEBHOOK=optional, for messages in Microsoft Teams
```

Create the Secret, then delete the file:

```powershell
kubectl --context MY-CLUSTER create namespace chaos
kubectl --context MY-CLUSTER -n chaos create secret generic chaos --from-env-file=chaos.env
```

**4. Write your settings into `my-values.yaml`.** All of them are explained in [values.yaml](helm/chaos/values.yaml); a complete example is [the one for the local cluster](../examples/kubernetes/deploy/values.yaml):

```yaml
host: chaos.example.com
ingress: { className: nginx, tlsSecret: chaos-certificate }
images: { chaosctl: registry.example.com/chaosctl, web: registry.example.com/chaos-web, tag: 1.0.0 }

agent:
  namespaces: [shop]          # the agent may break something here and nowhere else

config:
  environments:
    test:
      prometheus: { url: "http://prometheus.monitoring:9090" }
      docker: {}
      kubernetes:
        kubeconfig: /etc/chaos/kubeconfig   # these two lines stay as they are
        contexts: [in-cluster]
        services:                           # what testers can pick
          - { name: orders, namespace: shop, selector: { app: orders } }
      agentTokenEnv: CHAOS_AGENT_TOKEN
      allowedFaults: [kubernetes.pod-kill]
      maxConcurrentRuns: 1
```

**5. The owner of each namespace opts in:**

```powershell
kubectl --context MY-CLUSTER label namespace shop chaos.company/enabled=true
```

With Chaos Mesh, also its own opt-in:

```powershell
kubectl --context MY-CLUSTER annotate namespace shop chaos-mesh.org/inject=enabled
```

**6. Install, and create the first administrator.** The second command asks for a password:

```powershell
helm --kube-context MY-CLUSTER install chaos deploy/helm/chaos -n chaos -f my-values.yaml --wait
```

```powershell
kubectl --context MY-CLUSTER -n chaos exec -it deploy/chaos-server -- chaosctl user add YOURNAME --role admin
```

Open `https://chaos.example.com`. Begin with a **dry run**: it finds the services and measures them, and breaks nothing.

## Chaos Mesh

Only needed for the network, name lookup, CPU and memory faults. Killing pods works without it. **Ask your security team first:** its daemon runs privileged on every node.

Its default settings don't fit most clusters, so write these into `chaos-mesh-values.yaml`:

```yaml
chaosDaemon:                    # the default is Docker, but most clusters run containerd
  runtime: containerd
  socketPath: /run/containerd/containerd.sock
controllerManager:
  enableFilterNamespace: true   # only namespaces that opted in (step 5)
dashboard:
  create: false                 # this tool doesn't use it, and it would open a port on every node
```

This shows what your nodes run:

```powershell
kubectl --context MY-CLUSTER get nodes -o wide
```

```powershell
helm repo add chaos-mesh https://charts.chaos-mesh.org
helm --kube-context MY-CLUSTER install chaos-mesh chaos-mesh/chaos-mesh --version 2.8.10 -n chaos-mesh --create-namespace -f chaos-mesh-values.yaml --wait
```

Then add the faults that testers may use to `allowedFaults` of the environment, for example `chaosmesh.network-delay` ([all names](helm/chaos/values.yaml)), and upgrade the chart.

## Update and change

| To | Do |
|---|---|
| Install a new version | First set up its tables: step 2 again, with the image of the new version, but without the login. The version that is running goes on with them. Then change `images.tag` and upgrade as in the next line. Do both soon after each other: if the old server restarts in between, it asks for the new version. If you forget the tables, `helm` gives up after 5 minutes: people notice nothing, the old server stays, and the log of the new one says what is missing |
| Change a setting | Change `my-values.yaml`, then `helm --kube-context MY-CLUSTER upgrade chaos deploy/helm/chaos -n chaos -f my-values.yaml --wait` |
| Change a secret | Create the Secret again, then `kubectl --context MY-CLUSTER -n chaos rollout restart deployment` |
| Let a pipeline such as Jenkins start experiments | Nothing here: it uses the same address as people, with [a token of its own](../docs/tester-guide.md#let-a-pipeline-start-experiments). It must be able to reach that address |
| Remove old results | `kubectl --context MY-CLUSTER -n chaos exec deploy/chaos-server -- chaosctl prune --older-than 90d --dry-run` counts the runs that ended before. Without `--dry-run` it removes them for good; the audit log stays ([more](../README.md#remove-old-runs)) |
| Let the agent work in one more namespace | Add it to `agent.namespaces`, upgrade, and label the namespace (step 5) |
| Take a namespace away | First make sure that no experiment runs there: the agent loses its rights at once and could not undo a fault. Then take it out of `agent.namespaces` and upgrade |

An experiment that is active during an update of the agent is undone first and ends without a verdict. Start it again afterwards.

## One more cluster

The tool runs in one cluster and can test services in any number of them. Every further cluster gets only agents, which call the tool over https. Testers choose the cluster through the environment ([design §23](../docs/design.md#23-several-clusters)).

In this example the tool runs in `MY-CLUSTER`, and `OTHER-CLUSTER` is new. Its environment is called `perf`.

**1. Ask both clusters for their ID.** It keeps an agent with the wrong token from breaking services in the wrong cluster:

```powershell
kubectl --context MY-CLUSTER get namespace kube-system -o jsonpath='{.metadata.uid}'
```

```powershell
kubectl --context OTHER-CLUSTER get namespace kube-system -o jsonpath='{.metadata.uid}'
```

**2. Give all environments a file of their own.** Move the whole block `config` from `my-values.yaml` into `environments.yaml`, and add the new environment. Both installations get this file, so they can't drift apart:

```yaml
config:
  environments:
    test:                       # as before, with one more line
      # …
      kubernetes:
        clusterId: ID-OF-MY-CLUSTER
        # …
    perf:                       # the new one
      prometheus: { url: "http://prometheus.monitoring:9090" }   # as seen from OTHER-CLUSTER
      docker: {}
      kubernetes:
        kubeconfig: /etc/chaos/kubeconfig   # these two lines stay as they are
        contexts: [in-cluster]
        clusterId: ID-OF-OTHER-CLUSTER
        services:
          - { name: orders, namespace: shop, selector: { app: orders } }
      agentTokenEnv: CHAOS_AGENT_TOKEN_PERF
      allowedFaults: [kubernetes.pod-kill]
      maxConcurrentRuns: 1
```

**3. Tell the server the token of the new environment.** Add the line `CHAOS_AGENT_TOKEN_PERF=32 or more random characters` to `chaos.env` and create the Secret again. Use another token than for the first environment.

**4. Open the way in for agents.** Add this to `my-values.yaml`. The annotations are those of ingress-nginx; other controllers have their own. The first one lets big reports through, the second one is optional and lets only the other cluster in:

```yaml
ingress:
  agents:
    enabled: true
    annotations:
      nginx.ingress.kubernetes.io/proxy-body-size: 32m
      nginx.ingress.kubernetes.io/whitelist-source-range: 203.0.113.10/32
networkPolicy: { ingressNamespace: ingress-nginx }   # the namespace of the Ingress controller
```

```powershell
helm --kube-context MY-CLUSTER upgrade chaos deploy/helm/chaos -n chaos -f environments.yaml -f my-values.yaml --wait
```

**5. Install the agents in the other cluster.** Their file `perf-values.yaml`:

```yaml
images: { chaosctl: registry.example.com/chaosctl, tag: 1.0.0 }   # the same version as in the first cluster
agent:
  serverUrl: https://chaos.example.com   # with this line, only agents are installed
  namespaces: [shop]
```

The Secret there has one entry, the token of step 3. Here its name is always `CHAOS_AGENT_TOKEN`. Write `CHAOS_AGENT_TOKEN=…` into a file `perf.env`, and delete the file afterwards:

```powershell
kubectl --context OTHER-CLUSTER create namespace chaos
kubectl --context OTHER-CLUSTER -n chaos create secret generic chaos --from-env-file=perf.env
kubectl --context OTHER-CLUSTER label namespace shop chaos.company/enabled=true
helm --kube-context OTHER-CLUSTER install chaos deploy/helm/chaos -n chaos -f environments.yaml -f perf-values.yaml --wait
```

**6. Check it.** The dashboard no longer says that `perf` has no agent. Begin with a **dry run** there. If no agent appears, its log says why:

```powershell
kubectl --context OTHER-CLUSTER -n chaos logs -l app.kubernetes.io/component=agent
```

| Later | Do |
|---|---|
| The certificate is from an authority of your own | `kubectl --context OTHER-CLUSTER -n chaos create configmap company-ca --from-file=ca.crt`, and `agent.caConfigMap: company-ca` in `perf-values.yaml` |
| Install a new version, or change `environments.yaml` | Upgrade the first cluster, then the others right after it |
| A cluster was created again | It has a new ID: change `clusterId`, then upgrade both |
| Take a cluster away | [Remove](#remove) the agents there first. Then take its environment out of `environments.yaml` and upgrade the first cluster. Its old results stay |

## Remove

**The agents first.** They undo what is active, which needs their rights. `helm uninstall` alone takes the rights away at the same moment. A Chaos Mesh fault then stays until its own time limit, at most 15 minutes with the default settings:

```powershell
kubectl --context MY-CLUSTER -n chaos scale deploy/chaos-agent --replicas=0
kubectl --context MY-CLUSTER -n chaos wait --for=delete pod -l app.kubernetes.io/component=agent --timeout=6m
helm --kube-context MY-CLUSTER uninstall chaos -n chaos
```

Your Secret and the database stay. After a new `helm install` with the same database, accounts, experiments and results are back.

## Try it locally

On the local cluster of the [README, part C](../README.md#c-the-local-kubernetes-cluster), steps 1 to 4. It needs a SQL Server that the cluster can reach; this one is thrown away afterwards. Choose a password with upper case, lower case and digits. The database needs about 20 seconds to start; if the second command can't connect, repeat it:

```powershell
docker run -d --name chaos-db --network kind -e ACCEPT_EULA=Y -e MSSQL_PID=Developer -e "MSSQL_SA_PASSWORD=YOUR-PASSWORD" mcr.microsoft.com/mssql/server:2022-latest
docker exec chaos-db /opt/mssql-tools18/bin/sqlcmd -C -S localhost -U sa -P "YOUR-PASSWORD" -Q "CREATE DATABASE chaos"
```

Build the images, bring them into the cluster, and install. In `chaos.env` the address is `sqlserver://sa:YOUR-PASSWORD@chaos-db:1433?database=chaos&encrypt=true&TrustServerCertificate=true`:

```powershell
docker compose -f examples/server/docker-compose.yml build server web
kind load docker-image chaos-service/chaosctl:latest chaos-service/web:latest --name chaos
kubectl --context kind-chaos create namespace chaos
kubectl --context kind-chaos -n chaos create secret generic chaos --from-env-file=chaos.env
helm --kube-context kind-chaos install chaos deploy/helm/chaos -n chaos -f examples/kubernetes/deploy/values.yaml --wait
```

```powershell
kubectl --context kind-chaos -n chaos exec -it deploy/chaos-server -- chaosctl user add YOURNAME --role admin
```

After a change in the code, build and load the images again, then `kubectl --context kind-chaos -n chaos rollout restart deployment`: their name stays the same here, so an upgrade would change nothing.

There is no Ingress on the local cluster. This makes the app available at http://localhost:8087 for as long as it runs:

```powershell
kubectl --context kind-chaos -n chaos port-forward service/chaos-web 8087:80
```

Afterwards:

```powershell
helm --kube-context kind-chaos uninstall chaos -n chaos
kubectl --context kind-chaos delete namespace chaos
docker rm -f chaos-db
```

## Problems

| Problem | Likely reason |
|---|---|
| `set host`, `set images.tag` or a similar message from Helm | That setting is missing in your values file |
| Pods stay in `CreateContainerConfigError` | The Secret is missing, or has no entry `CHAOS_AGENT_TOKEN`. The pods start by themselves once it is there |
| Pods stay in `ImagePullBackOff` | The cluster can't get the images: check their names, and `images.pullSecrets` |
| The server restarts again and again | `kubectl … logs deploy/chaos-server` says why: usually the address or password of the database, or a mistake in the settings |
| The server runs but is not `Ready` | It can't reach the database. It goes on by itself when the database is back |
| Everything runs, but the page doesn't open | The Ingress: its class, its certificate, the host name in DNS. With `networkPolicy.ingressNamespace`, the name must be that of the Ingress controller |
| An agent of another cluster restarts again and again | Its log says why. `runs in the cluster …, but environment … belongs to the cluster …`: it has the token of another environment, or `clusterId` is wrong. `401`: the token is not the one in the Secret of the server |
| An agent of another cluster says `404`, `certificate` or `can't start yet` | `404`: `ingress.agents.enabled` is not set. `certificate signed by unknown authority`: `agent.caConfigMap` is missing. A timeout: a firewall between the clusters |
| A run ends with `Error` and `forbidden` | The namespace is not in `agent.namespaces` |
| A run is refused: "not labelled" | Step 5 is missing |
| Killing pods works, but a Chaos Mesh fault doesn't start | The annotation of step 5 is missing, or `chaosDaemon` names the wrong container runtime |
| A run ends with `Error` before anything is broken | The agent can't reach Prometheus, or Prometheus has no numbers for the services |

## Review and trace this folder

For someone who reads the code instead of installing the tool. Everything is in one [Helm](https://helm.sh) chart, a package of Kubernetes files: [helm/chaos](helm/chaos).

| File | What it does |
|---|---|
| [values.yaml](helm/chaos/values.yaml) | All settings, each with an explanation |
| [server.yaml](helm/chaos/templates/server.yaml), [web.yaml](helm/chaos/templates/web.yaml), [agent.yaml](helm/chaos/templates/agent.yaml) | The three parts that run |
| [rbac.yaml](helm/chaos/templates/rbac.yaml) | What an agent may do in the cluster |
| [config.yaml](helm/chaos/templates/config.yaml) | Turns the settings into `chaosctl.yaml`, and refuses wrong values |
| [networkpolicy.yaml](helm/chaos/templates/networkpolicy.yaml), [ingress.yaml](helm/chaos/templates/ingress.yaml) | Who may talk to whom, and the way in |

**Trace it:** take one setting, for example `agent.namespaces`. Read it in [values.yaml](helm/chaos/values.yaml), search for it in the templates, then see what comes out. This only prints the files and installs nothing:

```powershell
helm template chaos deploy/helm/chaos --kube-version 1.34.0 --values examples/kubernetes/deploy/values.yaml
```

**Review it:** begin with `rbac.yaml`.

- Does an agent have a right that it doesn't need?
- Is a secret only referred to, never written into a file?
- Does a pod stop cleanly, so that an agent can undo its fault first?

More: [review 32](../docs/review/32-cluster-deployment.md) · [review 36, several clusters](../docs/review/36-several-clusters.md) · the proof: [deploy_test.go](../test/e2e/deploy_test.go)
