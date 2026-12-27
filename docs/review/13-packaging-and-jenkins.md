# 13 · Packaging and Jenkins

🟨 Integration · [`Dockerfile`](../../Dockerfile) (Docker multi-stage) · [`examples/jenkins/Jenkinsfile.local`](../../examples/jenkins/Jenkinsfile.local) (declarative pipeline) · [back to the guide](README.md)

## Role

How chaosctl reaches a service pipeline:

- **Dockerfile**: builds a static chaosctl binary and ships it in a small Alpine image that runs as non-root. Alpine and not distroless, because a Jenkins agent container needs a shell. The server and the agent run from the same image ([22](22-server-packaging.md)).
- **Jenkinsfile.local**: a **template** chaos stage for a team without a server. The normal way is the [Jenkinsfile](../../examples/jenkins/Jenkinsfile) that uses the server: [37](37-pipelines.md).

The image is built and used daily by the server example. The pipeline's script has run in it as an agent-like pod on kind.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [Dockerfile](../../Dockerfile) | Build stage `golang:1.27-alpine`, `CGO_ENABLED=0`, version stamped with `-ldflags`; runtime `alpine:3.22` as user 65532 |
| 2 | [Jenkinsfile.local](../../examples/jenkins/Jenkinsfile.local), its first lines | The exit code → build result table |
| 3 | The same file, `environment` | Config and state dir in the **workspace**; the idempotency key is `JOB:BUILD:experiment` |
| 4 | `stage('Chaos…')` | `validate`, then `run` with the staging kubeconfig credential, `--junit`, `--report` |
| 5 | `post` | `aborted` → `cleanup --idempotency-key --force`; `always` → JUnit and archive the JSON |

## How it works

```mermaid
sequenceDiagram
    participant J as Jenkins (service X pipeline)
    participant P as agent pod: chaosctl image
    participant K as staging cluster
    participant M as Prometheus
    J->>P: stage "Chaos" (timeout 15 min)
    P->>P: chaosctl validate chaos/experiments/x.yaml
    P->>K: chaosctl run … --kube-context staging --idempotency-key JOB:BUILD:x
    P->>M: steady-state queries
    P-->>J: exit code
    alt 0
        J->>J: SUCCESS
    else 1
        J->>J: FAILURE: service did not tolerate the fault
    else 4
        J->>J: FAILURE: fault may still be active, page on-call
    else 2 / 3
        J->>J: UNSTABLE: no verdict
    end
    Note over J,P: if the build is aborted: Jenkins sends SIGTERM → chaosctl rolls back.<br/>post { aborted } runs cleanup with the same key in case the pod died hard
    J->>J: junit reports/chaos.xml, archive reports/chaos.json
```

| Exit | Build result | Why |
|---|---|---|
| 0 | SUCCESS | Tolerated |
| 1 | **FAILURE** | A real resilience problem; block the release |
| 2, 3 | UNSTABLE | No verdict; don't block a release on a flaky metric or a policy skip |
| 4 | **FAILURE** + page | A fault may still be active in staging |

## Review checklist

- [ ] Is "exit 2/3 → UNSTABLE" right, or should exit 3 (tool error) fail the build so tool problems get fixed?
- [ ] The 15-minute stage timeout must exceed `duration + recovery.within` + about 1 minute, for every experiment.
- [ ] The agent pod needs network access to the staging API server and to Prometheus, and the kubeconfig credential `staging-kubeconfig`.
- [ ] The image tag is `registry.internal/chaos/chaosctl:latest`, a placeholder. Pin a version in real pipelines.

## Open points


> **Fixed on 2026-12-11.** Every point below is fixed. How, and the test that proves it: [Open points and fixes](README.md#open-points-and-fixes).

1. **Never built or run.** *Severity: high, before real use.* **Suggestion:** build the image locally (`docker build --build-arg VERSION=0.1.0 -t chaosctl .`) and run `chaosctl plugins` in it. Then run the stage once on a pilot service.
2. **The state dir is in the workspace.** If the agent pod is killed **and** the workspace is ephemeral, the rollback record is lost along with it. A pod kill needs no undo, so this is safe for Phase 1's only Kubernetes fault. It isn't safe for future faults with a real undo. Use a persistent workspace, or wait for Phase 2's database.
3. **The lock is per workspace** (see [04 open point 3](04-safety.md#open-points)): two pipelines on different agents can hit the same service at once.

## Tests that prove it

| Proof | What it covers |
|---|---|
| Agent-like pod on kind ([design §32.7](../design.md#327-kubernetes-on-kind)) | The image, the pipeline's script, least-privilege RBAC, shared SQL Server storage → Passed |
| e2e S01–S37 ([22](22-server-packaging.md)) | The same image as server and agent |
| Still missing | A real Jenkins with this variant. The one with the server runs in one: [37](37-pipelines.md#tests-that-prove-it) |

## Decision

**Keep both.** The Dockerfile is mandatory if chaos runs from CI or through the server. Use `Jenkinsfile.local` only without a server.
