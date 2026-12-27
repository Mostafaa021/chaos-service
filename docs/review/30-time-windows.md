# 30 · Time windows

🟥 Core · Go, a little Angular · [`internal/safety/windows.go`](../../internal/safety/windows.go) · 15 min · [back to the guide](README.md)

## Role

Keeps experiments inside the hours an environment allows, for example while people are at work.

If you drop it, a run may start at any hour, as before.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §7.2](../design.md#72-time-windows) | What counts as "inside", and why there is no exception |
| 2 | [windows.go:67](../../internal/safety/windows.go#L67) ★ | The calendar: yesterday's window, midnight, a change of the clock |
| 3 | [windows.go:105](../../internal/safety/windows.go#L105) | The first time that fits |
| 4 | [windows.go:128](../../internal/safety/windows.go#L128) | The rule, and what the tester reads |
| 5 | [control.go:550](../../internal/control/control.go#L550) | Checked again at the last approval and when an agent takes the run |

## How it works

```mermaid
flowchart TD
    S["Start"] --> A{"Fits before<br/>the window closes?"}
    A -- no --> X["409, says when it can start"]
    A -- yes --> W["Waits for approval<br/>or its turn"]
    W --> B{"Still fits?"}
    B -- "no, at an approval" --> W
    B -- "no, at the claim" --> R["Rejected"]
    B -- yes --> RUN["Runs"]
    RUN --> U["Undone, whatever the hour"]
```

## Review checklist

- [ ] No way to start a real run without the check: server, agent and command line.
- [ ] Nothing that undoes a fault ever asks for the window.
- [ ] The time zone is the environment's, never that of the server or the browser.
- [ ] The app and the server say the same time.

## Metrics

None. The reason of a refused run says when it can start.

## Code review

Findings: [review guide](README.md#code-review-findings-on-the-time-windows-cr60cr62).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | The windows are in the settings file: a change needs a restart of the server | ✅ An administrator can set them in the app if the file has none ([34](34-safety-rules.md)) |
| 2 | A refused run doesn't wait until the window opens | Accepted. A schedule can start it at that time ([35](35-schedules.md)) |
| 3 | No list of holidays | Add when somebody needs it. Until then, press **Stop everything** or change the file |
| 4 | Where the clock changes at midnight, a window that opens at `00:00` may open an hour early on that day | Accepted |

## Tests that prove it

| Test | Proves |
|---|---|
| `safety/windows_test.go` (3) | The calendar (14 cases), the rule to the second, and every mistake in the file |
| `api/windows_test.go` (5) | Start, approval, answer "no", claim, and what the app is told |
| `agent_test.go`: `TestAgentKeepsItsOwnTimeWindow` | The agent's own file counts; a dry run is allowed |
| `cli/server_test.go`: `TestTheCLIKeepsTheTimeWindow` | No way around through the command line |
| `words.spec.ts` (3), `pages.spec.ts` (1) | The sentence with the hours, and the refused start |
| e2e S29 and 23 | [Scenarios §21](../scenarios.md#21-time-windows) |

## Decision

**Keep.** It is small, costs nothing until somebody sets a window, and the schedules need it.
