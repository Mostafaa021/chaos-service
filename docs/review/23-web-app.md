# 23 · Web app

🟥 Core + 🟨 Integration + 🟪 Test code · Angular 22, Angular Material, ngx-formly, uPlot, nginx, Playwright · [`web`](../../web) · 90 min · [back to the guide](README.md)

## Role

The pages testers use instead of YAML and a terminal: build an experiment in a form, dry-run it, start it, watch it live, stop it, and undo a rollback that failed. The app has no rules of its own: the server ([20](20-api.md)) decides everything again. If you drop it, the API and `chaosctl` still do all of this, without a screen.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [model.ts](../../web/src/app/core/model.ts), [api.ts:32](../../web/src/app/core/api.ts#L32) | The shapes of the API; one place that turns any error into words |
| 2 | [session.ts](../../web/src/app/core/session.ts#L15), [app.routes.ts](../../web/src/app/app.routes.ts) | Sign-in guard, end of a session, admin pages |
| 3 | [experiment-form.ts:135](../../web/src/app/core/experiment-form.ts#L135), [:222](../../web/src/app/core/experiment-form.ts#L222), [:321](../../web/src/app/core/experiment-form.ts#L321) | Document → form → document without losing anything; the usual mistakes |
| 4 | [fault-fields.ts:10](../../web/src/app/core/fault-fields.ts#L10) | The form of a fault, from the plugin's own description |
| 5 | [live-run.ts:17](../../web/src/app/core/live-run.ts#L17) ★ | The event stream: nothing lost, nothing twice, one connection per visible tab |
| 6 | [frame.ts](../../web/src/app/frame.ts#L150), [kill-switch.ts:10](../../web/src/app/shared/kill-switch.ts#L10), [poll.ts:14](../../web/src/app/shared/poll.ts#L14) | What every page has |
| 7 | [editor.ts:607](../../web/src/app/pages/editor.ts#L607) ★ | Load, save with a version, conflict, start with a key, drafts |
| 8 | [run.ts:321](../../web/src/app/pages/run.ts#L321), [chart.ts:12](../../web/src/app/shared/chart.ts#L12), [undo.ts:40](../../web/src/app/shared/undo.ts#L40) | Live view and what to do after a failed rollback |
| 9 | [Dockerfile](../../web/Dockerfile), [default.conf.template](../../web/nginx/default.conf.template), [security-headers.conf](../../web/nginx/security-headers.conf) | The container |
| 10 | [app.spec.ts](../../web/e2e/app.spec.ts), [server_test.go:809](../../test/e2e/server_test.go#L809) | The browser tests and how the e2e suite runs them |

## How it works

```mermaid
sequenceDiagram
    actor T as Tester
    participant W as Web app
    participant N as nginx
    participant S as Server
    T->>W: fill in the form
    W->>N: POST /api/experiments/dry-run
    N->>S: same request
    S-->>W: run ID, then live events
    W-->>T: targets that would be hit, checks now
    T->>W: Start
    W->>S: save (version), POST /api/runs (key)
    S-->>W: live events
    W-->>T: charts, timeline, verdict
```

Details with exact lines: [walkthrough §12](../code-walkthrough.md#12-the-web-app). Decisions: [design §21](../design.md#21-ui-angular).

Work on it with a running server ([22](22-server-packaging.md#how-it-works)). This serves the app at http://localhost:4200 and reloads it after every change:

```powershell
npm --prefix web start
```

The checks, one by one (`npm --prefix web ci` first):

```powershell
npm --prefix web run lint
```

```powershell
npm --prefix web test
```

```powershell
npm --prefix web run build
```

## Review checklist

- [ ] The form shows only what `Info().Params` says. Is the description of your plugin good enough for a tester?
- [ ] Roles only hide buttons. Every rule must be in the server's handlers ([20](20-api.md)).
- [ ] The content policy allows inline **styles**, because Angular writes component styles into the page. Scripts stay limited to the own address.
- [ ] The browser tests stop and start the mesh's Toxiproxy (S15, failed rollback). Never point them at a shared mesh.

## Metrics

The app has no queries of its own. A ready-made check fills in the PromQL of `checkTemplates` in [chaosctl.yaml](../../examples/server/chaosctl.yaml), the editor's **Own query** shows it, and [prometheus.md](../prometheus.md) says how to run it by hand.

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | A page for targets | **Defer**. The audit log ([33](33-results-and-audit.md)), the safety rules ([34](34-safety-rules.md)) and the schedules ([35](35-schedules.md)) are built |
| 2 | An unsaved draft survives the end of a session, but not a reload of the sign-in page. In the editor itself the browser asks before a reload | **Accept** |
| 3 | The app is English only | **Accept** until testers ask |
| 4 | Going back after signing out is not covered by a browser test (CR21) | **Accept**: one line, no state left in the history |

## Tests that prove it

| Test | Proves |
|---|---|
| `experiment-form.spec.ts` | Opening and saving changes nothing, hidden fields included; every usual mistake is named |
| `fault-fields.spec.ts`, `TestDocumentedParamsAreAccepted` | The form offers what the plugin documents, and the plugin accepts it |
| `live-run.spec.ts` | No event lost or repeated: after a drop, a refused stream, a hidden tab |
| `session.spec.ts` | Roles, the way to the sign-in page and back, no way to another site |
| `pages.spec.ts` | Unsaved changes, versions, conflicts, start keys, refused role changes; approvals and teams ([29](29-teams-and-approvals.md)) |
| `ask.spec.ts` | **Cancel** is a no, never an empty answer |
| `dry-run.spec.ts`, `poll.spec.ts`, `kill-switch.spec.ts`, `updated.spec.ts`, `words.spec.ts` | Outages, slow answers, late answers, app updates, units and durations |
| e2e S15 (browser tests) | [Scenario catalogue §15.6](../scenarios.md#156-in-the-web-app) on the packaged containers and the real mesh; last full run on 2026-12-24 ([report](../reports/e2e-2026-12-24_003546-server.md)) |

## Decision

**Keep.** It is how testers use the service.
