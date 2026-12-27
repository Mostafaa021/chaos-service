# 26 · A fault under extra traffic

🟥 Core + 🟧 Adapter + 🟨 Integration + 🟪 Test code · Go, k6, Angular · [`internal/runner/traffic.go`](../../internal/runner/traffic.go), [`internal/plugins/load/k6`](../../internal/plugins/load/k6), [`traffic-limits.ts`](../../web/src/app/pages/traffic-limits.ts) · 45 min · [back to the guide](README.md)

## Role

Adds requests to the normal traffic while a fault is active, because many problems only show under a rush. A tester asks for it in the experiment. An administrator sets in the app how much is allowed.

If you drop it, every fault still works, but only under the traffic the services already have.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §15](../design.md#15-load-generation-edge-cases) | Who runs k6, the order of a run, what happens when something goes wrong |
| 2 | [plugin.go:273](../../internal/plugins/plugin.go#L273) | The port |
| 3 | [traffic.go:67](../../internal/runner/traffic.go#L67) ★ | Start, warm-up, peak, verdict |
| 4 | [runner.go:213](../../internal/runner/runner.go#L213), [runner.go:737](../../internal/runner/runner.go#L737) | Where the runner calls it |
| 5 | [k6.go:49](../../internal/plugins/load/k6/k6.go#L49) ★, [script.js](../../internal/plugins/load/k6/script.js) | What k6 gets to see, how it is stopped |
| 6 | [config.go:87](../../internal/safety/config.go#L87), [admission.go:144](../../internal/safety/admission.go#L144) | The limits in the file |
| 7 | [control.go:107](../../internal/control/control.go#L107), [migrations.go:180](../../internal/storage/sqlserver/migrations.go#L180) | The limit set in the app |
| 8 | [traffic-limits.ts](../../web/src/app/pages/traffic-limits.ts), [editor.ts:321](../../web/src/app/pages/editor.ts#L321) | The page and the form |

## How it works

```mermaid
flowchart LR
    H["Healthy?"] --> N["Normal rate on"] --> H2["Still healthy?"] --> F["Fault"]
    F --> P["Peak, if any"] --> R["Roll back"] --> V["Recovery"] --> E["Traffic off"]
    N -. "abort, Stop everything" .-> X["Traffic off first,<br/>then roll back"]
    P -.-> X
```

The limits, in the settings file of the server and of the agent ([example](../../examples/server/chaosctl.yaml)):

```yaml
load:
  startLimit: 125
  hardLimit: 1000
  targets:
    - { name: gateway, url: "http://gateway:8080/work" }
```

Everything else is in the app: **Extra traffic** in the experiment form, and **Traffic limits** in the menu of an administrator.

## Review checklist

- [ ] No path leaves k6 running: abort, failed start, lost server, killed agent.
- [ ] No `Passed` without the traffic that was asked for.
- [ ] Ending the traffic causes no errors in the services.
- [ ] No address in anything a tester sees.
- [ ] The hard limit holds even if the server is wrong.

## Metrics

k6's numbers are read from its own port on 127.0.0.1 and shown in the live view and the report. What arrived: [prometheus.md](../prometheus.md#extra-traffic).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | One agent is good for about 1,000 requests per second and needs 1 GB of memory for it | Enough for now; the ways to grow are in [scaling decisions](../scaling-decisions.md) |
| 2 | Only `GET`, without sign-in | Add when a real service needs it |
| 3 | `chaosctl` killed outside a container leaves k6 running until its time limit. If it is killed in the 5 seconds after the traffic stopped, a frozen k6 stays, which sends nothing | Accepted: the CLI is for developers, testers use the server |
| 4 | On Windows, `chaosctl run` cuts open requests off when the traffic ends | Accepted: the agent runs on Linux |
| 5 | A limit counts for new runs only | Accepted: "Stop everything" ends the running ones |

## Tests that prove it

| Test | Proves |
|---|---|
| `traffic_test.go` (12) | The order of a run, and every row of [design §15.5](../design.md#155-when-something-goes-wrong) |
| `k6_test.go` (11) | No secrets handed over, numbers, a k6 that dies, a rush, a stop that cuts nothing off; four tests use the real k6 and are skipped without it |
| `load_test.go` | Which patterns are accepted |
| `safety_test.go`: `TestTrafficNeedsAnAllowedTargetAndRate`, `TestTrafficSettingsAreValidated` | Limits and targets |
| `storagetest`: traffic limits | Version, conflict and two changes at once, on memory and SQL Server |
| `api_test.go`, `agent_test.go` | Roles, audit, no address in answers; stop everything stops the traffic |
| `experiment-form.spec.ts`, `pages.spec.ts`, `words.spec.ts` | The form, the page, the texts |
| e2e S16–S21, S15, C23, 20 | [scenarios §17](../scenarios.md#17-a-fault-under-extra-traffic) |

## Decision

**Keep.** A slow dependency under little traffic hides the problems this tool is meant to find.
