# 29 · Teams and approvals

🟥 Core + 🟨 Integration · Go, SQL Server, Angular · [`internal/safety/owners.go`](../../internal/safety/owners.go), [`internal/control/teams.go`](../../internal/control/teams.go), [`internal/api/teams.go`](../../internal/api/teams.go), three files of the web app · 40 min · [back to the guide](README.md)

## Role

Lets the team that owns a service decide whether others may run an experiment on it. Without teams it does nothing.

If you drop it, every engineer can break every allowed service, as before.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §7.1](../design.md#71-teams-and-approvals) | Who is asked, who may answer, and why a waiting run holds no lock |
| 2 | [owners.go:32](../../internal/safety/owners.go#L32) ★ | Every way an experiment can reach a service. A new kind of target or parameter must be added here |
| 3 | [owners.go:80](../../internal/safety/owners.go#L80) | The rule itself |
| 4 | [teams.go:175](../../internal/control/teams.go#L175) ★ | The order: may answer, rules and lock, store, free the lock if that failed |
| 5 | [teams.go:143](../../internal/control/teams.go#L143) | An approval counts only for the team that owns the service now |
| 6 | [control.go:200](../../internal/storage/control.go#L200) | What a store must keep |
| 7 | [control.go:599](../../internal/storage/sqlserver/control.go#L599) | One transaction per answer |
| 8 | [approval.ts:55](../../web/src/app/shared/approval.ts#L55) | The buttons come from the server's `mayAnswer` |

## How it works

```mermaid
flowchart TD
    E["Start"] --> S["Which services does it touch?"]
    S --> O{"Owned by<br/>another team?"}
    O -- no --> P["Pending, target locked"]
    O -- yes --> W["WaitingApproval<br/>no lock, no agent"]
    W -- "every team said yes" --> R["Owners, rules and lock<br/>checked now"]
    R -- fine --> P
    R -- "target busy" --> W
    W -- "no, abort, stop, 24 h" --> C["Cancelled"]
    P -- "an agent takes it" --> A["Checked once more"]
    A -- "an owner changed" --> X["Rejected"]
    A --> RUN["Running"]
```

## Review checklist

- [ ] No way to reach an owned service without asking: every fault parameter that names a service is in `servicesOf`.
- [ ] Nobody answers for their own run, whatever their role.
- [ ] A waiting run never reaches an agent and never holds a lock.
- [ ] After every way an approval can fail, the target is free.
- [ ] The buttons and the server agree on who may answer.

## Metrics

None. The number of runs that wait is in the menu and in `GET /api/runs?state=approval`; every answer is in the audit log.

## Code review

Findings: [review guide](README.md#code-review-findings-on-teams-and-approvals-cr58cr59).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | ~~Nobody is told that a run waits: people must look at the menu~~ | **Built**: a message in the team's channel, if an address is set ([31](31-messages.md)) |
| 2 | A Kubernetes service is known by its labels in the settings file. A pod that carries the labels of two services counts for the one that was picked | Accepted: the labels of the demo services don't overlap |
| 3 | `chaosctl run` compares names of environments. The same place under another name is not protected | Accepted: whoever can do that has direct access to the targets anyway |
| 4 | A team has no lead: every engineer of the team may approve | Add a role when a team asks for it ([scaling decisions](../scaling-decisions.md#8-several-teams)) |
| 5 | An administrator can approve anything, except their own run | Accepted for emergencies; it is in the audit log |

## Tests that prove it

| Test | Proves |
|---|---|
| `owners_test.go` (3) | Who is asked for each kind of target, traffic and second service; the example experiments only reach services that can have an owner |
| `api/teams_test.go` | Waiting, answers and who may give them, busy target, changed owner, a lost answer leaves no lock, managing teams |
| `storagetest`: `Teams`, `ApprovalsHoldARunBack`, `ConcurrentApprovalsAllCount`, `UnansweredApprovalEndsAndTheWaitForATurnStartsAfterIt` | The same on every store, including answers given at the same moment |
| `cli/server_test.go`: `TestTheCLILeavesOwnedServicesToTheServer` | No way around through the command line |
| `pages.spec.ts` (3) | Buttons only for those who may answer, the question before the start, the Teams page |
| e2e S27, S28 and a browser test in S15 | [Scenarios §20](../scenarios.md#20-teams-and-approvals) |

## Decision

**Keep.** It costs nothing until the first team exists, and several teams can't share the tool without it.
