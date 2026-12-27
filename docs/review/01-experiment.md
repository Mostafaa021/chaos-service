# 01 · Experiment model

🟥 Core · Go · [`internal/experiment`](../../internal/experiment) · 421 lines · [back to the guide](README.md)

## Role

The experiment is the **only thing a team writes** to use chaos. This package reads that YAML file and turns it into a Go struct the rest of the code trusts. It does three jobs:

- **Strict decoding.** An unknown field is an error, so a typo like `maxx: 0.05` can never silently remove a threshold.
- **Defaults**, for fields teams usually don't care about.
- **Validation** that lists **every** problem at once, so the author fixes them in one go.

The same parser reads the server's JSON: `POST /api/experiments` accepts either form ([20](20-api.md)).

It does *not* check plugin params, guardrails or opt-in. Those need the environment config or a live system, so they live in [04 safety](04-safety.md) and the adapters.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [model.go:19-48](../../internal/experiment/model.go#L19) | The shape of an experiment: `Experiment` → `Spec` → target, fault, blast radius, duration, checks, abort rules, recovery, observation |
| 2 | [model.go:163-209](../../internal/experiment/model.go#L163) | `Check.Within` and `AbortRule.Breached`: the two comparisons every verdict depends on |
| 3 | [load.go:58-75](../../internal/experiment/load.go#L58) | `Parse`: strict decode → content hash as version → defaults → validate |
| 4 | [load.go:96-110](../../internal/experiment/load.go#L96) | Defaults: interval 5s, maxGaps 3, recovery 2m, blast mode percent |
| 5 | [load.go:206-360](../../internal/experiment/load.go#L206) | `Validate`: every rule, collected into one `ValidationError` |
| 6 | [experiment_test.go](../../internal/experiment/experiment_test.go) | 9 tests |

## How it works

```mermaid
flowchart LR
    Y["experiment.yaml"] --> D["strict decode<br/>KnownFields(true)"]
    D -- "unknown field" --> E1["error: field maxx not found"]
    D --> H["Version = sha256(file)[:12]"]
    H --> DF["apply defaults"]
    DF --> V["Validate()<br/>collect ALL problems"]
    V -- "problems" --> E2["ValidationError<br/>- problem 1<br/>- problem 2"]
    V -- "ok" --> X["*Experiment<br/>(trusted by everyone else)"]
```

An experiment, field by field:

```yaml
apiVersion: chaos/v1
kind: Experiment
metadata: { name: mesh-inventory-stop, team: demo }
spec:
  environment: mesh                    # must exist in chaosctl.yaml (checked in 04)
  target:   { kind: docker, selector: { com.docker.compose.service: inventory } }
  fault:    { type: docker.container-stop, params: { mode: stop } }   # params checked by the plugin
  blastRadius: { mode: percent, value: 50, minHealthyRemaining: 1 }
  duration: 45s
  steadyState:                         # the hypothesis: each query must stay in bounds
    - { name: gateway-error-rate, query: "...", max: 0.10 }
  abortWhen:                           # looser bound + "for": stop early, rollback, Failed
    - { ref: gateway-error-rate, max: 0.15, for: 15s }
  recovery:    { within: 60s }         # after rollback, steady state must return within this
  observation: { interval: 5s, maxGaps: 3 }
```

Step by step:

1. **Strict decode.** `yaml.v3` with `KnownFields(true)`. Any key the struct doesn't have fails the whole file.
2. **Version.** The first 12 hex characters of the file's SHA-256. Every run records it, so a report always says exactly which text was run. Editing even a comment changes the version, which is intended.
3. **Defaults.** Only for fields where a sensible value exists. There is no default for `steadyState`: without a hypothesis the result means nothing.
4. **Validate.** About 25 rules:
   - required fields;
   - target kind is `kubernetes`, `docker` or `toxiproxy`;
   - blast radius in range;
   - unique check names, and each check has a `min` or `max`;
   - each `abortWhen.ref` names an existing check;
   - interval ≥ 1s, maxGaps ≥ 1;
   - `spec.load`: target, pattern and rate must fit together ([26](26-extra-traffic.md)). Only the pattern `steps` works without a fault; its duration is calculated ([27](27-traffic-limit.md)).
5. **`Duration` type.** Reads `"45s"` and `"5m"` from YAML and prints the same way back ([model.go:224](../../internal/experiment/model.go#L224)).

## Review checklist

- [ ] Is every field a team needs present, and nothing they don't? (Compare with [design §5](../design.md).)
- [ ] Does every validation message say **what to change**, not just what's wrong?
- [ ] `Check.Within` uses `<` and `>`, so a value exactly equal to `max` passes. Is that the intended boundary?
- [ ] Is the version hash (whole file, comments included) what you want, or should it hash only the meaning?
- [ ] Are the defaults (5s interval, 3 gaps, 2m recovery) right for your services?

## Open points

None found in this package.

## Tests that prove it

| Test | Proves |
|---|---|
| `TestParseValidAppliesDefaults` | A minimal valid file parses and gets the defaults |
| `TestUnknownFieldRejected` | A typo fails instead of being ignored |
| `TestValidationListsAllProblems` | Many problems are reported together |
| `TestChecks` | `Within` and `Breached` boundaries |
| `TestTimingLimits` | `observation.interval` ≤ 30s, an abort rule's `for` shorter than `duration`, `recovery.within` ≥ 0 (code review CR2, CR7, CR8) |
| `TestCheckForMustBeShorterThanDuration` | A check's `for` must be shorter than `duration`, or it could never count |
| `TestJSONRoundTrip` | An experiment written as JSON and read back is the same experiment |
| `TestEveryJSONStringFormIsRead` | JSON escapes that YAML doesn't know are read correctly (CR18) |
| `TestNamesAndLimitsAStoreCannotKeepAreRefused` | Over-long names and infinite limits are refused with the reason (CR15) |

Every e2e scenario loads real experiment files through it.

## Decision

**Keep. Mandatory.** It is the public interface of the whole service: teams write this format, and changing it later costs every team. The one open choice, an optional `for:` on steady-state checks, is settled and built ([06 open point 2](06-runner.md#open-points)).
