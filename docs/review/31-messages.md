# 31 · Messages in Microsoft Teams

🟥 Core + 🟧 Adapter · Go · [`internal/control/messages.go`](../../internal/control/messages.go), [`internal/notify`](../../internal/notify) · 30 min · [back to the guide](README.md)

## Role

Tells people when somebody has to do something: approve a run, look at a fault that may still be active, or know that a weakness was found, that everything was stopped, or that a schedule starts something soon or could not start it.

If you drop it, people must look into the app by themselves, as before.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §21.1](../design.md#211-messages-in-microsoft-teams) | Why the server looks at what is stored, instead of sending at the moment something happens |
| 2 | [messages.go:135](../../internal/control/messages.go#L135) ★ | Which run is worth a message, and the key that makes it come only once |
| 3 | [messages.go:72](../../internal/control/messages.go#L72) | Reserve, send, mark as sent |
| 4 | [control.go:948](../../internal/storage/sqlserver/control.go#L948) | One statement decides which server sends |
| 5 | [msteams.go:58](../../internal/notify/msteams/msteams.go#L58) | No error contains the address; no redirect is followed |
| 6 | [msteams.go:94](../../internal/notify/msteams/msteams.go#L94) | Names from users can't become links |
| 7 | [notify.go:87](../../internal/notify/notify.go#L87) | How the watchdog sends without ever waiting |

## How it works

```mermaid
flowchart LR
    DB[("runs · kill switch")] --> A["Announcer<br/>every 5 s"]
    A <--> N[("notices<br/>key · reserved · sent")]
    A --> P["notify.Sender<br/>(port)"]
    W["Watchdog"] --> B["Background<br/>3 tries"] --> P
    C["chaosctl notify test"] --> P
    P -. "implemented by" .- M["msteams"]
    M -->|HTTPS| T["Workflow of the channel"]
```

## Review checklist

- [ ] No request, run or rollback ever waits for a message.
- [ ] The address never appears in a log, an error, a report or the settings file.
- [ ] A message comes once, also with several servers and after a restart.
- [ ] Text from users is shown as it is.
- [ ] The rules import the port, never the Teams package.

## Metrics

None. A message that can't be sent is a warning in the log of the server or the watchdog.

## Code review

High effort, 2026-12-23. Both findings are fixed: [CR63–CR64](README.md#code-review-findings-on-the-messages-cr63cr64).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | Not tried with a real Teams channel yet, only with a stand-in that checks the format. Microsoft's pages don't say in one place that Teams shows this kind of plain text line | Set the address, then run `chaosctl notify test` |
| 2 | Nobody gets a message when a waiting run was approved, declined or given up | Add when testers ask for it. The page of the run shows it |
| 3 | The watchdog keeps its messages in memory: if it stops while Teams is down, that message is lost | Accepted: the removed fault is in its log |
| 4 | Nobody is told when the watchdog itself is down | `docker ps` shows it as unhealthy |
| 5 | The link in a message leads to the address in `CHAOS_PUBLIC_URL`. In the local setup that is `localhost`, so it opens only on the computer that runs the app | In a cluster the link has the real address ([32](32-cluster-deployment.md)) |
| 6 | A channel per team needs its variable in the Compose file | Accepted: the addresses are secrets, so they stay out of the settings file and the app |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestEveryAskedTeamGetsOneMessage`, `TestATeamThatAnsweredIsNotAsked` | Who is asked, and only once |
| `TestOnlyBadEndsAreAnnounced`, `TestAnotherFailedRollbackIsAnnouncedAgain`, `TestATrafficSearchIsNotCalledAFault` | Which end of a run is worth a message |
| `TestStopEverythingIsAnnouncedOnceEachTime` | The kill switch |
| `TestOldNewsIsNotSent` | No flood when messages are switched on |
| `TestAFailedMessageIsTriedAgainAndHoldsNothingBack` | One broken channel doesn't stop the others |
| `TestManyServersSendEachMessageOnce`, `NoticesAreSentOnce`, `JobsSince` | Several servers, on both stores |
| `TestTheRunsOfTheLastHourAreFoundWithoutReadingAllRuns` | The look stays cheap with many old runs |
| `TestTheCardIsWhatTeamsExpects`, `TestATeamWithoutAChannelUsesTheCommonOne`, `TestNoErrorContainsTheAddress` | The Teams package |
| `TestBackgroundNeverBlocksAndTriesThreeTimes`, `TestAFaultIsRemovedSoonAfterItsEndTimeAndNotBefore` | The watchdog's way |
| `TestNotifyTestSaysWhetherAMessageArrives`, `TestTheServerSendsMessages`, `TestATeamsAddressInTheConfigIsRefusedWithoutShowingIt` | Command, server start and settings |
| e2e S30, S26 | The real containers, with a stand-in for Teams ([scenarios §22](../scenarios.md#22-messages-in-microsoft-teams)) |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. An approval that nobody notices makes the tool feel broken.
