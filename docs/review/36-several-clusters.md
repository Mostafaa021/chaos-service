# 36 · Several clusters

🟥 Core + 🟨 Integration · Go, Helm · [`internal/agent/agent.go`](../../internal/agent/agent.go), [`internal/wiring/wiring.go`](../../internal/wiring/wiring.go), [`deploy/helm/chaos`](../../deploy/helm/chaos) · 30 min · [back to the guide](README.md)

## Role

One server lets testers run experiments in any number of clusters. Each further cluster gets only agents, which call the server over https.

If you drop it, every cluster needs a tool of its own: its own address, accounts, database and results.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §23](../design.md#23-several-clusters) | Why an environment names its cluster |
| 2 | [agent.go:113](../../internal/agent/agent.go#L113) ★ | The agent finds out where it runs before it asks for work |
| 3 | [agent.go:144](../../internal/agent/agent.go#L144) | The server may name the cluster later than the agent started, for example during an update |
| 4 | [agent.go:50](../../internal/api/agent.go#L50), [agent.go:74](../../internal/api/agent.go#L74) ★ | The server doesn't rely on that |
| 5 | [wiring.go:90](../../internal/wiring/wiring.go#L90) ★ | The last check, before the first use of a cluster. Also for `chaosctl run` and `cleanup` |
| 6 | [client.go:59](../../internal/plugins/injector/kubernetes/client.go#L59) | What tells two clusters apart |
| 7 | [ingress.yaml](../../deploy/helm/chaos/templates/ingress.yaml), [networkpolicy.yaml](../../deploy/helm/chaos/templates/networkpolicy.yaml) | The way in for agents, closed until you open it |
| 8 | [config.yaml](../../deploy/helm/chaos/templates/config.yaml) | What Helm refuses |

## How it works

```mermaid
flowchart LR
    T["Token"] -->|"says which environment"| S["Server"]
    S -->|"belongs to cluster 7c1e…"| A["Agent"]
    A -->|"who are you?"| K["Kubernetes API<br/>namespace kube-system"]
    K -->|"another ID"| X["Agent stops,<br/>its log says why"]
    K -->|"7c1e…"| R["Registered, gets work"]
    R --> G["Before the first use:<br/>checked again"] --> P["Pods"]
```

## Review checklist

- [ ] An agent with the token of another cluster never gets a run, and never reports a fault as undone.
- [ ] The app doesn't show such an agent as connected.
- [ ] A cluster that doesn't answer is asked again; it never counts as the right one.
- [ ] Without `clusterId`, everything works as before.
- [ ] The way in passes on `/agent/` and nothing else, and only after you opened it.
- [ ] Between clusters there is only https.

## Metrics

None of its own. The dashboard shows for each environment whether an agent is connected.

## Code review

High effort, 2026-12-24, together with the end-to-end tests. Every finding is fixed: [CR81–CR82](README.md#code-review-findings-on-several-clusters-cr81cr82).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | Both installations get the same settings file, and you upgrade them one after the other | Accepted. A mistake there is refused, not carried out ([scaling decision 7](../scaling-decisions.md#7-settings-in-a-file)) |
| 2 | Chaos Mesh faults are not tried in the second local cluster, only pod kill | Accepted. The agents and their rights are the same as in the first one, where they are tried |
| 3 | Tried with a small https proxy in the role of the Ingress controller. It does what the chart's Ingress objects say | Your clusters are the next step |
| 4 | A token that leaks lets others act as an agent of that environment, from everywhere the way in can be reached | Allow the addresses of your clusters only ([how](../../deploy/README.md#one-more-cluster)). Change the token in both Secrets |

## Tests that prove it

| Test | Proves |
|---|---|
| `cluster_test.go` in `internal/agent` | Real server, real agents: right cluster, wrong cluster, a cluster that doesn't answer, an agent that doesn't check |
| `cluster_test.go` in `internal/wiring` | No request but "who are you?" reaches the wrong cluster, for pod kill and Chaos Mesh |
| `TestChartInstallsOnlyAgentsInAFurtherCluster`, `TestChartWayInForAgentsIsClosedUntilItIsOpened`, `TestChartRefusesAnIncompleteSetup` | What the chart installs, opens and refuses |
| `TestAClusterIsNamedByTheIDOfItsNamespace` | A mistake in `clusterId` is found when the program starts |
| e2e D09–D11 | Two real clusters ([scenarios §27](../scenarios.md#27-several-clusters)) |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. It costs little, because agents always called the server, and one place for all results is what makes them comparable.
