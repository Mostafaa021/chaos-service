# Working on chaos-service

Rules for anyone, human or Claude, working in this repo. They were set during Phase 1 and apply to every later phase. The live status of every item is in [docs/progress.md](docs/progress.md).

## Shipping gate

Never commit, push or open a pull request, or offer to, until **all of these** pass:
1. A code review of the whole change, with every finding fixed (or decided and recorded as an open point).
2. A **smoke run of the end-to-end suites the change touches** (decided 2026-12-23), all green. Suites that the change can't affect don't run. For each touched suite run:
   - the scenarios that are new or changed, and those that use the changed code;
   - its smoke scenarios, which prove that the basics still work:

   | Suite | Run it when the change touches | Smoke scenarios |
   |---|---|---|
   | CLI on SQL Server storage (`E2E_STORAGE=sqlserver`) | the CLI, the runner, a fault, storage, the demo mesh | `TestMesh/(00\|02\|04\|14)` |
   | Server (`E2E_SUITE=server`) | the server, the agent, the watchdog, the runner, storage, the web app | `TestServer/(S01\|S04)`, and S15 for the web app |
   | Cluster (`E2E_SUITE=cluster`), on the local kind cluster with the mesh stopped | Kubernetes, Chaos Mesh, the runner, the agent | `TestCluster/(C01\|C09)` |
   | Several nodes (`E2E_SUITE=nodes`) | the pod kill, or how pods and changes at them are found and checked | `TestNodes` |
   | One cluster, basic cases (`E2E_SUITE=pods`) | the pod kill, how the cluster is chosen, `cleanup`, `rbac.yaml` | `TestPods` |
   | A real Jenkins (`E2E_SUITE=jenkins`) | `examples/jenkins`, `chaosctl run --server` or `abort`, exit codes, JUnit | `TestJenkins` |
   | The same suite as Cluster, for the Helm chart | `deploy/helm`, an image, how the server or the agent starts and stops | `TestDeployment/(D01\|D02)`, and D09 for several clusters |
3. **At the end of a phase: the three full suites**, all scenarios green. The phase isn't done, and its last pull request isn't offered, before that.

**When only one suite or test fails, don't run everything again** (decided 2026-12-22). Fix it, then rerun only the tests related to the fix: the scenarios that failed, any other scenario that uses the changed code, and the unit tests of the changed package. What already passed stays valid. How to run single scenarios: [review 16](docs/review/16-e2e-suite.md#run-only-some-scenarios).

Any other code change after the suites ran makes the gates stale: rerun the scenarios it can affect, and don't ask to ship before they pass. Record in the work log what was rerun and why. Even when all pass, ask before committing. Unit tests alone are not enough.

## Definition of done for every step

Each step delivers all of these, not only code. The table in [docs/progress.md](docs/progress.md#definition-of-done-for-every-step) is the authoritative version.

- **Design:** a section in `docs/design.md` with Mermaid diagrams, and a request flow in `docs/request-flows.md` for every new entry point or actor.
- **Code:** behind a port (see Architecture rules).
- **Unit tests:** fakes for every adapter, covering failures and edge cases. Each test name says what it proves.
- **E2E:**
  - a scenario in `test/e2e`, run on SQL Server storage. File storage no longer needs an e2e run (decided 2026-12-22); its unit and conformance tests stay in `go test ./...`;
  - a dated report in `docs/reports/` (the suite writes it);
  - after each scenario: no fault left, every container running, error rate back to baseline.
- **Scenario catalogue:** a row in `docs/scenarios.md` with the case, what happens, the result and exit code, and the proof.
- **Metrics:** the PromQL behind each check, and how to run it by hand (`docs/prometheus.md`, `chaosctl query`).
- **Readable docs:**
  - a section in `docs/code-walkthrough.md` with a diagram and links to exact lines;
  - a `docs/review/NN-*.md` file with reading order, a tests table, open points and a keep/defer/drop decision;
  - an entry in `docs/components.md`.
- **Detailed code review:** high effort, line by line. Every finding is fixed with a test, gets an ID (CR-style; don't reuse the scenario catalogue's IDs) and is recorded in `docs/review/README.md`.
- **Checks:**
  - `go test ./...`, with `CHAOSCTL_TEST_SQLSERVER_DSN` set so the SQL Server suite runs; `go vet ./...`; `go vet -tags e2e ./test/...`; `gofmt -l .`;
  - for the web app: `npm --prefix web run lint`, `npm --prefix web test`, `npm --prefix web run build` (`npm --prefix web ci` once);
  - `python scripts/check-docs.py`: links, anchors and table columns;
  - `npm --prefix scripts/mermaid-check ci && node scripts/mermaid-check/check.mjs`: every Mermaid diagram parses;
  - when code moves, line links in the docs (`file.go#L123`) must be updated: the link checker only proves the file exists.
- **Tester guide:** [docs/tester-guide.md](docs/tester-guide.md) describes the tool as it is after this change, in plain words for people who only use the web app, with a line under "What's new". Follow its steps in the running app before offering to commit ([rule](#keep-the-documents-up-to-date)).
- **README:** `README.md` still tells a newcomer the truth: phases, faults, tools, setup, architecture ([rule](#keep-the-documents-up-to-date)).
- **Checklist:** update `docs/progress.md`:
  - status marks: ✅ done, 🔄 in progress, ⏳ pending (waiting on a decision, an approval or an earlier step), ⬜ not started;
  - add the request's task list to its work log.

## Keep the documents up to date

**Every change updates the documents it touches, in the same change** (decided 2026-12-23). A change is not finished while a document still describes the old behaviour. This holds for code, configuration, tests, setup steps and decisions, and also for small changes outside a phase step.

| When this changes | Update |
|---|---|
| Anything a user or a newcomer can notice: a feature, a fault, a command, a setup step, a port, a tool or its version, the status of a phase | [README.md](README.md) |
| Anything a tester sees or does in the app: a page, a field, a fault, a result, a limit | [docs/tester-guide.md](docs/tester-guide.md), with a line under "What's new" |
| Status of any item, or a finished request | [docs/progress.md](docs/progress.md) |
| How something works, or why | [docs/design.md](docs/design.md); for a new or changed request also [docs/request-flows.md](docs/request-flows.md) |
| A case, its result or its proof | [docs/scenarios.md](docs/scenarios.md) |
| A component, its stack, or whether it is mandatory | [docs/components.md](docs/components.md) |
| The Helm chart, or a setting, variable, port or right that a pod needs | the chart, [deploy/README.md](deploy/README.md), the [DevOps guide](docs/devops-guide.md) with its diagrams, and the values for the local cluster (`examples/kubernetes/deploy`) |
| Code that a document explains or links to by line | [docs/code-walkthrough.md](docs/code-walkthrough.md) and the matching file in `docs/review/` |
| A folder is added, removed, or gets another purpose | the `README.md` of its main folder (`cmd`, `deploy`, `docs`, `examples`, `internal`, `scripts`, `test`, `web`). One for each main folder, none in the folders below (decided 2026-12-24) |
| A metric or a query | [docs/prometheus.md](docs/prometheus.md) |
| A shortcut taken on purpose | [docs/scaling-decisions.md](docs/scaling-decisions.md) |

- **Diagrams count too.** When a planned part is built, remove its dashed "planned" style everywhere: search all documents for its name.
- **Search for the old text**, not only the file you have in mind: the same fact is often in several documents.
- **The tester guide is updated after every feature** (decided 2026-12-23), so that testers can follow it and stay up to date. A feature is not finished, and not offered for commit, while the guide describes the old behaviour.
- **README.md is for someone who knows none of the tools.** Keep its order (why, what, phases, how it works, architecture, tools, setup, reference), explain a new tool in one plain sentence, separate what exists from what is planned, and put details in `docs/`.
- Try every command you write down, or say that it wasn't tried.
- Finish with the two document checks below.

## Architecture rules

- Persistence goes only through the `storage.Store` port (`internal/storage`).
  - SQL Server is the shared provider for now. Any SQL, NoSQL or graph provider must be pluggable later without touching the core.
  - New providers register by name and must pass the conformance suite (`internal/storage/storagetest`).
  - Never import a provider from a core package.
  - The lock takeover policy stays in `internal/safety`, never in a provider.
- Faults are plugins behind `internal/plugins`. The runner never imports an adapter.
- A fault that would stay by itself carries an end time (`plugins.Expirer`), so that the watchdog can remove it. A test in `internal/wiring` names the faults that end by themselves.
- The server's rules live in `internal/control`, without HTTP or SQL. Its store is `storage.ControlStore`, optional for a provider, with its own conformance suite (`storagetest.RunControl`). Every write of an agent carries its fencing token. Never edit a released migration: add the next one. It only adds things, as one batch: an administrator may run it before the update, while the old version works.

## Demo mesh

- Keep the 10-service mesh polyglot: Go, .NET, Java, Node.js (more stacks may follow).
- The 10 services also run in the local cluster (`examples/kubernetes/mesh`). Change both setups together: a test compares them.
- Every stack implements one contract, `examples/mesh/CONTRACT.md`: the same metric names, labels and buckets, no keep-alive, and exit on SIGTERM. The e2e suite asserts every cross-stack call pair and a container fault per stack.
- Toxiproxy needs `LOG_LEVEL: error` and `tcp_syn_retries: 1`, or the harness itself causes failures.

## Local setup

- **SQL Server for tests.** Copy `examples/storage/sqlserver/.env.example` to `.env`, set a strong password, then run `docker compose -f examples/storage/sqlserver/docker-compose.yml up -d --wait`. The `.env` is git-ignored: never commit it or print the password. The SQL Server Developer EULA was accepted for local dev and test containers only.
- **Run the e2e suite.**
  - File storage (optional): `go test -tags e2e -timeout 60m -count=1 -v ./test/e2e/`.
  - SQL Server: add `E2E_STORAGE=sqlserver` and `CHAOSCTL_SQLSERVER_DSN`. It needs k6 on the computer: scenario 21 sends traffic from there.
  - Chaos server: add `E2E_SUITE=server` (about 45 minutes). It starts its own web app, server, two agents, watchdog and a throwaway database; no DSN needed. Stop the watchdog of your own setup first (also for the SQL Server suite). S15 runs the browser tests of `web/e2e`: run `npm --prefix web ci` first.
  - Kubernetes cluster: add `E2E_SUITE=cluster` (about an hour with `TestDeployment`, which installs the Helm chart in the namespace `chaos-e2e`; it needs `helm` and `kind`). D09 to D11 make a second kind cluster, `chaos-e2e-2`, with a kubeconfig of its own, and delete it afterwards. They need two public images in Docker: `prom/prometheus:v3.5.0` and `nginxinc/nginx-unprivileged:stable-alpine`. It needs the kind cluster `kind-chaos` with Chaos Mesh and the four images `chaos-mesh/svc-*` loaded, and the mesh stopped ([review 25](docs/review/25-mesh-on-kind.md)). It starts the 10 services in the cluster by itself. It only uses that context, whatever the current one is.
  - Several nodes: add `E2E_SUITE=nodes` (about 6 minutes). It makes a kind cluster of three nodes, `chaos-e2e-nodes`, with a kubeconfig of its own, and deletes it afterwards. It takes the Kubernetes image of `kind-chaos`, which may be stopped but must exist, and `prom/prometheus:v3.5.0`.
  - One cluster, basic cases: add `E2E_SUITE=pods` (about 3 minutes). It uses the Kubernetes of Docker Desktop, or the cluster in `E2E_KUBE_CONTEXT` (`kind-chaos`), and refuses every cluster that isn't on this computer. It works in two namespaces of its own, `chaos-e2e-pods` and `chaos-e2e-pods-metrics`, and deletes them afterwards.
  - A real Jenkins: add `E2E_SUITE=jenkins` (about 6 minutes, with the mesh). It starts the app as the server suite does, and the Jenkins of `examples/jenkins/local` with the committed `Jenkinsfile`. Its first run downloads the Jenkins image (159 MB) and 64 plugins (53 MB), all pinned. Stop the watchdog of your own setup first.
  - Run them one after another: they share the mesh, or the computer.
  - `E2E_KEEP=1` keeps the mesh up; `E2E_SKIP_UP=1` reuses a running mesh.
- **Kubernetes scenarios.** Use Docker Desktop's built-in Kubernetes (context `docker-desktop`): kubeadm mode for a single node, kind mode for several nodes. K24 (DaemonSet) and K32 (node failure) need several; `E2E_SUITE=nodes` runs both, on a cluster that it makes itself. The basic cases run with `E2E_SUITE=pods`. Or use the standalone `kind` CLI ([design §32.7](docs/design.md#327-kubernetes-on-kind)). Don't run a cluster and the mesh e2e suite at the same time: sharing the CPU caused flaky e2e failures.
- Docker commands and anything long-running (the e2e suite takes about 10 minutes per provider) run in the background.

## Git

- Branch from `main`; never commit to `main` directly. GitHub refuses a direct or forced push to it, for everybody (since 2026-12-27).
- GitHub merges a pull request only when the CI jobs `docs`, `go` and `web` are green. The rule knows them by name: whoever renames, adds or removes a job changes the rule on `main` too, or every pull request waits forever.
- This repository is public: no email address, password, token or name of a real cluster in a commit. Commit with the hidden address of GitHub (`…@users.noreply.github.com`). Never push a branch of the earlier, private repository here: its commits have email addresses.
- Commit messages end with the co-author line for the assistant that helped.
- CI (`.github/workflows/ci.yml`) runs the build, vet, gofmt, unit tests with a real SQL Server, the web app's lint, tests, build and image, and the doc checks. The e2e suite stays local: it needs the 17-container mesh and about 50 minutes for the SQL Server and server suites.
