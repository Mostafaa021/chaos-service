# 37 · Pipelines

🟥 Core + 🟨 Integration · Go, Angular, Jenkins · [`internal/cli/remote.go`](../../internal/cli/remote.go), [`internal/control/accounts.go`](../../internal/control/accounts.go), [`internal/api/api.go`](../../internal/api/api.go), [`examples/jenkins`](../../examples/jenkins) · 40 min · [back to the guide](README.md)

## Role

A pipeline such as Jenkins starts a saved experiment after each deploy, and a weakness stops the release before production. It works through the server, with an account that can do nothing else.

If you drop it, people have to remember to test each release, or every pipeline needs access to the cluster and to the database ([13](13-packaging-and-jenkins.md)).

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [design §17](../design.md#17-jenkins-integration) | What a pipeline may do, and why it is so little |
| 2 | [api.go:115](../../internal/api/api.go#L115) ★ | The list of open calls. Everything else is closed |
| 3 | [api.go:355](../../internal/api/api.go#L355) ★ | A cookie of a person, or a token of a pipeline, and never one for the other |
| 4 | [accounts.go:133](../../internal/control/accounts.go#L133) | One token for each account, with an end |
| 5 | [control.go:328](../../internal/control/control.go#L328) ★ | No waiting for approvals, and nothing that somebody from outside the team changed |
| 6 | [remote.go:317](../../internal/cli/remote.go#L317) ★ | One start, whatever happens to the connection. What a stopped build does |
| 7 | [remote.go:200](../../internal/cli/remote.go#L200) | How the live view goes on after a cut |
| 8 | [Jenkinsfile](../../examples/jenkins/Jenkinsfile) ★ | Exit code to build result, and `post { aborted }`, which waits until the fault is undone |
| 8a | [job.groovy](../../examples/jenkins/local/job.groovy) | The three things that the local Jenkins changes in it |
| 9 | [users.ts](../../web/src/app/pages/users.ts) | The token is on screen once |

## How it works

```mermaid
stateDiagram-v2
    [*] --> Find: chaosctl run NAME --server
    Find --> Start: one experiment has this name
    Find --> [*]: none, or several · exit 3
    Start --> Follow: the run, new or of the same key
    Start --> [*]: refused by a rule · exit 2
    Start --> [*]: wrong token, no answer · exit 3
    Follow --> Follow: connection lost, again from the last event
    Follow --> Result: the run is over
    Follow --> [*]: server away for 5 minutes · exit 3
    Result --> [*]: JUnit, JSON · exit code of the run
    note right of Follow
      SIGTERM: ask the server to end
      the run, and stay until it did
    end note
```

## Review checklist

- [ ] A new call of the API is closed for pipelines until somebody opens it.
- [ ] The token is in no log, no argument and no file, and is never sent to another host.
- [ ] A lost answer or a repeated stage never starts a second run.
- [ ] A build that is stopped or killed never leaves a fault without an owner.
- [ ] Only exit code 0 goes on to production.
- [ ] Nobody can use a pipeline to break a service that they may not break themselves.

## Metrics

None of its own. `GET /api/runs` and the page **Results** show the runs of a pipeline by its name.

## Code review

High effort, 2026-12-24. Every finding is fixed: [CR83–CR84](README.md#code-review-findings-on-the-pipelines-cr83cr84).

## Open points

| # | Point | Suggestion |
|---|---|---|
| 1 | One token for each account. While you change the secret in the pipeline, its builds are refused | Accepted: exit 3 makes them unstable, and nothing breaks. Use one account for each Jenkins |
| 2 | Nobody is told before a token ends | The page **Users** shows the date. A message some days before is a small addition, if it is needed |
| 3 | An experiment lives in the app, not next to the code of the service | [Scaling decision 10](../scaling-decisions.md#10-experiments-of-a-pipeline) |
| 4 | A pipeline sees the results of all teams, as every signed-in person does | Accepted. The results hold no addresses and no secrets |
| 5 | The stage ran in a real Jenkins (J01–J05), but in the container of Jenkins. The pod that the Jenkinsfile asks for wasn't part of it | Try it once in your Jenkins with one service, before others copy it |
| 6 | After a restart of Jenkins, a build waits about 10 minutes until it notices that `chaosctl` is gone | Accepted: that time belongs to Jenkins, and the result is safe |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestAPipelineMayOnlyStartWatchAndEndRuns` | Every call of the server, one by one |
| `TestTheTokenOfAPipeline`, `TestTokensAndSessionsAreNotInterchangeable`, `TestThePipelineAccountHasNoPassword` | Replaced, ended and disabled tokens; no other way in |
| `TestAPipelineCantWaitForAnApproval`, `TestAPipelineDoesntStartWhatAnOutsiderChanged`, `TestAPipelineNeverApproves` | The rules of teams |
| `remote_test.go` in `internal/cli` | Real server: lost answers, a restart, a silent connection, a stopped build, exit codes, redirects |
| `storagetest.RunControl` | Tokens for a year, and their end, in memory and SQL Server |
| `pages.spec.ts`, e2e S15 | Account and token in the app |
| e2e S34–S36 | Builds in containers against the packaged server ([scenarios §28](../scenarios.md#28-pipelines)) |
| e2e J01–J05 | The committed Jenkinsfile in a real Jenkins: result of the build, test result, report, link in both directions, a stopped build, a restart. Only a success goes on to production |

## Decision

- [ ] Keep · [ ] Defer · [ ] Drop

My recommendation: **keep**. It is the step that turns single tests into a gate before production.
