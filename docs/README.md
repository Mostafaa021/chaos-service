# docs: everything there is to read

[← Start page](../README.md) · [All main folders](../README.md#learn-the-code-folder-by-folder)

## What it is for

How to use the tool, why it is built this way, how the code works, what is tested, and what is done.

| File or folder | What is in it |
|---|---|
| [tester-guide.md](tester-guide.md) | How to use the web app, for testers |
| [devops-guide.md](devops-guide.md) | What to run in a company and where, with diagrams, for the DevOps team |
| [components.md](components.md) | Every part, and what can replace it |
| [progress.md](progress.md) | What is done and what is next |
| [code-walkthrough.md](code-walkthrough.md) | The code explained, with links to the lines |
| [request-flows.md](request-flows.md) | What happens step by step for every request |
| [design.md](design.md) | How each part works, and why |
| [scenarios.md](scenarios.md) | Every case, its result and its proof |
| [prometheus.md](prometheus.md) | The queries behind the health checks |
| [scaling-decisions.md](scaling-decisions.md) | Shortcuts taken on purpose |
| [review](review/README.md) | One file for each component, for reviewers |
| [reports](reports) | Results of the end-to-end tests: `e2e-DATE_TIME-SUITE.md`. They are history: never change an old one |
| [pictures](pictures) | Pictures of the tester guide, taken by [a script](../scripts/guide-pictures.mjs) |

## Where to start

- **You use the tool:** [tester-guide.md](tester-guide.md). That is all you need.
- **You run it for a team:** [devops-guide.md](devops-guide.md), then [deploy](../deploy/README.md).
- **You want the overview:** [components.md](components.md), then [progress.md](progress.md).
- **You work on the code:** [code-walkthrough.md](code-walkthrough.md), with [review](review/README.md) next to it.
- **You ask "why?":** search in [design.md](design.md). It is too long to read from the top.

## Trace it

To follow one feature through all documents, for example the watchdog:

1. [progress.md](progress.md): is it done, and in which step?
2. [design.md](design.md#13-dead-man-switch): why it exists and how it should work.
3. [code-walkthrough.md](code-walkthrough.md#17-the-watchdog): where the code is.
4. [scenarios.md](scenarios.md#19-the-watchdog): which cases are covered, and which test proves each.
5. [reports](reports): the last run of that test.

## Review it

- Does a document still describe the old behaviour? Search for the old words in **all** of them.
- Does a diagram still show something as planned that exists?
- Does a later report show a pass for each scenario that failed?

```powershell
python scripts/check-docs.py
node scripts/mermaid-check/check.mjs
```

More: [which document to update when](../CLAUDE.md#keep-the-documents-up-to-date)
