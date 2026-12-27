# 34 · Safety rules in the app

🟥 Core + 🟨 Integration · Go, SQL, Angular · [`internal/safety/rules.go`](../../internal/safety/rules.go), [`web/src/app/pages/safety-rules.ts`](../../web/src/app/pages/safety-rules.ts) · 30 min · [back to the guide](README.md)

## Role

An administrator makes an environment stricter in the app: shorter runs, fewer targets, fewer faults, or opening hours. It counts at once, for the app and for `chaosctl run`.

If you drop it, every change of a limit needs a new settings file on the server and on each agent, and a restart.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §7.3](../design.md#73-safety-rules-in-the-app) | Why the app can only make a rule stricter |
| 2 | [rules.go:20](../../internal/safety/rules.go#L20) ★ | What can be set. Left out means "as in the file" |
| 3 | [rules.go:62](../../internal/safety/rules.go#L62) ★ | What is refused |
| 4 | [rules.go:98](../../internal/safety/rules.go#L98) ★ | Of file and app, the stricter one counts, also when the file changed later |
| 5 | [control.go:68](../../internal/control/control.go#L68), [control.go:153](../../internal/control/control.go#L153) | Where they are asked for, and how a change is stored |
| 6 | [agent.go:240](../../internal/agent/agent.go#L240) | The agent never goes past its own file |
| 7 | [safety-rules.ts:20](../../web/src/app/core/safety-rules.ts#L20) | From the rules to the form and back |

## How it works

```mermaid
flowchart LR
    A["Admin<br/>page Safety rules"] -->|"PUT rules + version"| C["control.SetRules"]
    C -->|"looser than the file"| N["422"]
    C --> DB[("environment_rules<br/>one row per environment")]
    C --> L[("audit_log<br/>old → new")]
    DB --> I["safety.InForce"]
    F["chaosctl.yaml"] --> I
    I --> U["Save · start · approval · claim ·<br/>chaosctl run · form of the testers"]
```

## Review checklist

- [ ] No rule of the app can widen what the settings file allows, also after the file changed.
- [ ] Every place that decides about a run asks for the rules of this moment.
- [ ] A rule that can't be read stops new runs. It is never ignored.
- [ ] An abort, a rollback and the watchdog never ask for the rules.
- [ ] Nobody overwrites a change they did not see.
- [ ] The audit log has the old and the new value.

## Metrics

None. The reason of a refused run names the rule and the limit.

## Code review

High effort, 2026-12-24. Every finding is fixed: [CR74–CR77](README.md#code-review-findings-on-the-safety-rules-cr74cr77).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | Addresses, clusters and the outer limits are still in the settings file | Keep. Whoever changes an address can aim a fault at another server |
| 2 | An update from an older version: agents that were not updated yet don't know the server's number of targets, and use their own file | Accepted. Update the server and the agents together, as the chart does |
| 3 | `chaosctl validate` checks a file against the settings file only, because it needs no database | Accepted. `chaosctl run --dry-run` checks everything |
| 4 | The form shows the rules of the moment it was opened | Accepted. The server checks again at every save and start |

## Tests that prove it

| Test | Proves |
|---|---|
| `SafetyRules`, `ConcurrentRuleChangesHaveOneWinner` | Both stores keep them, and one of several changes wins |
| `rules_test.go` in `internal/safety` | Never looser than the file, the stricter one counts, unknown rules are an error |
| `rules_test.go` in `internal/api` | The calls, the audit lines, opening hours, what the agent is told |
| `TestRulesMadeStricterWhileWaitingAreRespected`, `TestARunningExperimentKeepsItsRules`, `TestOfFileAndServerTheAgentTakesTheFewerTargets` | Server and agent together |
| `TestTheCLIKeepsTheRulesSetInTheApp` | The command line is no way around them |
| `safety-rules.spec.ts`, `pages.spec.ts` | The page, and the limits in the form |
| e2e S32, and S15 in the browser | The real containers ([scenarios §25](../scenarios.md#25-safety-rules-in-the-app)) |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. A limit that needs a new file and a restart isn't tightened in the week when it matters.
