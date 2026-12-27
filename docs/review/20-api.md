# 20 · HTTP API

🟥 Core · Go `net/http` only · [`internal/api`](../../internal/api) · ~1,100 lines · 45 min · [back to the guide](README.md)

## Role

The door of the chaos server. People use `/api` with a session cookie, pipelines a short list of its calls with a token ([37](37-pipelines.md)), agents `/agent` with theirs. It translates HTTP to calls of [19](19-control.md) and back, and decides nothing about chaos itself. Every address and its role: [design §25](../design.md#25-api).

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [api.go:64](../../internal/api/api.go#L64) | What a server refuses to start with: plain http outside localhost, short or shared agent tokens |
| 2 | [api.go:99](../../internal/api/api.go#L99) | Every route with its least role, in one table |
| 3 | [api.go:241](../../internal/api/api.go#L241), [api.go:298](../../internal/api/api.go#L298), [api.go:339](../../internal/api/api.go#L339) | What every request passes: size limit, same site, session, role |
| 4 | [api.go:197](../../internal/api/api.go#L197) | Go errors → status and stable `code` |
| 5 | [api.go:963](../../internal/api/api.go#L963), [api.go:860](../../internal/api/api.go#L860) | Starting and dry-running |
| 6 | [api.go:1066](../../internal/api/api.go#L1066) | Live events, and how they resume |
| 7 | [agent.go:18](../../internal/api/agent.go#L18), [agent.go:84](../../internal/api/agent.go#L84) | The agent's side; [`agentproto`](../../internal/agentproto/proto.go) has the messages |

## How it works

```mermaid
flowchart LR
    R["request"] --> W["wrap<br/>request ID · size limit · log"]
    W --> SS{"changes something?<br/>same site?"}
    SS -- no --> F403["403"]
    SS -- yes --> AU{"session cookie,<br/>or token of a pipeline"}
    AU -- none --> F401["401"]
    AU -- valid --> RO{"role high enough,<br/>or open for pipelines?"}
    RO -- no --> F403
    RO -- yes --> H["handler"] --> C["internal/control"]
    C -- error --> P["asProblem<br/>application/problem+json<br/>code + requestId"]
    C -- ok --> J["JSON"]
```

**Live events.** The stream sends stored events with their number as `id`, the run's state as `status`, and `end` when it is over. A browser that lost the connection sends `Last-Event-ID` and gets exactly the rest. The run is read *before* its events: if it is over by then, all its events are already stored, so `end` never cuts one off. Every write has its own 15 s deadline, and the session is checked again every 30 s, so signing out also ends an open stream.

**Errors.** 400 bad request, 401 no session, 403 role or other site, 404, 409 busy, changed by someone else or a reused key, 422 refused by validation or a guardrail with every reason, 423 kill switch, 429 too many sign-ins, 503 for anything unexpected, such as the database being down. The cause of a 503 stays in the log, because it may name hosts or tables; the caller gets the `requestId` to search for.

## Review checklist

- [ ] A viewer may press the kill switch, and only an admin may reset it. Right for your team?
- [ ] Changing requests must come from the server's own address. A script sends no `Origin`, so it is allowed: it needs the cookie anyway.
- [ ] `/api/environments` shows guardrails and agents, never addresses or tokens.
- [ ] Reports and events are shown to every signed-in user.

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | The stream asks the store twice a second per open page. Fine for tens of testers | **Defer**: one poller per run if it ever shows in the database |
| 2 | The audit log is written but no address returns it | **Done** (2026-12-24): `GET /api/audit` ([33](33-results-and-audit.md)) |
| 3 | Scripts must sign in like a person; there are no service tokens | **Done** (2026-12-24): accounts for pipelines ([37](37-pipelines.md)) |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestSignInSessionAndSignOut`, `TestSignInIsRateLimitedPerAccount` | Cookie flags, session end, 429 |
| `TestRolesDecideWhatIsAllowed`, `TestOtherSitesCannotWrite` | 401, 403 for role and for another site |
| `TestExperimentLifecycle`, `TestBadExperimentsAreRefusedWithEveryReason` | Versions, 409 on a stale edit, clone, archive, YAML in and out; every reason at once |
| `TestStartRules` | Same key → same run, another experiment with that key → 409 (CR14), busy target, kill switch, archived |
| `TestWhatTheEditorNeeds` | Faults, environments and ready-made checks with the query filled in |
| `TestUserManagement`, `TestUnsafeSetupsAreRefused`, `TestHealthNeedsNoSession` | Admin rules; refuses to start unsafely; health |
| `TestLiveEventsResume` | No gap and no duplicate after a cut |
| `TestTokenOfAnotherEnvironmentGivesNoAccess` | An agent token reaches only its own environment's runs |
| `teams_test.go` | Teams, owners, and who may approve what ([29](29-teams-and-approvals.md)) |
| `pipelines_test.go` | What a pipeline may do, and that every other call is closed to it ([37](37-pipelines.md)) |
| e2e S01–S37 | All of it against the real containers |

## Decision

**Keep.** The [web app](23-web-app.md) and pipelines need it. It adds no web framework: the standard library has routing by method and path.
