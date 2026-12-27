# 11 · Report: JSON, JUnit and the summary

🟥 Core · Go, `encoding/json`, `encoding/xml` · [`internal/report/report.go`](../../internal/report/report.go) · 150 lines · [back to the guide](README.md)

## Role

Turns a `runner.Result` into **evidence** three ways:

| Output | For | Contains |
|---|---|---|
| **JSON report** | Audit, debugging, the server's `GET /api/runs/{id}/report` and its web app | Everything: every event with a timestamp, per-phase stats per check, selection with the seed and reasons, rollback outcome, manual steps |
| **JUnit XML** | Jenkins test results | One test case per run, mapped to pass / failure / error / skipped |
| **Text summary** and live **event lines** | A person watching the terminal | Phase changes, each sample with ok/VIOLATION, the verdict block |

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [report.go:20-29](../../internal/report/report.go#L20) | `WriteJSON`: the `Result` struct as-is |
| 2 | [report.go:63-90](../../internal/report/report.go#L63) | `WriteJUnit`: the status mapping |
| 3 | [report.go:92-157](../../internal/report/report.go#L92) | `Summary`: the end-of-run block, including manual undo steps |
| 4 | [report.go:165-175](../../internal/report/report.go#L165) | `PrintEvent`: one line per event |

## How it works

```mermaid
flowchart LR
    R["runner.Result"] --> J["WriteJSON<br/>into the configured storage<br/>+ a file with --report"]
    R --> X["WriteJUnit<br/>--junit"]
    R --> S["Summary → stdout"]
    E["runner.Event (live)"] --> P["PrintEvent → stdout<br/>or --json-events"]
    X --> JK["Jenkins junit step"]
```

The JUnit mapping decides what Jenkins shows:

| Status | JUnit | Jenkins test view |
|---|---|---|
| Passed, Measured, DryRun | pass | green |
| Failed | `<failure>` | **red: the service** |
| Error, NeedsManualIntervention | `<error>` | **red: the tool or a stuck fault** |
| Inconclusive, Skipped, Rejected, Cancelled | `<skipped>` | yellow |

The build result itself comes from the **exit code** (see [06](06-runner.md#what-the-exit-codes-mean-for-jenkins) and [13](13-packaging-and-jenkins.md)). JUnit is for the test view and history.

## Review checklist

- [ ] Does the JSON contain anything sensitive? It includes query strings, target names and fault params. Usually fine; check for your environment.
- [ ] Is one JUnit case per run what you want, or one case per steady-state check?
- [ ] Reports are written with `0644` permissions in the state dir. OK on shared agents?

## Open points

None.

## Tests that prove it

| Test | Proves |
|---|---|
| `TestJUnitMapping` | Each status → the right JUnit element |
| `TestSummaryShowsManualSteps` | NeedsManualIntervention prints the undo commands |
| `TestSummaryOfASearchShowsItsSteps` | A search for the traffic limit prints its steps and no fault |

Every e2e scenario prints the summary, and the harness asserts on its text.

## Decision

**Keep. Mandatory** (JUnit only if you use Jenkins). The JSON report is the only record of *why* a run got its verdict.
