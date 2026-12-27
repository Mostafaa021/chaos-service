# 27 · How much traffic a service can take

🟥 Core + 🟨 Integration + 🟪 Test code · Go, k6, Angular · [`internal/runner/limit.go`](../../internal/runner/limit.go), [`internal/experiment/load.go`](../../internal/experiment/load.go), [`editor.ts`](../../web/src/app/pages/editor.ts) · 40 min · [back to the guide](README.md)

## Role

Finds the number a tester asks for: "how many requests per second can it take?". Nothing is broken on purpose. The traffic grows in steps, and the first step where a health check breaks is the answer.

If you drop it, testers need k6 and a command line to find that number, and nobody stops the traffic for them.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §15.9](../design.md#159-how-much-traffic-it-can-take) | Why steps, what counts, the table of results |
| 2 | [load.go:175](../../internal/experiment/load.go#L175) | What a search may contain, and the calculated length |
| 3 | [limit.go:60](../../internal/runner/limit.go#L60) | The whole path on one page: check, climb, stop, recover, verdict |
| 4 | [limit.go:274](../../internal/runner/limit.go#L274) ★ | The loop: which step is it, does it count, who broke |
| 5 | [limit.go:100](../../internal/runner/limit.go#L100) | The order of the results |
| 6 | [admission.go:127](../../internal/safety/admission.go#L127) | The same limits as for any extra traffic; its own lock key |
| 7 | [editor.ts:118](../../web/src/app/pages/editor.ts#L118), [run.ts:169](../../web/src/app/pages/run.ts#L169) | The choice in the form, and the table of steps |
| 8 | [tester guide](../tester-guide.md#find-the-traffic-limit) | What testers are told |

## How it works

```mermaid
flowchart LR
    H["Healthy?"] --> S["Step: rise 5 s"] --> W["Settle until 30 s<br/>only abort rules"] --> C["Counts<br/>health checks decide"]
    C -- "held" --> S
    C -- "broke, last step,<br/>or k6 too weak" --> X["Traffic off"] --> V["Recovered?"] --> R["Measured, Passed,<br/>Failed or no verdict"]
    W -- "abort rule" --> X
```

- **One k6 stream holds all steps.** So there is no gap between two steps, and one thing to stop.
- **A run without a fault** has an empty fault name, no injector and nothing to roll back. The agent, the queue and the takeover of a lost run are the ones of every run.
- **A step is judged by the step it began to go wrong in**, not by when the check decided.

## Review checklist

- [ ] No path leaves the traffic on after the break, an abort or a lost server.
- [ ] No number that is too high: missing measurements, a weak k6 or a check that was still bad never count as held.
- [ ] No text about a fault in a run that has none.
- [ ] The path of runs with a fault is unchanged.

## Metrics

The health checks of the experiment, as always. How to watch a step by hand: [prometheus.md](../prometheus.md#extra-traffic).

## Code review

Findings CR53–CR56, all fixed: [review guide](README.md#code-review-findings-on-the-traffic-limit-cr53cr56).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | The number is as exact as one step | Run it again with smaller steps; later perhaps by itself ([scaling decisions](../scaling-decisions.md#10-a-more-exact-traffic-limit)) |
| 2 | The first 30 s that don't count fit the ready-made checks. An own query that looks back further still sees the step before | Accepted: the form says so |
| 3 | Where an environment allows several runs at once, a fault could spoil the number | Accepted: every environment allows one today |
| 4 | On systems other than Linux and Windows, k6 goes on until its time limit when `chaosctl` is killed (CR56) | Accepted: the agents run on Linux |
| 5 | `Measured` ends with exit code 0, also when the number is lower than last time | Set a goal to make a pipeline fail |

## Tests that prove it

| Test | Proves |
|---|---|
| `limit_test.go` (14) | Every row of the [table of results](../design.md#the-result), the edge between two steps, no traffic left |
| `load_test.go`: `TestStepsNeedNoFaultAndSurviveSaving`, `TestMistakesInStepsAreNamed` | What is accepted, and that a saved search can be read again |
| `k6_test.go`: `TestK6DiesWithTheProgramThatStartedIt` | A killed `chaosctl` or agent leaves no traffic behind |
| `safety_test.go`: `TestASearchForTheLimitIsBoundByTheSameRules` | Limits, length, own lock |
| `agent_test.go`: `TestASearch…` (2) | Through the server and an agent, and after an agent died |
| `report_test.go`: `TestSummaryOfASearchShowsItsSteps` | The table; `Measured` is green in Jenkins |
| `experiment-form.spec.ts`, `pages.spec.ts`, `words.spec.ts` | The form, live steps, the texts |
| e2e S22–S24, S15, 21, C24 | [scenarios §18](../scenarios.md#18-how-much-traffic-a-service-can-take) |

`limit_test.go` runs on Go's test clock (`testing/synctest`). On the real clock, 3 of its tests failed on GitHub's slower machine, although the code was right: a pause was longer than the moments they imitate.

**Tried by hand** (2026-12-23), following the [tester guide](../tester-guide.md) in the app, with the limit raised to 200: holds **75** extra requests per second, breaks at **100** (error rate of `gateway` 0.04, 21 % of the extra requests failed). The [lab](18-phase3-lab.md) held 125 with an idle computer. This time two chaos servers and containers of another project ran on it too, which is the likely reason but was not tested. The number counts for one computer at one moment, as the guide says.

## Decision

**Keep.** It answers a question every team asks before a sale or a launch, with the same safety as every other run.
