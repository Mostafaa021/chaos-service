# 35 · Schedules and random experiments

🟥 Core + 🟨 Integration · Go, SQL, Angular · [`internal/control/schedules.go`](../../internal/control/schedules.go), [`web/src/app/pages/schedules.ts`](../../web/src/app/pages/schedules.ts) · 35 min · [back to the guide](README.md)

## Role

A schedule starts a saved experiment by itself: every Monday at 10:00, or at a random moment on two days of the week. With several experiments, one of them is picked at random.

If you drop it, somebody has to remember to run the same experiment again. Weaknesses that come back are found later.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §18](../design.md#18-schedules-and-random-experiments) | What "random" means here, and why nothing is caught up |
| 2 | [control.go:247](../../internal/storage/control.go#L247), [control.go:140](../../internal/storage/control.go#L140) | What is stored, and how one of several servers wins |
| 3 | [schedules.go:107](../../internal/control/schedules.go#L107) ★ | The next time, on the clock of the time zone |
| 4 | [schedules.go:386](../../internal/control/schedules.go#L386) ★ | Claim, start, write down. An error decides nothing |
| 5 | [schedules.go:409](../../internal/control/schedules.go#L409) ★ | Every reason not to start, before the checks that any run passes |
| 6 | [schedules.go:458](../../internal/control/schedules.go#L458) ★ | No way around an approval |
| 7 | [schedules.go:231](../../internal/control/schedules.go#L231) | What is refused when a schedule is saved |
| 8 | [schedule.ts:20](../../web/src/app/core/schedule.ts#L20) | From the schedule to the form and back |

## How it works

```mermaid
flowchart LR
    E["Engineer<br/>page Schedules"] -->|"PUT plan + version"| C["control.SaveSchedule"]
    C -->|"could not start as planned"| N["403 · 409 · 422"]
    C --> DB[("schedules<br/>plan · next time")]
    S["Scheduler<br/>every 10 s, on every server"] -->|"claim for 1 minute"| DB
    S --> ST["control.Start<br/>key schedule:id:time"]
    ST --> Q[("run_queue")]
    ST -->|refused| X["reason on the schedule,<br/>audit log, message"]
    DB --> A["Announcer<br/>10 minutes before,<br/>and when it did not start"]
```

## Review checklist

- [ ] One planned time starts one run at most, with several servers and after a crash.
- [ ] A planned run passes every check that a run by hand passes.
- [ ] A schedule never avoids the approval of the team that owns the service.
- [ ] A run that did not start leaves a reason where people look.
- [ ] A database that fails decides nothing: the next try comes a minute later.
- [ ] The random moment is not in any answer of the API.

## Metrics

None. The health checks of the experiment decide, as always.

## Code review

High effort, 2026-12-24. Every finding is fixed: [CR78–CR80](README.md#code-review-findings-on-the-schedules-cr78cr80).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | One time, or one time span, for each schedule | Keep. A second schedule does the rest |
| 2 | Whoever switches a schedule on or off is the one who saved it last, so it runs in that name | Accepted. The page says so |
| 3 | After "Starts soon", somebody can switch the schedule off, and no message says so | Accepted. The page shows it |
| 4 | Nobody is told about a planned run in advance if Microsoft Teams isn't set up | Accepted. The page shows the next time |

## Tests that prove it

| Test | Proves |
|---|---|
| `Schedules`, `ADueScheduleIsClaimedOnce` | Both stores keep them, and one of eight servers gets a start |
| `schedules_test.go` in `internal/control` | The next time, daylight saving time, random moment and pick, every reason not to start, a crash in between, a database that fails, the messages |
| `schedules_test.go` in `internal/api` | The calls, who may use them, the archive, the audit line |
| `schedule.spec.ts`, `pages.spec.ts` | The form and the page |
| e2e S33, and S15 in the browser | The real containers ([scenarios §26](../scenarios.md#26-schedules-and-random-experiments)) |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. An experiment that runs every week finds the weakness that somebody brought back last week.
