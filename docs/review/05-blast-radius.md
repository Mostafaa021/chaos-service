# 05 · Blast radius: target selection

🟥 Core · Go (one pure function) · [`internal/blast/select.go`](../../internal/blast/select.go) · 131 lines · [back to the guide](README.md)

## Role

Decides **which** of the targets an adapter found get the fault. It is a pure function with no I/O, which makes it the easiest part to review and test. Its job is to never take a service fully down:

- only **eligible** targets (opted in and ready);
- never more than the blast radius (`count` or `percent`);
- always leave `minHealthyRemaining` healthy;
- random, but **reproducible**: the same seed picks the same targets, and the seed is in every report.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [select.go:18-40](../../internal/blast/select.go#L18) | The 5 outcomes, and the default (1 target, keep 1 healthy) |
| 2 | [select.go:42-84](../../internal/blast/select.go#L42) | Sort, split eligible / excluded with a reason, early outcomes |
| 3 | [select.go:91-118](../../internal/blast/select.go#L91) | The count arithmetic, the `maxTargets` cap, `minHealthyRemaining` |
| 4 | [select.go:131-139](../../internal/blast/select.go#L131) | Seeded shuffle |

## How it works

```mermaid
flowchart TB
    C["candidates from Resolve()"] --> Z{"any?"}
    Z -- no --> NT["NoTargets → Error, exit 3<br/>(selector matched nothing: a typo?)"]
    Z -- yes --> S["sort by ID (stable order for the seed)"]
    S --> O{"any opted in?"}
    O -- no --> NO["NotOptedIn → Rejected, exit 2"]
    O -- yes --> R{"any eligible<br/>(opted in AND ready)?"}
    R -- no --> NH["NoHealthy → Skipped, exit 2"]
    R -- yes --> U{"fault uses<br/>blast radius?"}
    U -- "no (a proxy)" --> ALL["select all eligible"]
    U -- yes --> N["count = value, or ceil(total × value%)<br/>count = min(count, total, maxTargets)<br/>if total − count < minHealthy: count = total − minHealthy"]
    N --> F{"count ≥ 1?"}
    F -- no --> TF["TooFew → Skipped, exit 2<br/>nothing injected"]
    F -- yes --> SH["shuffle(seed), take count<br/>the rest: 'spared by blast radius'"]
```

A worked example: inventory has 2 replicas, and the experiment says `percent 50, minHealthyRemaining 1`.

| | Value |
|---|---|
| eligible | 2 |
| count = ceil(2 × 50 %) | 1 |
| 2 − 1 = 1 ≥ minHealthy 1 | ok |
| result | 1 container stopped, 1 "spared by blast radius" |

The same experiment on a single replica gives `count = 1`, but `1 − 1 = 0 < 1`, so count becomes 0: **Skipped**, nothing touched. That is e2e scenario 08.

Why each outcome maps to that status:

| Outcome | Status | Why |
|---|---|---|
| `NoTargets` | Error | Most likely a wrong selector: the experiment is broken |
| `NotOptedIn` | Rejected | A policy decision, not a failure |
| `NoHealthy`, `TooFew` | Skipped | The system isn't in a state where the experiment is safe, or its owner protects it. The reason lists why none can be hit |

## Review checklist

- [ ] `minHealthyRemaining` counts only **eligible** targets. A replica that is ready but not opted in doesn't count as "healthy remaining". That's conservative: is it what you want?
- [ ] Rounding up in percent mode (`ceil`) means 10 % of 3 replicas is 1. Is up the right direction?
- [ ] `math/rand` with a seed is fine here (not security). The seed itself comes from `crypto/rand` in the CLI.

## Open points

> **Update 2026-12-11:** point 1 is fixed (`maxTargets` now caps every mode here). A second gap, G1, was found and fixed: `minHealthyRemaining: 0` allowed a full outage. One target now always stays healthy unless `allowFullOutage` is set (which admission always refuses for now). See [Gaps G1–G4](README.md#gaps-from-the-scenario-catalogue-g1g4).

1. **`maxTargets` isn't applied here.** Admission checks it only in count mode (see [04 open point 2](04-safety.md#open-points)). This function is the natural place to cap `count` at `maxTargets` for both modes.

## Tests that prove it

Its own tests are in [select_test.go](../../internal/blast/select_test.go): `TestMaxTargetsCapsEveryMode`, `TestMinHealthyWinsOverBlastRadius` and `TestZeroMinHealthyIsNotAFullOutage`.

Also tested through the runner ([runner_test.go](../../internal/runner/runner_test.go)): `TestBlastRadiusOutcomes` covers each outcome; `TestSameSeedSameTargets` covers reproducibility. In e2e, scenarios 04–07 select 1 of 2 and scenario 08 skips a single replica.

## Decision

**Keep. Mandatory.** It's the difference between "kill one pod" and "kill the service". The `maxTargets` cap is in place.
