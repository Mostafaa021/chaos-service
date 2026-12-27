# 08 · Toxiproxy injector: disturbed connections

🟧 Adapter · Go `net/http`, Toxiproxy REST API · [`internal/plugins/injector/toxiproxy`](../../internal/plugins/injector/toxiproxy) · 535 lines · 30 min · [back to the guide](README.md)

## Role

**Disturb the connection to a dependency**, in five ways. It adds a "toxic" to a Toxiproxy proxy, so every caller that goes through that proxy notices it, while the service itself goes on working.

| Fault | The caller | The question |
|---|---|---|
| `toxiproxy.latency` | Gets the answer later | If payments takes 1.5 s, does orders stop waiting in time, or does the whole gateway fall over? |
| `toxiproxy.timeout` | Gets no answer | Does every caller have a time limit? |
| `toxiproxy.reset-peer` | Gets an error at once | Does it try again, or do without? |
| `toxiproxy.bandwidth` | Gets large answers later | Is somebody loading too much? |
| `toxiproxy.slicer` | Gets the answer in drops | Does the time limit count for the whole answer? |

It only works if the application **already sends its dependency traffic through a Toxiproxy proxy**. In the test lab every call does. A real application would need its config changed, which is part of setting up the testing environment. There these faults are **mandatory**, though Toxiproxy itself can be [replaced by another tool](../components.md#mandatory-but-replaceable).

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §8.2](../design.md#82-disturbed-connections) | What each fault does to a caller, measured |
| 2 | [kinds.go:14-85](../../internal/plugins/injector/toxiproxy/kinds.go#L14) ★ | The table of the five faults. They differ in nothing else |
| 3 | [kinds.go:87-131](../../internal/plugins/injector/toxiproxy/kinds.go#L87) | What the form shows, and the check of the numbers |
| 4 | [toxiproxy.go:51-103](../../internal/plugins/injector/toxiproxy/toxiproxy.go#L51) | Common params, and the `toxicity` pointer (an explicit 0 must not become 100 %) |
| 5 | [toxiproxy.go:121-145](../../internal/plugins/injector/toxiproxy/toxiproxy.go#L121) | `Resolve`: one target, the proxy; opted in only if listed in config |
| 6 | [toxiproxy.go:147-187](../../internal/plugins/injector/toxiproxy/toxiproxy.go#L147) | `Inject`: the name of the toxic; 409 is fine |
| 7 | [toxiproxy.go:189-283](../../internal/plugins/injector/toxiproxy/toxiproxy.go#L189) | `Rollback` (404 is success), `Verify` (any `chaos-<runID>` toxic left = still faulty), `CheckActive` (our toxic gone mid-run = lost fault) and `proxyNow` (network error or 5xx = Toxiproxy unreachable) |
| 8 | [toxiproxy.go:286-354](../../internal/plugins/injector/toxiproxy/toxiproxy.go#L286) | `Sweep`: every toxic of this run. `SweepExpired`: every toxic past its end time, of any kind |

## How it works

```mermaid
sequenceDiagram
    participant C as chaosctl
    participant T as Toxiproxy API :8474
    participant P as proxy "payments"
    participant O as orders (.NET)
    C->>T: GET /proxies/payments
    T-->>C: enabled, upstream payments:8080
    Note over C: opted in? listed in chaosctl.yaml toxiproxy.proxies
    C->>T: POST /proxies/payments/toxics<br/>{name: chaos-r…-timeout-until-…, type: timeout, stream: upstream}
    O->>P: GET /work
    Note over P: the request goes nowhere
    Note over O: gives up after its own 1.2 s
    C->>T: DELETE /proxies/payments/toxics/chaos-r…-timeout-until-…
    C->>T: GET /proxies/payments → no chaos-r… toxic → restored
```

Design points:

1. **The faults are data.** A sixth one is one more entry in the table. The limits in the form and the limits in the check are the same numbers.
2. **The name is the tag.** `chaos-<runID>-<fault>-until-<end time>` means `Sweep(runID)` can find the toxic on *any* proxy, even if the rollback record is lost. `Verify` uses the same prefix, and so does a `Rollback` without undo data. The [watchdog](28-watchdog.md) reads the end time.
3. **Idempotent.** A 409 on create means "already exists, from a retry after a timeout": fine. A 404 on delete means "already gone": success.
4. **No blast radius.** One proxy is one target, so `UsesBlastRadius` is false, and admission rejects a `blastRadius` on these faults. `toxicity` (0–1] is the way to limit impact: 0.3 disturbs 30 % of connections.
5. **Opt-in is by config**, not by label: proxies can't carry labels, so `chaosctl.yaml` lists the proxies owners allowed.
6. **"No answer" loses the request.** Losing the answer looked right on paper. Measured, the caller got an error at once, because the service closes its connection after each answer.

## Review checklist

- [ ] Limits: latency up to 60,000 ms, jitter ≤ latency, bandwidth from 1 KB per second, pieces up to 64 KB, toxicity (0, 1]. Right for you?
- [ ] The names in the app: **No answer**, **Cut connections**, **Narrow line**, **Answers in small pieces**. Would a tester understand them?
- [ ] The Toxiproxy API has no authentication. Anyone on the network can add toxics. Fine in a lab; in a shared environment, restrict who can reach port 8474.

> **Added in Phase 2:** the sweep matches `chaos-<run>-`, with the closing dash. Without it, run `r1` would also have removed the toxics of run `r12`. Proof: `TestSweepDoesNotMatchByRunIDPrefix`.

> **Added 2026-12-24:** the four faults after `latency`, on your go-ahead for the follow-ups of Phase 1.

## Open points

> **Update 2026-12-11:** gap G4 was here. Toxics live in Toxiproxy's memory, so a restart removed the fault silently and the run could still pass. `CheckActive` now notices it. See [Gaps G1–G4](README.md#gaps-from-the-scenario-catalogue-g1g4).

- **A refused connection** (the proxy switched off) is no fault of its own. For the caller it is an error at once, as with `reset-peer`. It would also need another way to mark it, because a proxy has no free field for the run ID.
- One harness lesson is documented in [design §32.6](../design.md): Toxiproxy's own logging and its synchronous upstream dial caused errors in the test lab that looked like service failures. Those are Toxiproxy settings in the lab, not chaosctl code ([14](14-demo-mesh.md)).

## Tests that prove it

| Test | Proves |
|---|---|
| `TestLatencyLifecycle` | Resolve → inject → verify still faulty → rollback → verify restored |
| `TestEveryKindMakesItsToxic` | What each fault sends to Toxiproxy: type, direction, defaults, units |
| `TestValidateParams`, `TestWrongParamsOfTheOtherKinds` | Every bad value, including `toxicity: 0`, 1.5, and a parameter of another fault |
| `TestRollbackWithoutUndo` | Rollback works with `undo == nil` (crash between intent and applied) |
| `TestSweepRemovesOnlyThisRun` | Other runs' toxics and non-chaos toxics are untouched |
| `TestNotOptedInAndMissing` | Unlisted proxy → not opted in; missing proxy → no targets |
| `TestCheckActiveNoticesLostToxic` | A toxic that vanished mid-run is noticed (G4) |
| `TestSweepDoesNotMatchByRunIDPrefix` | Sweeping run `r1` leaves run `r12` alone |
| `TestSweepExpiredRemovesOnlyWhatIsPastItsEndTime`, `TestRollbackFindsADatedToxicWithoutUndo` | The end time, and a rollback that doesn't know it |
| `TestAnyFaultFindsWhatTheOthersLeft` | The watchdog needs one look for all five |
| `TestDocumentedParamsAreAccepted`, `TestEveryFaultHasANameInTheApp` | The form offers only what is accepted, and shows plain names |
| e2e 01–03, 09, 13–15 | Real Toxiproxy: optional slow → Passed, critical slow → Failed, crash → cleanup removes the toxic |
| e2e 22, 24–27 | Each new fault, with its effect on the callers measured while it is active; the watchdog removes a cut |

By hand: `chaosctl run examples/experiments/mesh-payments-no-answer.yaml --config examples/mesh/chaosctl.yaml`, and the same with `mesh-reviews-cut`, `mesh-payments-narrow-line` and `mesh-payments-small-pieces`. What to look at meanwhile: [Prometheus queries](../prometheus.md#queries-worth-knowing).

## Decision

**Keep. Mandatory in the testing environment**, next to Chaos Mesh and k6. It is one adapter behind the plugin contract, so [another tool can replace it](../components.md#mandatory-but-replaceable) without touching the runner. On Kubernetes, [Chaos Mesh](24-chaosmesh-injector.md) slows or cuts connections without a change of the application.
