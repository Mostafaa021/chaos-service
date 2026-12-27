# 32 · The tool in a cluster

🟨 Integration + 🟪 Test code · Helm chart, Go `testing` · [`deploy/helm/chaos`](../../deploy/helm/chaos), [`chart_test.go`](../../internal/wiring/chart_test.go), [`deploy_test.go`](../../test/e2e/deploy_test.go) · 30 min · [back to the guide](README.md)

## Role

Installs the web app, the server and two agents in a Kubernetes cluster with one command. The programs are the same as on one computer.

If you drop it, the setup on one computer goes on as before, and a shared installation has to be put together by hand.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §23.1](../design.md#231-the-deployment-in-a-cluster) | What is in the cluster and what isn't, and what each part may do |
| 2 | [deploy/README.md](../../deploy/README.md) | What somebody does to install, update and remove it |
| 3 | [values.yaml](../../deploy/helm/chaos/values.yaml) | Every setting |
| 4 | [rbac.yaml:26](../../deploy/helm/chaos/templates/rbac.yaml#L26) ★ | The agent's rights: one role per listed namespace, none for the whole cluster but reading namespaces |
| 5 | [config.yaml:21](../../deploy/helm/chaos/templates/config.yaml#L21) | How the agent uses the account of its pod |
| 6 | [agent.yaml:28](../../deploy/helm/chaos/templates/agent.yaml#L28) | Time to undo a fault before the pod ends |
| 7 | [server.yaml:37](../../deploy/helm/chaos/templates/server.yaml#L37) | Ready means "the database answers"; alive doesn't, so a database problem restarts nothing |
| 8 | [_helpers.tpl:38](../../deploy/helm/chaos/templates/_helpers.tpl#L38) | Why an old pod waits 5 seconds before it stops |
| 9 | [networkpolicy.yaml:15](../../deploy/helm/chaos/templates/networkpolicy.yaml#L15) | Who may call whom |
| 10 | [agent.go:180](../../internal/agent/agent.go#L180) | What people read when an update ended their run |
| 11 | [deploy_test.go:77](../../test/e2e/deploy_test.go#L77) | How the tests install it, with https in front |

## How it works

```mermaid
flowchart LR
    V["my-values.yaml"] --> H["helm upgrade --install"]
    H --> C["ConfigMap<br/>chaosctl.yaml, kubeconfig"]
    H --> D["Deployments<br/>web · server · agent"]
    H --> R["Role + binding<br/>per listed namespace"]
    Y["You: Secret with<br/>database and tokens"] --> D
    C -- "a change restarts<br/>server and agents" --> D
    R --> A["account of the agent"] --> D
```

## Review checklist

- [ ] The agent can do nothing outside the namespaces in `agent.namespaces`. In them it can evict pods and make three kinds of Chaos Mesh objects, and change nothing else.
- [ ] No secret is in the chart, in its values or in Helm's history.
- [ ] The web pod gets no secret, and nobody but web and agents reaches the server.
- [ ] No pod runs as root or can write to its own file system.
- [ ] An update or a removal during a run leaves no fault behind.

## Metrics

None of its own. `kubectl get pods` shows whether the server reaches its database (`READY`).

## Code review

A high-effort review and the end-to-end tests found [CR65–CR68](README.md#code-review-findings-on-the-deployment-cr65cr68), all fixed.

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | Tried on the local cluster only, with a small proxy in the role of the Ingress | Your cluster is the next step. It needs its name, a host name with certificate, a registry and a database from you |
| 2 | `helm uninstall` alone, or a namespace taken off the list, takes the agent's rights away before it has undone a fault. Chaos Mesh then ends it by its time limit | The [guide](../../deploy/README.md#remove) says: agents first, and no experiment in that namespace |
| 3 | One server. After a crash the app is away for some seconds; an active run goes on | [Scaling decision 4](../scaling-decisions.md#4-more-than-one-server) |
| 4 | Outgoing connections are not limited by the NetworkPolicy | The addresses of database, Prometheus and Teams differ everywhere. Add a policy of your own if your rules ask for it |
| 5 | An agent that hangs is not restarted: it has no address to ask | Its lease ends and the other agent takes over |
| 6 | One installation serves one environment | Done: a further cluster gets only agents ([36](36-several-clusters.md)) |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestChartSettingsLoadAndPointToThePodsOwnAccount` | The program can read what the chart writes, and the cluster address passes the allow-list |
| `TestChartExampleMatchesTheDockerSetup` | Testers see the same services, faults, checks and limits in both setups |
| `TestChartPodsHaveNoRightsTheyDontNeed` | No root, read-only, one secret per agent, none for the web app |
| `TestChartAgentRightsMatchTheManifest` | The rights are those of [rbac.yaml](../../examples/kubernetes/rbac.yaml), in the listed namespaces only |
| `TestChartWithAHostIsHTTPSOnly` | Certificate and public address |
| `TestChartPodsAnswerTheLastRequestsBeforeTheyStop` | An update of web app or server gives nobody an error |
| `TestChartRestartsThePodsWhenASettingChanges` | No pod goes on with old settings |
| `TestChartRefusesAnIncompleteSetup` | A missing setting is named before anything is installed |
| e2e D01–D08, D12 | The real installation on kind, with a database login that only reads and writes rows ([scenarios §23](../scenarios.md#23-the-tool-in-a-cluster)) |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. It is the way to give the tool to a whole group.
