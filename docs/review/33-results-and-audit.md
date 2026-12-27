# 33 · Results and audit log

🟥 Core + 🟨 Integration · Go, SQL, Angular · [`internal/storage/control.go`](../../internal/storage/control.go), [`internal/api/api.go`](../../internal/api/api.go), [`web/src/app/shared/history.ts`](../../web/src/app/shared/history.ts) · 30 min · [back to the guide](README.md)

## Role

Two pages that look back: **Results** finds an old run by what people remember about it, and **Audit log** says who did what. Both can be downloaded for Excel.

If you drop it, only the ten newest results can be found, and the audit log can only be read in the database.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §21.2](../design.md#212-results-and-audit-log) | Why pages follow the last row instead of a page number |
| 2 | [control.go:349](../../internal/storage/control.go#L349) | What a list can be filtered by; an empty field means "any" |
| 3 | [control.go:412](../../internal/storage/sqlserver/control.go#L412) ★ | The numbers of the rows are found first, the rows are read after |
| 4 | [api.go:927](../../internal/api/api.go#L927) | At most 500 rows a call; a wrong date is an error, never "no filter" |
| 5 | [history.ts:44](../../web/src/app/shared/history.ts#L44) ★ | Both pages use it: the filter lives in the address, a page at a time |
| 6 | [csv.ts:2](../../web/src/app/shared/csv.ts#L2) | A name such as `=HYPERLINK(…)` must stay text in Excel |

## How it works

```mermaid
flowchart LR
    U["Address of the page<br/>?status=Failed&from=…"] --> H["History<br/>shared by both pages"]
    H -->|"GET /api/runs?state=finished…<br/>GET /api/audit?…<br/>50 rows, then before=last row"| A["api: listRuns, listAudit"]
    A --> S["storage.ControlStore<br/>ListJobs, ListAudit"]
    S --> DB[("run_queue · audit_log")]
    H --> T["Table on screen"]
    H -->|"500 rows a call,<br/>at most 10,000"| C["CSV file,<br/>made in the browser"]
```

## Review checklist

- [ ] Nothing in the audit log can be changed or deleted through the app.
- [ ] The log holds no password, token or address of a channel.
- [ ] A search through old runs reads the small index, never the documents of the runs.
- [ ] A row that arrives while someone reads doesn't move the older pages.
- [ ] A file is complete, or there is no file and a message.
- [ ] A line about a run or an experiment names the experiment.

## Metrics

None.

## Code review

High effort, 2026-12-24. Every finding is fixed: [CR69–CR73](README.md#code-review-findings-on-the-results-and-the-audit-log-cr69cr73).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | Results go only when an administrator runs `chaosctl prune` ([17](17-storage.md#open-points)); audit entries never | Accept. The first page is always fast. A search that finds little looks through the whole index, or the whole log |
| 2 | A file holds the newest 10,000 rows. The page says so when there are more | Choose a shorter period |
| 3 | Two runs can't be compared side by side | Add when testers ask for it |
| 4 | Lines written before this version don't always name the experiment, so a search by name can miss them | Accept. Search for the run's ID or the person |
| 5 | Whoever administrates the database can change the log | Accepted. Copy it to a system of its own if an auditor asks for proof |

## Tests that prove it

| Test | Proves |
|---|---|
| `OldRunsCanBeFound`, `AuditCanBeSearched` | Every filter and the pages, on both stores |
| `TestTheRunsOfTheLastHourAreFoundWithoutReadingAllRuns` | The results stay cheap with many old runs |
| `TestOldRunsAreFoundByWhatPeopleRemember`, `TestWhoIsSignedInReadsTheAuditLog` | The calls: filters, wrong values, who may read |
| `TestTheAuditLogNamesTheExperiment` | One search by name finds the whole story of an experiment |
| `TestTheAppHasWordsForEveryAuditedAction` | A new action can't be forgotten in the app |
| `history.spec.ts`, `csv.spec.ts` | The pages, the filter in the address, the file |
| e2e S31, and S15 in the browser | The real containers ([scenarios §24](../scenarios.md#24-results-and-audit-log)) |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. A weakness found last month is only useful if somebody can find it again.
