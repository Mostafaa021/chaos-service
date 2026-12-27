# Progress checklist

Where every piece of work stands, phase by phase. Update it at the end of every step. A step counts as **done** only when its whole [definition of done](#definition-of-done-for-every-step) is met.

| Mark | Status | Means |
|---|---|---|
| ✅ | **Done** | Built, tested (unit + e2e where it applies), reviewed and documented |
| 🔄 | **In progress** | Being worked on now |
| ⏳ | **Pending** | Known and scoped, but waiting: on your decision, your approval, or an earlier step |
| ⬜ | **Not started** | Planned for a later phase; no work yet |

Last updated: 2026-12-24.

## Contents

1. [Overview](#overview)
2. [Definition of done for every step](#definition-of-done-for-every-step)
3. [Phase 1: CLI local mode](#phase-1-cli-local-mode)
4. [Phase 1: pending decisions and follow-ups](#phase-1-pending-decisions-and-follow-ups)
5. [Kubernetes test clusters on Docker Desktop](#kubernetes-test-clusters-on-docker-desktop)
6. [Phases 2–5](#phases-25)
7. [Waiting for your decision](#waiting-for-your-decision)
8. [Not supported yet (backlog)](#not-supported-yet-backlog)
9. [Work log: the task lists so far](#work-log-the-task-lists-so-far)

## Overview

**Where we are:** Phases 1 and 2 are built. The server and the web app run on one machine, or in a cluster with a Helm chart that is proven on the local cluster; your real cluster comes when you name it. Phase 3 has the Chaos Mesh faults on a local cluster, extra traffic during a fault, a search for how much traffic a service can take, and the watchdog, so it is complete. Phase 4 is built too, with one server for several clusters. Phase 5 is built: pipelines such as Jenkins start experiments through the server. So every phase of the design is built. Phase 1 is green because everything it promised works.

| Phase | Goal | Done | Status | What you can use today | What is left |
|---|---|---|---|---|---|
| [1](#phase-1-cli-local-mode) | Run chaos from the command line | 27 of 27 | ✅ Built and merged | `chaosctl` with pod kill, container stop and latency faults | Nothing. The [8 optional follow-ups](#phase-1-pending-decisions-and-follow-ups) are done too |
| [2](#phase-2-server-and-web-app) | A shared server and a web app for testers | 10 of 10 | ✅ Built | The web app, with the server and its agents behind it, on one machine or [in a cluster](../deploy/README.md); teams that approve runs on their services; opening hours per environment; messages in Microsoft Teams | Installing it in your real cluster needs its name, a host name with certificate and a database from you |
| [3](#phase-3-more-faults-and-load) | More faults, load, and an extra safety net | 6 of 6 | ✅ Built | Six Chaos Mesh faults in the app on a local cluster, also on the 10 services; extra traffic during any fault, with limits set in the app; how much traffic a service can take; a watchdog for forgotten faults; a guide for testers | — |
| [4](#phase-4-settings-schedules-and-more-clusters) | Settings, schedules, audit page, several clusters | 4 of 4 | ✅ Built | Results page and audit log; safety rules set in the app; experiments that start by themselves; one app for [several clusters](../deploy/README.md#one-more-cluster) | Trying it with your real clusters needs their names and an address with certificate from you |
| [5](#phase-5-jenkins-automation) | Jenkins runs chaos in the pipeline through the server | 2 of 2 | ✅ Built | `chaosctl run NAME --server` in a pipeline, accounts with a token for it, and a [stage to copy](../examples/jenkins/Jenkinsfile), and a Jenkins to try it on your computer | Adding the stage to your real pipelines needs a pipeline account, its token in Jenkins, and the image in your registry |

```mermaid
flowchart LR
  P1["Phase 1 · command line<br/>✅ built<br/>✅ 8 optional follow-ups"]
  P2["Phase 2 · server and web app<br/>✅ server · queue · agents · accounts · kill switch<br/>✅ Angular app<br/>✅ teams that own services, approvals<br/>✅ time windows<br/>✅ Teams messages<br/>✅ Helm chart for a cluster"]
  P3["Phase 3 · more faults and load<br/>✅ lab: Chaos Mesh · k6 by hand<br/>✅ Chaos Mesh faults<br/>✅ 10 services in the cluster<br/>✅ fault under extra traffic<br/>✅ how much traffic it can take<br/>✅ watchdog · dead-man switch"]
  P4["Phase 4 · settings and schedules<br/>✅ results · audit log<br/>✅ safety rules in the app<br/>✅ schedules · random experiments<br/>✅ several clusters"]
  P5["Phase 5 · Jenkins<br/>✅ runs through the server<br/>✅ accounts and tokens for pipelines<br/>✅ stage to copy<br/>✅ proven in a real Jenkins"]
  P1 --> P2 --> P3 --> P4 --> P5
  classDef done fill:#d4edda,stroke:#2e7d32,color:#1b5e20
  classDef doing fill:#fff3cd,stroke:#f9a825,color:#5d4037
  classDef todo fill:#eeeeee,stroke:#9e9e9e,color:#424242
  class P1,P2,P3,P4,P5 done
```

Green = built, yellow = being worked on, grey = not started, or only prepared.

## Definition of done for every step

Every step of every phase goes through the same loop. Nothing is committed, pushed or opened as a pull request until the code review is done and the e2e smoke run of every touched suite has passed, and even then only when you ask. The three full suites run once, at the end of a phase. If only one suite or test fails, it is fixed and only the tests related to the fix run again, not all suites ([rule](../CLAUDE.md#shipping-gate)).

```mermaid
flowchart TD
  D["1 · Design<br/>section in design.md<br/>Mermaid diagram + request flow"] --> C["2 · Code<br/>behind a port (plugins, storage.Store)<br/>no provider imported by the core"]
  C --> U["3 · Unit tests<br/>fakes for every adapter<br/>one test per path, incl. edge cases"]
  U --> E["4 · E2E scenario<br/>against the polyglot mesh<br/>on SQL Server storage"]
  E --> S["5 · Scenario catalogue<br/>row with result, exit code, proof"]
  S --> W["6 · Walkthrough + review docs<br/>diagram per step, line links,<br/>tests table, open points, decision"]
  W --> R["7 · Code review<br/>high effort, line by line"]
  R --> F{"Findings?"}
  F -- yes --> X["Fix each with a test<br/>update every doc it touches"] --> U
  F -- no --> V["8 · Verify<br/>go test, vet, gofmt<br/>e2e: smoke + related scenarios<br/>of every touched suite → dated report<br/>end of a phase: the three full suites<br/>docs: links, Mermaid, tables"]
  V --> T{"A test fails?"}
  T -- yes --> Y["Fix it, rerun only<br/>the tests related to the fix"] --> T
  T -- no --> K["9 · Update the tester guide,<br/>the README and this checklist"]
  K --> A{"You ask to commit?"}
  A -- yes --> P["Branch, commit, PR"]
```

| # | Deliverable | Where |
|---|---|---|
| 1 | Design section with Mermaid diagrams; a request flow for every new entry point | [design.md](design.md), [request-flows.md](request-flows.md) |
| 2 | Code behind a port; core never imports a provider; comments explain *why* | `internal/…` |
| 3 | Unit tests with fakes, covering failures and edge cases; test names say what they prove | `*_test.go` |
| 4 | E2E scenario(s) with the real binary; after each, no fault left, every container running, error rate back to baseline | [test/e2e](../test/e2e) |
| 5 | A row in the scenario catalogue: case, what happens, result + exit code, proof | [scenarios.md](scenarios.md) |
| 6 | Metrics: the PromQL each check uses, and how to run it by hand (`chaosctl query`) | [prometheus.md](prometheus.md) |
| 7 | Code walkthrough section (diagram, links to exact lines) and a review file (reading order, tests table, open points, decision) | [code-walkthrough.md](code-walkthrough.md), [review/](review/README.md) |
| 8 | Component entry: role, stack, mandatory / experimental / test-only | [components.md](components.md) |
| 9 | High-effort code review; every finding fixed with a test, or decided and recorded as an open point | [review/README.md](review/README.md#open-points-and-fixes) |
| 10 | `go test ./...` (SQL Server suite included), `go vet`, `gofmt`; an e2e smoke run of every suite the change touches, with a dated report; the three full suites at the end of a phase (since 2026-12-23). File storage needs no e2e run since 2026-12-22. After a failure, only the tests related to the fix run again | [reports/](reports/) |
| 11 | Docs checks: no broken links or line links, every Mermaid diagram parses, every table has the right columns | — |
| 12 | README still true for a newcomer: phases, faults, tools, setup, architecture ([rule](../CLAUDE.md#keep-the-documents-up-to-date)) | [README.md](../README.md) |
| 13 | Tester guide matches the tool, with a line under "What's new"; its steps followed in the running app ([rule](../CLAUDE.md#keep-the-documents-up-to-date)) | `tester-guide.md` |
| 14 | This checklist updated | here |

## Phase 1: CLI local mode

| # | Item | Status | Proof |
|---|---|---|---|
| 1 | Design doc, actors and request flows | ✅ | [design.md](design.md), [request-flows.md](request-flows.md) |
| 2 | Experiment model and strict validation | ✅ | [review 01](review/01-experiment.md) |
| 3 | Plugin contract (`Injector`, `ActiveChecker`, platform-unavailable and fault-lost errors) | ✅ | [review 02](review/02-plugin-contract.md) |
| 4 | Rollback record (intent stored before inject) and executor (retries, sweep) | ✅ | [review 03](review/03-rollback.md) |
| 5 | Safety: config, admission, kube-context allow-list, target lock and takeover rule | ✅ | [review 04](review/04-safety.md) |
| 6 | Blast radius (count / percent, `minHealthyRemaining`, never a full outage) | ✅ | [review 05](review/05-blast-radius.md) |
| 7 | Runner: lifecycle, observation, verdict rules | ✅ | [review 06](review/06-runner.md) |
| 8 | Prometheus adapter ("no data" is never zero) | ✅ | [review 07](review/07-prometheus.md) |
| 9 | Toxiproxy faults: latency, and since 2026-12-24 four more | ✅ | [review 08](review/08-toxiproxy-injector.md) |
| 10 | Docker container stop / pause, with marker volumes | ✅ | [review 09](review/09-docker-injector.md) |
| 11 | Kubernetes pod kill (run on kind) | ✅ | [review 10](review/10-kubernetes-injector.md), [design §32.7](design.md#327-kubernetes-on-kind) |
| 12 | Report: JSON, JUnit, human summary | ✅ | [review 11](review/11-report.md) |
| 13 | CLI: `run`, `validate`, `query`, `cleanup`, `runs`, `report`, `plugins` | ✅ | [review 12](review/12-cli.md) |
| 14 | Pluggable storage: file + SQL Server, conformance suite | ✅ | [review 17](review/17-storage.md) |
| 15 | Packaging: Alpine non-root image, Jenkinsfile | ✅ | [review 13](review/13-packaging-and-jenkins.md) |
| 16 | Polyglot demo mesh: 10 services in Go, .NET, Java, Node.js | ✅ | [review 14](review/14-demo-mesh.md) |
| 17 | Example experiments and environment config | ✅ | [review 15](review/15-experiments-and-config.md) |
| 18 | E2E suite: 30 scenarios for the command line today, on SQL Server storage (file storage optional), dated reports | ✅ | [review 16](review/16-e2e-suite.md), [reports/](reports/) |
| 19 | Prometheus how-to and `chaosctl query` | ✅ | [prometheus.md](prometheus.md) |
| 20 | Code walkthrough, components, review guide | ✅ | [code-walkthrough.md](code-walkthrough.md), [components.md](components.md), [review/](review/README.md) |
| 21 | Scenario catalogue (about 190 cases, with the lab and the server) | ✅ | [scenarios.md](scenarios.md) |
| 22 | First review: 12 open points fixed | ✅ | [review/README.md](review/README.md#open-points-and-fixes) |
| 23 | Scenario gaps G1–G4 fixed | ✅ | [review/README.md](review/README.md#gaps-from-the-scenario-catalogue-g1g4) |
| 24 | High-effort code review: findings CR1–CR8 fixed, each with a test | ✅ | [review/README.md](review/README.md#code-review-findings-cr1cr8), e2e 20/20 on [file](reports/e2e-2026-12-11_212934-file.md) and [SQL Server](reports/e2e-2026-12-11_213816-sqlserver.md) |
| 25 | CLI unit tests of its own | ✅ | `lostRecord` ([cleanup_test.go](../internal/cli/cleanup_test.go)), the verification after a `cleanup` ([recovery_test.go](../internal/recovery/recovery_test.go)), `serve`, `user` and the kill switch for `run` ([server_test.go](../internal/cli/server_test.go)), and a repeated idempotency key, whatever became of the first run ([run_test.go](../internal/cli/run_test.go)) |
| 26 | CI on every PR: build, gofmt, vet, unit tests with a real SQL Server, doc checks | ✅ | [ci.yml](../.github/workflows/ci.yml) |
| 27 | Working rules and doc checkers in the repo, so any machine follows the same way of working | ✅ | [CLAUDE.md](../CLAUDE.md), [scripts/](../scripts) |

## Phase 1: pending decisions and follow-ups

Phase 1 works without these. They are improvements found on the way. On 2026-12-24 you gave the go-ahead for all of them; they follow one pull request at a time.

| # | Item | Status | Waiting on |
|---|---|---|---|
| 1 | Merge the Phase 1 pull request (pull request 1 of the earlier, private repository) | ✅ | Merged |
| 2 | Pod kill through the eviction API, so PodDisruptionBudgets are respected | ✅ | [§8.1](design.md#81-disruption-budgets), [review 10](review/10-kubernetes-injector.md), K31 and K50–K52 in [scenarios §3](scenarios.md#3-kubernetes--killing-pods) |
| 3 | Lock expiry and heartbeats use database time instead of each agent's clock | ✅ | Done with the server: every shared provider brings its own clock (`Store.Now`, [review 17](review/17-storage.md#open-points)) |
| 4 | Retention: `chaosctl prune`, paging in `runs` | ✅ | [§33](design.md#old-runs), [review 17](review/17-storage.md), S11–S17 in [scenarios §11](scenarios.md#11-storage) |
| 5 | SQL login rights: an administrator sets up the tables, chaosctl only reads and writes rows | ✅ | [§33](design.md#who-sets-up-the-tables), [review 17](review/17-storage.md), S18–S23 in [scenarios §11](scenarios.md#11-storage) |
| 6 | Toxiproxy `timeout`, `reset_peer`, `bandwidth`, `slicer` toxics | ✅ | [§8.2](design.md#82-disturbed-connections), [review 08](review/08-toxiproxy-injector.md), [scenarios §5.2](scenarios.md#52-no-answer-cut-narrow-in-pieces) |
| 7 | Detect a deploy, deleted namespace or eviction during a run (design §16) | ✅ | [§16](design.md#16-environment-changes-during-a-run), [review 38](review/38-changes-during-a-run.md), K30 and K44–K49 in [scenarios §3.4](scenarios.md#34-when-recovery-goes-wrong) |
| 8 | Run the Kubernetes scenarios on Docker Desktop's Kubernetes, single- and multi-node ([below](#kubernetes-test-clusters-on-docker-desktop)) | ✅ | P01–P05 there, 5/5 ([report](reports/e2e-2026-12-24_165511-pods.md)). Several nodes: N01–N07 on a cluster of the `kind` CLI |

## Kubernetes test clusters on Docker Desktop

The Kubernetes scenarios ran so far on a one-node cluster made with the standalone `kind` CLI ([design §32.7](design.md#327-kubernetes-on-kind)). Docker Desktop (4.47 here) has Kubernetes built in, so no extra tool is needed. It offers two modes, both chosen in **Settings → Kubernetes**:

| Mode | Cluster | Use it for |
|---|---|---|
| **kubeadm** | One node | The pod scenarios: kill 1 of N, percentages, guardrails, not opted in, disallowed context, cleanup after a crash or a context switch (K1–K23, K25–K31, K33–K52) |
| **kind** | One or more nodes (pick the node count and version) | Scenarios that need several nodes: a DaemonSet pod per node (K24), a node failing mid-run (K32), replicas spread across nodes, and later node drain (backlog) |

```mermaid
flowchart LR
  DD["Docker Desktop<br/>Settings → Kubernetes"] --> M{"Mode"}
  M -- kubeadm --> S["single node"]
  M -- kind --> K["1..n nodes"]
  S --> CTX["kube context<br/>docker-desktop"]
  K --> CTX
  CTX --> CFG["add it to the environment's<br/>kubernetes.contexts allow-list"]
  CFG --> RUN["chaosctl run examples/kubernetes/experiments/…<br/>--kube-context docker-desktop"]
```

| # | Step | Status |
|---|---|---|
| 1 | Enable Kubernetes in Docker Desktop (kubeadm first) | ✅ on 2026-12-24: **Settings → Kubernetes → Enable Kubernetes**, kubeadm, Kubernetes 1.34 |
| 2 | Script the 9 scenarios that were only run by hand: context, namespaces, `payment-service` and rights come from the test | ✅ `E2E_SUITE=pods`, P01–P05, 5/5 on the cluster of the `kind` CLI ([report](reports/e2e-2026-12-24_154918-pods.md)) |
| 3 | Run them on Docker Desktop: `$env:E2E_SUITE = "pods"`, then `go test -tags e2e -timeout 30m -count=1 -v -run TestPods ./test/e2e/` | ✅ 5/5 in 137 seconds ([report](reports/e2e-2026-12-24_165511-pods.md)) |
| 4 | Switch to the kind mode with 3 nodes; run K24 (DaemonSet) and K32 (stop a node container mid-run) | ✅ on a cluster of the `kind` CLI with 3 nodes, made for the test: `E2E_SUITE=nodes`, 2 scenarios ([report](reports/e2e-2026-12-24_101925-nodes.md)). Not run on Docker Desktop's own Kubernetes |
| 5 | Add a scripted Kubernetes e2e suite (same checks after each scenario as the mesh suite) with a dated report | ✅ on the cluster of the `kind` CLI: `E2E_SUITE=cluster`, 26 scenarios ([review 24](review/24-chaosmesh-injector.md), [25](review/25-mesh-on-kind.md)). Not run on Docker Desktop's own Kubernetes |

Free the CPU first: a Kubernetes cluster and the mesh on one machine made e2e runs flaky before (two false FAILs on 2026-12-11), so run them one at a time.

## Phases 2–5

From the [roadmap](design.md#30-roadmap). On 2026-12-22 the order changed: testers first, everything on one machine first, then a cluster (web app in one pod, service in another), and the Jenkins automation last, before production. Each item goes through the same [definition of done](#definition-of-done-for-every-step).

### Phase 2: server and web app

| # | Item | Status | Design |
|---|---|---|---|
| 1 | Server: HTTP API, run queue, saved experiments with versions, live events | ✅ | [§20](design.md#20-queue-abstraction), [§25](design.md#25-api), [review 19](review/19-control.md), [20](review/20-api.md) |
| 2 | Agents with leases and fencing tokens; another agent rolls back when one dies | ✅ | [§12](design.md#12-runner-crash-leases--fencing), [review 21](review/21-agent.md) |
| 3 | Kill switch, also for `chaosctl run` on the same storage | ✅ | [§14](design.md#14-kill-switch) |
| 4 | Accounts with roles, sessions, agent tokens, audit records | ✅ | [§26](design.md#26-auth--security) |
| 5 | Local setup in containers; 15 server e2e scenarios | ✅ | [review 22](review/22-server-packaging.md), [scenarios §15](scenarios.md#15-the-server-and-its-agents) |
| 6 | Angular app for testers: experiments, dry run, live run, needs attention, users | ✅ | [§21](design.md#21-ui-angular), [review 23](review/23-web-app.md), [scenarios §15.6](scenarios.md#156-in-the-web-app) |
| 7 | Teams that own services, and approvals | ✅ | [§7.1](design.md#71-teams-and-approvals), [review 29](review/29-teams-and-approvals.md), [scenarios §20](scenarios.md#20-teams-and-approvals) |
| 8 | Time windows | ✅ | [§7.2](design.md#72-time-windows), [review 30](review/30-time-windows.md), [scenarios §21](scenarios.md#21-time-windows) |
| 9 | Messages in Microsoft Teams | ✅ Tested with a stand-in; waits for the address of your channel | [§21.1](design.md#211-messages-in-microsoft-teams), [review 31](review/31-messages.md), [scenarios §22](scenarios.md#22-messages-in-microsoft-teams) |
| 10 | Cluster deployment: web pod, service pod, agents, Helm chart, Ingress with TLS | ✅ Proven on the local cluster. The real one needs a cluster, a host name and a database from you | [§23.1](design.md#231-the-deployment-in-a-cluster), [how to install](../deploy/README.md), [review 32](review/32-cluster-deployment.md), [scenarios §23](scenarios.md#23-the-tool-in-a-cluster) |

### Phase 3: more faults and load

| # | Item | Status | Design |
|---|---|---|---|
| 1 | Lab: k6 load profiles on the mesh, Chaos Mesh on kind with 7 experiments (run by hand, not through chaosctl) | ✅ | [§32.8](design.md#328-phase-3-lab-k6-and-chaos-mesh), [review 18](review/18-phase3-lab.md), [scenarios §14](scenarios.md#14-phase-3-lab-k6-and-chaos-mesh). Shipping gate passed 2026-12-21: code review ([CR9–CR12](review/README.md#code-review-findings-on-the-phase-3-lab-cr9cr12) fixed), e2e 20/20 on [file](reports/e2e-2026-12-21_165223-file.md) and [SQL Server](reports/e2e-2026-12-21_171309-sqlserver.md) |
| 2 | Watchdog and dead-man switch (rollback when the **only** agent is gone) | ✅ | [§13](design.md#13-dead-man-switch), [review 28](review/28-watchdog.md), [scenarios §19](scenarios.md#19-the-watchdog) |
| 3 | Chaos Mesh faults through `chaosctl` and the app: network loss, delay, partition, DNS, CPU and memory; services and allowed faults per environment; an agent for the local cluster | ✅ | [§32.9](design.md#329-chaos-mesh-through-chaosctl), [review 24](review/24-chaosmesh-injector.md), [scenarios §16](scenarios.md#16-chaos-mesh-faults-on-the-cluster) |
| 4 | The 10 services in the local cluster, so that a fault on one can be seen in the others | ✅ | [§32.10](design.md#3210-the-10-services-in-the-cluster), [review 25](review/25-mesh-on-kind.md), [scenarios §16.5](scenarios.md#165-the-10-services-in-the-cluster) |
| 5 | Extra traffic with k6: a fault under heavy traffic (A) | ✅ | [§15](design.md#15-load-generation-edge-cases), [review 26](review/26-extra-traffic.md), [scenarios §17](scenarios.md#17-a-fault-under-extra-traffic), [scaling decisions](scaling-decisions.md) |
| 6 | Extra traffic with k6: how much traffic a service can take (B), and a guide for testers | ✅ | [§15.9](design.md#159-how-much-traffic-it-can-take), [review 27](review/27-traffic-limit.md), [scenarios §18](scenarios.md#18-how-much-traffic-a-service-can-take), [tester guide](tester-guide.md) |

### Phase 4: settings, schedules and more clusters

| # | Item | Status | Design |
|---|---|---|---|
| 1 | Safety rules in the app: stricter limits, fewer faults, opening hours. Addresses and clusters stay in the settings file | ✅ | [§7.3](design.md#73-safety-rules-in-the-app), [review 34](review/34-safety-rules.md), [scenarios §25](scenarios.md#25-safety-rules-in-the-app) |
| 2 | Schedules and random experiments | ✅ | [§18](design.md#18-schedules-and-random-experiments), [review 35](review/35-schedules.md), [scenarios §26](scenarios.md#26-schedules-and-random-experiments) |
| 3 | Several clusters: one server, agents in each cluster | ✅ | [§23](design.md#23-several-clusters), [review 36](review/36-several-clusters.md), [scenarios §27](scenarios.md#27-several-clusters) |
| 4 | Results page and audit log, with a file for Excel | ✅ | [§21.2](design.md#212-results-and-audit-log), [review 33](review/33-results-and-audit.md), [scenarios §24](scenarios.md#24-results-and-audit-log) |

### Phase 5: Jenkins automation

| # | Item | Status | Design |
|---|---|---|---|
| 1 | `chaosctl run --server` and `chaosctl abort`, accounts and tokens for pipelines, a stage for Jenkins | ✅ | [§17](design.md#17-jenkins-integration), [review 37](review/37-pipelines.md), [scenarios §28](scenarios.md#28-pipelines) |
| 2 | The stage proven in a real Jenkins, which everybody can start on their computer | ✅ | [§17.5](design.md#175-proven-in-a-real-jenkins), [review 37](review/37-pipelines.md) |

## Waiting for your decision

| # | Item | Status | Design |
|---|---|---|---|
| 1 | Services added in the app, step 1: a page where an administrator adds a real service with its labels, its name in Prometheus and its URL. No settings file, no restart | ⏳ Designed on 2026-12-24. Build it now or later? | [§22.1](design.md#221-services-added-in-the-app) |
| 2 | Step 2: the page finds the services in the cluster and checks them | ⏳ After step 1 | [§22.1](design.md#finding-and-checking-a-service) |

## Not supported yet (backlog)

Kept in one place in the [scenario catalogue](scenarios.md#12-not-supported-yet): node drain or kill, several faults in one experiment, full outage on purpose. Each moves into a phase above when it is scheduled.

## Work log: the task lists so far

Every request so far, with the steps its task list had. All followed the [definition of done](#definition-of-done-for-every-step).

| # | Request | Steps | Status |
|---|---|---|---|
| 1 | Design the service | README; detailed design; actors, entry points and request flows; a diagram for every design section | ✅ |
| 2 | Build Phase 1 (`chaosctl`) | experiment model → plugin contract → rollback → safety → blast radius → runner → adapters (Prometheus, Toxiproxy, Docker, Kubernetes) → report → CLI → packaging | ✅ |
| 3 | Polyglot demo mesh | 10 services in Go, .NET, Java, Node.js; one contract; Toxiproxy, Prometheus, loadgen; e2e suite | ✅ |
| 4 | Explain the code | code walkthrough; components; review guide (01–17), one file per component | ✅ |
| 5 | Fix the 12 open points | each fixed with a test; review docs updated; e2e | ✅ |
| 6 | Persist data, loosely coupled | `storage.Store` port; file provider; SQL Server provider; conformance suite; e2e on both | ✅ |
| 7 | Usage scenarios, reports, Prometheus | who uses it how (scripts, CI/CD, future UI) with request flows; dated e2e reports; Prometheus how-to; `chaosctl query` | ✅ |
| 8 | Scenario catalogue | every Kubernetes, Docker and Toxiproxy case with result, exit code and proof; gaps G1–G4 found | ✅ |
| 9 | Fix G1–G4 | full-outage guard; scale-down during pod kill; platform unreachable while verifying; fault lost mid-run | ✅ |
| 10 | Run the code review | high-effort review of the whole codebase → 8 findings | ✅ |
| 11 | Fix CR1–CR8 | cleanup `--fault` typo; heartbeat interval cap; fault check before abort rules; file-lock takeover race; cleanup verifies targets; damaged records skipped; abort `for` and `recovery.within` validation; unit tests, vet, e2e on file and SQL Server, docs | ✅ e2e 20/20 on [file](reports/e2e-2026-12-11_212934-file.md) and [SQL Server](reports/e2e-2026-12-11_213816-sqlserver.md) |
| 12 | Track progress, keep the way of working | this checklist; the way of working saved for the next phases | ✅ |
| 13 | Kubernetes on Docker Desktop | [steps above](#kubernetes-test-clusters-on-docker-desktop) | ✅ |
| 14 | Open the Phase 1 PR | branch `phase-1-chaosctl`; check for secrets; commit; push; PR 1 | ✅ |
| 15 | Add CI, ready for another laptop | `CLAUDE.md` with the working rules (the local memory doesn't travel); doc checkers in `scripts/`; GitHub Actions workflow; green run on PR #1 | ✅ |
| 16 | Build, test and run everything locally; add k6 and Chaos Mesh to the repo | build, vet, unit tests; fix the Compose build race; install kind + Helm; Chaos Mesh on kind (values, 7 experiments, each run with before/during/after proof); k6 profiles in their own Compose project with remote write to Prometheus; design §32.8, review 18, scenarios §14, components, walkthrough §10, Prometheus how-to; doc checks; high-effort code review, CR9–CR12 fixed; e2e 20/20 on [file](reports/e2e-2026-12-21_165223-file.md) and [SQL Server](reports/e2e-2026-12-21_171309-sqlserver.md) | ✅ |
| 17 | Phase 2, first pull request: server and agent | plan agreed (testers first, local first, Jenkins last); design and request flows; shared code moved out of the CLI (`wiring`, `recovery`); control store with conformance suite on memory and SQL Server, database clock; queue, leases, fencing; API, accounts, kill switch, live events; agent; local setup in containers; 14 server e2e scenarios; reviews 19–22, scenarios §15, walkthrough §11; high-effort code review, [CR13–CR18](review/README.md#code-review-findings-on-the-server-and-agent-cr13cr18) fixed; e2e 20/20 on [file](reports/e2e-2026-12-22_183246-file.md) and [SQL Server](reports/e2e-2026-12-22_184003-sqlserver.md), server scenarios 14/14 ([report](reports/e2e-2026-12-22_180709-server.md)). After the server run, only an import in the CLI scenarios' test file changed, so that suite was not repeated (agreed with the user). Merged: PR 3 | ✅ |
| 18 | Phase 2, second pull request: the Angular app | plugins describe options and limits of their parameters; app with sign-in, dashboard, experiments, editor with dry run, live run, needs attention, users, stop everything; own nginx container; CI job; 49 unit and 9 browser tests (server e2e S15); scenarios SV31–SV44, review 23, CR19–CR36 | ✅ |
| 19 | Bring all docs up to date with the merged Phase 2 backend | every file in `docs/` compared with the code: progress, design, scenarios, walkthrough, components, request flows, Prometheus how-to, review files; line links, test names and line counts corrected; planned parts marked as not built; link, line and diagram checks | ✅ |
| 20 | Phase 3, first pull request of the cluster work: Chaos Mesh faults through the app | behaviour of Chaos Mesh measured by hand first; design §32.9 and request flow 5.17; six faults as plugins; services and allowed faults per environment (config, API, app); second agent for the local cluster with a least-privilege account; cluster e2e suite C01–C16; scenarios §16, review 24, walkthrough §13; high-effort code review, [CR37–CR45](review/README.md#code-review-findings-on-the-chaos-mesh-faults-cr37cr45) fixed; e2e: SQL Server 20/20 ([report](reports/e2e-2026-12-22_230527-sqlserver.md)), server 15/15 ([report](reports/e2e-2026-12-22_231254-server.md)), cluster 14/16, then the two that failed (C05, C06) fixed and rerun alone, both passed. The fix was in the test: it also counted a container from before a cluster restart. The two cluster reports were deleted by mistake; the next cluster run writes a new one. One run by hand in the browser on each environment; rule added: after a failure, rerun only what the fix touches. Merged as PR 5 | ✅ |
| 21 | Phase 3, second pull request of the cluster work: the 10 services in the cluster | manifests for the nine services testers can pick and the entrance; Prometheus out of the opted-in namespace; one role for the agent, bound per namespace; a test that compares both setups; example experiments, one per technology and one that spreads; cluster e2e C17–C22; design §32.10, scenarios §16.5, review 25, walkthrough §14; high-effort code review, [CR46–CR48](review/README.md#code-review-findings-on-the-10-services-in-the-cluster-cr46cr48) fixed; e2e: cluster 22/22 ([report](reports/e2e-2026-12-23_012756-cluster.md)), SQL Server 20/20 ([report](reports/e2e-2026-12-23_015349-sqlserver.md)), server 15/15 ([report](reports/e2e-2026-12-23_020058-server.md)). One run by hand in the browser: slow `payments`, seen in `orders` | ✅ |
| 22 | Phase 3: a fault under extra traffic (k6), with limits set in the app | design §15 with measurements, and [scaling decisions](scaling-decisions.md) for later; k6 as a child process of the agent, behind a port; traffic around the fault in the runner; limit per environment with a version and audit (migration 3), page **Traffic limits**; form, live view and report; request flow 5.18, scenarios §17, walkthrough §15, review 26; high-effort code review and end-to-end tests, [CR49–CR52](review/README.md#code-review-findings-on-the-extra-traffic-cr49cr52) fixed; e2e: SQL Server 21/21 ([report](reports/e2e-2026-12-23_135457-sqlserver.md)), server 21/21 ([report](reports/e2e-2026-12-23_141134-server.md)), cluster 23/23 ([report](reports/e2e-2026-12-23_144706-cluster.md)). After the SQL Server run only the traffic code changed (CR51, CR52), so there only scenario 20 was run again | ✅ |
| 23 | Phase 3: how much traffic a service can take, and a guide for testers | design §15.9; pattern `steps` without a fault, result `Measured`; the search in the runner; form, live steps and report; sample experiment; [tester guide](tester-guide.md) with pictures taken by a script, and the rule to update it with every feature; request flow 5.19, scenarios §18, walkthrough §16, review 27; high-effort code review, [CR53–CR56](review/README.md#code-review-findings-on-the-traffic-limit-cr53cr56) fixed; the main steps of the guide followed in the app as engineer and administrator; new rule: smoke runs per pull request, full suites at the end of a phase; e2e: SQL Server 22/22 ([report](reports/e2e-2026-12-23_171341-sqlserver.md)), server 24/24 ([report](reports/e2e-2026-12-23_172402-server.md)), cluster: C01, C09, C23 and C24, 4/4 ([report](reports/e2e-2026-12-23_180019-cluster.md)) | ✅ |
| 24 | Phase 3, last item: the watchdog | design §13, approved before building; an end time on every fault that would stay; `chaosctl watchdog` and its container, without server address, token or database; a test that no new fault can forget its end time; request flow 5.20, scenarios §19, walkthrough §17, review 28; tester guide, and its new steps followed in the app; high-effort code review, [CR57](review/README.md#code-review-findings-on-the-watchdog-cr57) fixed; **the three full suites at the end of the phase**: SQL Server 23/23 ([report](reports/e2e-2026-12-23_190717-sqlserver.md)), server 26/26 ([report](reports/e2e-2026-12-23_191835-server.md)), cluster 24/24 ([report](reports/e2e-2026-12-23_200250-cluster.md)) | ✅ |
| 25 | Phase 2: teams that own services, and approvals | design §7.1; teams, members and owners in the database (migration 4); a run on another team's service waits, without a lock and out of sight of the agents; rules and owners checked again at the last approval and when an agent takes the run; the command line refuses owned services; pages **Approvals** and **Teams**; request flow 5.21, scenarios §20, walkthrough §18, review 29; tester guide, and its new steps followed in the app; high-effort code review, [CR58–CR59](review/README.md#code-review-findings-on-teams-and-approvals-cr58cr59) fixed; e2e smoke: server S01, S04, S15 ([report](reports/e2e-2026-12-23_210331-server.md)) and the new S27, S28 ([report](reports/e2e-2026-12-23_205119-server.md)), SQL Server 00, 02, 04, 14 ([report](reports/e2e-2026-12-23_211251-sqlserver.md)). In their first run S27 and S28 failed, because the second experiment they used, a slow `notifications`, really breaks the shop; with another one both passed. After S27 and S28 only the run page changed, so S15 ran again | ✅ |
| 26 | Phase 2: time windows | design §7.2; opening hours per environment in the settings file, with a time zone; the whole run must fit, recovery included; checked at the start, at the last approval, when an agent takes the run, by the agent and by the command line; never for a rollback or a dry run; hours shown in the editor and on the dashboard; scenarios §21, walkthrough §19, review 30; tester guide, and its new steps followed in the app; high-effort code review, [CR60–CR62](review/README.md#code-review-findings-on-the-time-windows-cr60cr62) fixed; e2e smoke: server 4/4 ([report](reports/e2e-2026-12-23_213947-server.md)), command line 6/6 ([report](reports/e2e-2026-12-23_214946-sqlserver.md)), cluster 2/2 ([report](reports/e2e-2026-12-23_215323-cluster.md)) | ✅ |
| 27 | Phase 2: messages in Microsoft Teams | design §21.1; five messages: approval needed, needs attention, weakness found, everything stopped, forgotten fault removed; the server looks at what is stored, so a message survives a restart and comes once also with several servers (migration 5); the watchdog sends its own; the address is a secret, only in an environment variable; a port of its own, so another service can be added; `chaosctl notify test`; scenarios §22, walkthrough §20, review 31; tester guide, and its new steps followed; high-effort code review, [CR63–CR64](review/README.md#code-review-findings-on-the-messages-cr63cr64) fixed; e2e smoke: server 4/4 ([report](reports/e2e-2026-12-23_221811-server.md)) and S26 ([report](reports/e2e-2026-12-23_220801-server.md)), SQL Server 5/5 ([report](reports/e2e-2026-12-23_222639-sqlserver.md)). S26 ran before the two fixes, which it doesn't use; the cluster suite was not touched | ✅ |
| 28 | Phase 2: the tool in a Kubernetes cluster | design §23.1; one Helm chart for the web app, the server and two agents; database and secrets stay outside; rights only in the listed namespaces, no root, TLS at the Ingress, network rules; a change of the settings restarts the pods; the agent undoes its fault before an update; `deploy/README.md`, followed as written on the local cluster; request flow 5.23, scenarios §23, walkthrough §21, review 32; tester guide; high-effort code review, [CR65–CR68](review/README.md#code-review-findings-on-the-deployment-cr65cr68) fixed; eight chart tests and eight e2e scenarios (D01–D08); end of Phase 2, so the three full suites: command line 24/24 ([report](reports/e2e-2026-12-24_002352-sqlserver.md)), server 30/30 ([report](reports/e2e-2026-12-24_003546-server.md)), cluster 31/32 ([report](reports/e2e-2026-12-23_234204-cluster.md)). C04 was 0.1 requests per second above its limit while other tests ran on the same computer; alone it passed without a change ([report](reports/e2e-2026-12-24_001946-cluster.md)) | ✅ |
| 29 | Phase 4: find old results, and see who did what | design §21.2; pages **Results** and **Audit log** for everyone who is signed in; the filter in the address, 50 rows at a time, a file for Excel; `GET /api/audit` and more filters for `GET /api/runs`; an index for the results (migration 6); every line of the log names its experiment; request flow, scenarios §24, walkthrough §22, review 33; tester guide, and its new steps followed in the app; high-effort code review, [CR69–CR73](review/README.md#code-review-findings-on-the-results-and-the-audit-log-cr69cr73) fixed; e2e smoke: server S01, S04, S31 and 12 of 13 browser tests of S15 ([report](reports/e2e-2026-12-24_015140-server.md)). The new browser test looked for the field "Result" and also found the search area "Results"; the test was corrected and passed on the same installation, together with the test it builds on. SQL Server 4/4 ([report](reports/e2e-2026-12-24_020547-sqlserver.md)); the cluster suite was not touched | ✅ |
| 30 | Phase 4: safety rules in the app | design §7.3; page **Safety rules** for administrators: longest run, share and number of targets, faults, opening hours, per environment; never looser than the settings file, and of both the stricter one counts; read at every save, start, last approval and claim, and by `chaosctl run` on the same database; an active run keeps its rules; old and new value in the audit log (migration 7); the editor shows the limits that count now; request flow 5.12, scenarios §25, walkthrough §23, review 34; tester guide, and its new steps followed in the app, also at phone width; high-effort code review, [CR74–CR77](review/README.md#code-review-findings-on-the-safety-rules-cr74cr77) fixed; e2e smoke: server S01, S04, S15 and the new S32 4/4 ([report](reports/e2e-2026-12-24_024021-server.md)), SQL Server 4/4 ([report](reports/e2e-2026-12-24_025213-sqlserver.md)), cluster 2/2 ([report](reports/e2e-2026-12-24_025657-cluster.md)) | ✅ |
| 31 | Phase 4: schedules and random experiments | design §18; page **Schedules**: saved experiments start by themselves on chosen days, at a time or at a random moment, one or one of several; one start for each planned time, with several servers and after a crash (migration 8); the same checks as a start by hand, no way around an approval; what did not start is on the page, in the audit log and in a message; messages **Starts soon** and **Did not start**; an experiment in a schedule can't be archived; request flow 5.10, scenarios §26, walkthrough §24, review 35; tester guide, and its new steps followed in the app, also at phone width; high-effort code review, [CR78–CR80](review/README.md#code-review-findings-on-the-schedules-cr78cr80) fixed; e2e smoke: server S01, S04 and S15 passed, the new S33 failed because the test aborted a run without a body ([report](reports/e2e-2026-12-24_032346-server.md)), test fixed and only S33 rerun, passed ([report](reports/e2e-2026-12-24_034427-server.md)); SQL Server 4/4 ([report](reports/e2e-2026-12-24_035208-sqlserver.md)); Helm chart D01 and D02 2/2, because the server starts one more background job ([report](reports/e2e-2026-12-24_035906-cluster.md)) | ✅ |
| 32 | Phase 4: one server for several clusters, and the end of Phase 4 | design §23; a further cluster gets only agents (`agent.serverUrl` in the Helm chart 0.2.0); they reach the server through https, by a way that is closed until it is opened (`ingress.agents.enabled`); an environment names its cluster (`kubernetes.clusterId`), checked by the agent, the server and the client, also for `chaosctl run` and `cleanup`; request flow 5.24, scenarios §27, walkthrough §25, review 36, [deploy/README.md](../deploy/README.md#one-more-cluster); tester guide, and its new part followed in the app; high-effort code review and e2e, [CR81–CR82](review/README.md#code-review-findings-on-several-clusters-cr81cr82) fixed; e2e with two local clusters, D09–D11: in the first run the test compared pod names wrongly (its report was not kept), the second showed CR81 and a gateway that the test didn't wait for ([report](reports/e2e-2026-12-24_043759-cluster.md)), the third passed ([report](reports/e2e-2026-12-24_045453-cluster.md)); the three full suites for the end of the phase, all green in the first run: SQL Server 24/24 ([report](reports/e2e-2026-12-24_065002-sqlserver.md)), server 33/33 ([report](reports/e2e-2026-12-24_055200-server.md)), cluster 35/35 ([report](reports/e2e-2026-12-24_050713-cluster.md)) | ✅ |
| 33 | Phase 5: pipelines such as Jenkins, and the end of Phase 5 | design §17; `chaosctl run NAME --server` starts a saved experiment, shows it live and turns its result into an exit code, JUnit and JSON; `chaosctl abort` for a build that was stopped; accounts with the role `pipeline` and a token that can only start, watch and end its own runs (migration 9 for the link to the build); no waiting for approvals, and nothing that an outsider changed last; a [stage to copy](../examples/jenkins/Jenkinsfile), the one without a server is `Jenkinsfile.local`; request flows 5.8 and 5.9, scenarios §28, walkthrough §26, review 37; tester guide, and its new steps followed in the app, also at phone width; high-effort code review and the suites, [CR83–CR84](review/README.md#code-review-findings-on-the-pipelines-cr83cr84) fixed; the new S34–S36 passed in their first run ([report](reports/e2e-2026-12-24_072555-server.md)); the three full suites for the end of the phase: server 35/36 ([report](reports/e2e-2026-12-24_073529-server.md)), S15 found the deadlock CR84, which was fixed, and S15 and the six scenarios that list runs rerun, 7/7 ([report](reports/e2e-2026-12-24_084100-server.md)); command line on SQL Server 23/24 ([report](reports/e2e-2026-12-24_085829-sqlserver.md)): scenario 14 started while Prometheus, which scenario 13 had stopped, had no fresh measurements yet, so 13 now waits for them, and both rerun twice, 2/2 ([report](reports/e2e-2026-12-24_091122-sqlserver.md), [report](reports/e2e-2026-12-24_091214-sqlserver.md)); cluster 35/35 ([report](reports/e2e-2026-12-24_091413-cluster.md)). A run in a real Jenkins followed later (42) | ✅ |
| 34 | Phase 1: the last missing proofs | unit tests for a repeated idempotency key: the first run ended, goes on, crashed, or can't be cleaned up; a suite for a cluster with several nodes (`E2E_SUITE=nodes`), which makes a kind cluster of three nodes and throws it away: K24 (DaemonSet) and K32 (a node fails during the run) passed in their first run, and again after a change to the report ([report](reports/e2e-2026-12-24_101925-nodes.md)); no change in the program; smoke of the command line suite, because its helpers changed, 4/4 ([report](reports/e2e-2026-12-24_102446-sqlserver.md)) | ✅ |
| 35 | Phase 1 follow-up 7: notice a deploy or a deleted target during a run | design §16; every fault on Kubernetes pods compares the target with how it was, at every tick: a deploy ends the run as `Inconclusive`, a deleted target as `Error`, scaling and evictions are listed in the report and on the page of the run; rollback in a namespace that is being deleted; request flow 5.25, scenarios K30, K44–K49, CF32, CF33, walkthrough §27, review 38; tester guide, and its new part followed in the app, also at phone width; high-effort code review, [CR85–CR86](review/README.md#code-review-findings-on-the-changes-during-a-run-cr85cr86) fixed; e2e: the new N03–N05 passed in their first run, and the whole suite again after the fix of CR85, 5/5 ([report](reports/e2e-2026-12-24_111810-nodes.md)); cluster C01, C09, C13 and the new C25, C26 5/5 ([report](reports/e2e-2026-12-24_111213-cluster.md)); smoke of the command line, with 19, 5/5 ([report](reports/e2e-2026-12-24_105612-sqlserver.md)), and of the server, S01, S04, S15, 3/3 ([report](reports/e2e-2026-12-24_105831-server.md)) | ✅ |
| 36 | Phase 1 follow-up 2: the pod kill respects disruption budgets | design §8.1; pods are evicted instead of deleted, a protected pod is no target, a refusal by Kubernetes ends the run as `Skipped` or, after the first kill, `Inconclusive`; the reason of a skipped run lists why each target can't be hit; fewer rights for the agent (evict, not delete) in the manifest and in the Helm chart 0.3.0; request flow 5.5, scenarios K31, K37, K50–K52, walkthrough §3.11, review 10; tester guide, and its new part followed in the app, also at phone width; high-effort code review, [CR87–CR88](review/README.md#code-review-findings-on-the-disruption-budgets-cr87cr88) fixed; e2e: nodes N01–N07 7/7 ([report](reports/e2e-2026-12-24_114043-nodes.md)), and N06, N07 again after the fix of CR88 ([report](reports/e2e-2026-12-24_121316-nodes.md)); smoke of the command line, with 08, 5/5 ([report](reports/e2e-2026-12-24_114853-sqlserver.md)), of the server, S01, S04, 2/2 ([report](reports/e2e-2026-12-24_115101-server.md)), and of the cluster, C01, C09, 2/2 ([report](reports/e2e-2026-12-24_115512-cluster.md)); Helm chart: D02 passed, D01 asked kubectl the wrong question about the new right ([report](reports/e2e-2026-12-24_120114-cluster.md)) and passed after the test was corrected ([report](reports/e2e-2026-12-24_121031-cluster.md)) | ✅ |
| 37 | Phase 1 follow-up 6: four more faults on a connection | design §8.2, with what each fault does to a caller, measured; `toxiproxy.timeout`, `reset-peer`, `bandwidth` and `slicer` next to `latency`, as entries of one table; the watchdog looks at each platform once; names in the app, four example experiments; scenarios §5.2, walkthrough §28, review 08; tester guide, and its new part followed in the app, also at phone width: all four faults ended as it says; high-effort code review, [CR89](review/README.md#code-review-findings-on-the-disturbed-connections-cr89) fixed; e2e on the command line: 00, 02, 04, 14 passed, 22 and the new 24–27 failed because 22 stopped a container before it cut the connections, which made its second run unhealthy and left the container to the scenarios after it ([report](reports/e2e-2026-12-24_123914-sqlserver.md)); after the order in the test was changed only these five ran again, 5/5 ([report](reports/e2e-2026-12-24_125454-sqlserver.md)); smoke of the server, S01, S04, S15, 3/3 ([report](reports/e2e-2026-12-24_130202-server.md)); CR89 changed a comment and a unit test, so nothing ran again for it | ✅ |
| 38 | Phase 1 follow-up 4: remove old runs, and `runs` page by page | design §33 with the rule for what may go, measured with 20,000 runs; `chaosctl prune` and pages in `runs`; the storage port, its three providers and five new conformance tests; an audit line, and a page that says when a run may have been removed; request flow 5.26, scenarios R12, R12a, S11–S17, walkthrough §6.1, reviews 12 and 17; tester guide, and its new parts followed in the app, also at phone width; high-effort code review, [CR90–CR94](review/README.md#code-review-findings-on-the-old-runs-cr90cr94) fixed; e2e on the command line: 00, 02, 04, 14, 15 and the new 28, 6/6 ([report](reports/e2e-2026-12-24_133722-sqlserver.md)), then 15 and 28 again after the fixes ([report](reports/e2e-2026-12-24_135407-sqlserver.md)), 28 after a message was reworded ([report](reports/e2e-2026-12-24_140549-sqlserver.md)), and 28 after the fix of CR94 ([report](reports/e2e-2026-12-24_141553-sqlserver.md)); server: S01, S04, S31 passed, S15 and the new S37 failed ([report](reports/e2e-2026-12-24_134053-server.md)): unit tests on the same computer made the demo services too slow for S15, and S37 started two runs on one service at once; both passed when they ran again, S37 after its correction and with the fixes ([report](reports/e2e-2026-12-24_135431-server.md)), and S37 once more after the fix of CR94 ([report](reports/e2e-2026-12-24_141614-server.md)); Helm chart: D01, which now also runs the command in the cluster ([report](reports/e2e-2026-12-24_141300-cluster.md)) | ✅ |
| 39 | Phase 1 follow-up 5: an administrator sets up the tables | design §33: who creates the tables, and what a migration may do; `chaosctl storage setup`, and `--print-sql` for administrators who run the SQL themselves; an optional script per storage provider; an error that says what to do; the whole storage contract with a login of four rights; request flow 5.27, scenarios S18–S23 and CD16, walkthrough §6.2, reviews 12, 16, 17, 22 and 32; the steps in [deploy/README.md](../deploy/README.md#install); nothing changes for testers, so the tester guide stays; high-effort code review, [CR95–CR96](review/README.md#code-review-findings-on-the-set-up-of-the-tables-cr95cr96) fixed; e2e on the command line: 00, 02, 04, 14 and the new 29, 5/5 ([report](reports/e2e-2026-12-24_143353-sqlserver.md)); server: S01, S04, 2/2 ([report](reports/e2e-2026-12-24_143750-server.md)); Helm chart, now with the limited login: D01, D02 passed, the new D12 failed ([report](reports/e2e-2026-12-24_144546-cluster.md)): the server did the right thing, but the test took away a version in a way that gives another error of SQL Server; after the correction of the test 1/1 ([report](reports/e2e-2026-12-24_145746-cluster.md)). The fixes of the review came after the first two runs; they only concern the printed SQL, which D01 runs. The full unit tests found a test of the storage contract that compared the clock of the database with the one of the computer; it now asks the storage. On the slower computer of the CI, a test of the approvals failed in the new suite: it gave the database 90 ms, now 900 ms, and two similar tests got more time too. Only tests changed, so only the storage tests ran again | ✅ |
| 40 | A summary for each main folder, for people who want to get to know the code | one `README.md` each in `cmd`, `deploy`, `docs`, `examples`, `internal`, `scripts`, `test` and `web`: what everything in it is for, how to trace a real case through it, what to check in a review; a [reading order](../README.md#learn-the-code-folder-by-folder) in the README; both document checkers cover them; a rule in `CLAUDE.md`. No code of the tool changed, so no e2e suite is needed | ✅ |
| 41 | Phase 1 follow-up 8: the basic pod scenarios as a test, on Docker Desktop's Kubernetes | new suite `E2E_SUITE=pods`: nine cases of the catalogue that were only run by hand, as P01–P05; it takes the cluster of Docker Desktop or a kind cluster, and refuses any that isn't on this computer; [design §32.7](design.md#327-kubernetes-on-kind), scenarios, reviews 10 and 16. On kind 5/5 ([report](reports/e2e-2026-12-24_154918-pods.md)). In the first try P05 failed because of a wrong question to `kubectl` in the test. Only tests and documents changed, so no other suite ran. On Docker Desktop, after Kubernetes was turned on: 5/5 ([report](reports/e2e-2026-12-24_165511-pods.md)) | ✅ |
| 42 | The pipeline stage in a real Jenkins | [examples/jenkins/local](../examples/jenkins/local): Jenkins in Docker with the committed Jenkinsfile, image and 64 plugins pinned, downloaded with your approval; new suite `E2E_SUITE=jenkins`, J01–J05. The stage needed no change. **Found:** Jenkins ends `chaosctl` 5 seconds after a stop, so the last block of the stage is needed for every stopped build, not only for rare cases; its comment and three documents said otherwise. By hand: a restart of Jenkins costs a build 10 minutes, then it is unstable. The first run was 1 of 4, because of three mistakes in the test; after they were fixed 5/5, and again after CR97 ([report](reports/e2e-2026-12-24_174115-jenkins.md)). The steps in the README tried, except for a build with an account of your app. Code review: [CR97](review/README.md#code-review-findings-on-the-local-jenkins-cr97) fixed. The program itself didn't change, so no other suite ran | ✅ |
| 43 | A guide for the DevOps team, with diagrams | [devops-guide.md](devops-guide.md): Kubernetes or Compose, what runs where, the images, connections, rights, who does what in which order. **Found:** the installation guide didn't say how to install Chaos Mesh, and its default settings expect Docker on the nodes and open a dashboard on every node; [added](../deploy/README.md#chaos-mesh), with its opt-in for namespaces. Tried on the local cluster: Chaos Mesh with exactly these settings (3 controllers, no dashboard), and one network delay with `chaosctl run`: `Passed`, nothing left. The first try ended with `Error`, because Prometheus wasn't reachable from the computer. The pods of our chart fit the security level `restricted` (checked by the API server, without a warning). Only documents changed, so no suite ran | ✅ |
| 44 | Can real services be added in the app, with their URL? | Designed, nothing built: [§22.1](design.md#221-services-added-in-the-app), with what stays outside of the app, two steps, special cases and three questions. It [waits for your decision](#waiting-for-your-decision). Checked against the code, not only against the documents | ✅ Design · ⏳ building it |
| 45 | Make the repository public, and nobody pushes to `main` | The history had email addresses in 10 commits, so the public repository starts with one commit of the same files. The earlier one, with 28 pull requests, stays private as `chaos-service-private`; numbers of pull requests up to 28 in this log mean that one. Rule on `main`: only through a pull request, no force push, no deletion, no exception. A direct and a forced push were tried, and GitHub refused both. Since the same day a merge also needs the CI jobs `docs`, `go` and `web` to be green. No password, token or key in any commit | ✅ |
| 46 | A licence, so that others may use the code | [MIT](../LICENSE), with a section in the [README](../README.md#licence). Until now people could read the public code, but had no clear right to use it. The licences of the linked Go modules (Apache 2.0, BSD, MIT, ISC) and of the web app's packages allow it. Only documents changed, so no suite ran | ✅ |
