# Chaos Service — Actors, Entry Points & Request Flows

> Companion to [design.md](design.md). `§n` references point to sections there.
> It describes the whole target. **Built today:** `chaosctl run` in local mode (§5.9), and the server with its agents, used through the web app or over HTTP (§5.1, §5.3–§5.7, §5.10–§5.13, §5.14, §5.17–§5.21). Each other section says which phase it waits for.
>
> This document answers three questions: **who uses the service**, **where do requests come in**, and **what exactly happens after a request is made**.

## Contents
1. [Who uses it](#1-who-uses-it)
2. [Entry points](#2-entry-points)
3. [Identity & permissions](#3-identity--permissions)
4. [What every API request goes through](#4-what-every-api-request-goes-through)
5. [Request flows](#5-request-flows)
   - [5.1 Log in & open the dashboard](#51-log-in--open-the-dashboard)
   - [5.2 Opt in a service](#52-opt-in-a-service)
   - [5.3 Create or edit an experiment (with dry run)](#53-create-or-edit-an-experiment)
   - [5.4 Start a run ("Run now")](#54-start-a-run)
   - [5.5 Run execution inside the cluster](#55-run-execution-inside-the-cluster)
   - [5.6 Watch a run live](#56-watch-a-run-live)
   - [5.7 Abort a run](#57-abort-a-run)
   - [5.8 Jenkins pipeline run](#58-jenkins-pipeline-run)
   - [5.9 CLI: server mode vs local mode](#59-cli-server-mode-vs-local-mode)
   - [5.10 A run that starts by itself](#510-a-run-that-starts-by-itself)
   - [5.11 Kill switch](#511-kill-switch)
   - [5.12 Change the safety rules](#512-change-the-safety-rules)
   - [5.13 Handle "Needs manual intervention"](#513-handle-needs-manual-intervention)
   - [5.14 Agent protocol](#514-agent-protocol)
   - [5.15 Deploy pipeline checks the target lock](#515-deploy-pipeline-checks-the-target-lock)
   - [5.16 Reports, export & audit (read-only)](#516-reports-export--audit)
   - [5.17 A Chaos Mesh fault](#517-a-chaos-mesh-fault)
   - [5.18 A fault under extra traffic](#518-a-fault-under-extra-traffic)
   - [5.19 How much traffic a service can take](#519-how-much-traffic-a-service-can-take)
   - [5.20 Nobody is left to undo a fault](#520-nobody-is-left-to-undo-a-fault)
   - [5.21 A run on the service of another team](#521-a-run-on-the-service-of-another-team)
   - [5.22 A message to people](#522-a-message-to-people)
   - [5.23 An update of the tool during a run](#523-an-update-of-the-tool-during-a-run)
   - [5.24 An agent in another cluster](#524-an-agent-in-another-cluster)
   - [5.25 A deploy during a run](#525-a-deploy-during-a-run)
   - [5.26 Old runs are removed](#526-old-runs-are-removed)
   - [5.27 An administrator sets up the tables](#527-an-administrator-sets-up-the-tables)
6. [Request → side-effects cheat sheet](#6-request--side-effects-cheat-sheet)
7. [Where state lives](#7-where-state-lives)

---

## 1. Who uses it

```mermaid
flowchart LR
  subgraph People["People (users)"]
    DEV["Service engineer"]
    OWN["Service owner / tech lead"]
    PERF["QA / performance engineer"]
    ONC["On-call engineer"]
    ADM["Platform / SRE admin"]
    VIEW["Viewer (manager, other teams)"]
  end

  subgraph Clients["Clients"]
    UI["Angular app (browser)"]
    CLI["chaosctl CLI"]
    JK["Jenkins pipeline"]
    DP["Deploy pipelines (optional)"]
  end

  subgraph Svc["Chaos service"]
    API["Server: API, accounts, queue"]
    AG["Agents (per environment)"]
    SCH["Scheduler"]
    WD["Watchdog (next to the agents)"]
  end

  subgraph Down["Downstream systems"]
    K8S["Kubernetes API"]
    DOCK["Docker hosts"]
    TOX["Toxiproxy"]
    PROM["Prometheus"]
    CM["Chaos Mesh"]
    K6["k6, a process of the agent"]
    TEAMS["MS Teams"]
    IDP["Company login (AD / LDAP / OIDC)"]
  end

  DEV & OWN & PERF & ONC & ADM & VIEW --> UI
  DEV & PERF --> CLI
  UI --> API
  JK -- "runs it in a pod" --> CLI
  CLI -- "--server, with a token" --> API
  DP -.-> API
  CLI -- "local mode" --> K8S & DOCK & TOX & PROM
  SCH --> API
  AG -- "outbound only" --> API
  API -.-> IDP
  AG --> K8S & DOCK & TOX & PROM
  AG -- "objects in the Kubernetes API" --> CM
  AG --> K6
  API & WD --> TEAMS
  WD --> DOCK & TOX
  TEAMS -- messages --> ONC & OWN
  classDef planned stroke-dasharray:5 5
  class DP,IDP planned
```

### 1.1 Users (people)

| Actor | Who they are | What they do with the service | Role (§3) | Usual entry point |
|---|---|---|---|---|
| **Service engineer** | Developer on a team that owns microservices | Writes experiments for their services, runs them, reads reports, fixes weaknesses found | `engineer` | UI, CLI |
| **Service owner** | Engineers of the team that owns a service | Opts the service in, **approves runs that other teams start on it**, gets a message for it in the team's channel; later also default thresholds | `engineer` + member of the team | UI |
| **QA / performance engineer** | Runs load, soak and capacity tests | Load-only experiments, capacity mode, compares runs | `engineer` | UI, CLI, Jenkins |
| **On-call engineer** | Whoever is on call for the team or platform | Gets the message **Needs attention**, retries rollback or confirms a manual fix | `engineer` (own team) or `admin` | Message in Microsoft Teams → UI |
| **Platform / SRE admin** | Team that runs the chaos service | Environments, clusters and outer limits (settings file); accounts, traffic limits, safety rules, kill switch reset, resolves anything (app) | `admin` | UI |
| **Viewer** | Managers, other teams, auditors | Read dashboards, reports and audit log | `viewer` | UI |

### 1.2 Clients (software that calls the service)

> **Built today:** everything but the read-only token for deploy pipelines.

| Client | Runs where | Authenticates with | Calls | Used by |
|---|---|---|---|---|
| **Angular UI** | User's browser, served by its own web container, which forwards `/api` | Session cookie from the app's own accounts (§3) | `/api/*`, SSE | All people |
| **chaosctl CLI** | Engineer laptop or Jenkins pod | With `--server`: the token of a pipeline account, in `CHAOS_TOKEN`. Else nothing | With `--server`: seven calls of `/api/*` (§3.2). Else none: it is the runner itself (§5.9) | Jenkins; engineers without a server |
| **Jenkins pipeline** | Jenkins agent pod, runs the `chaosctl` image | The token of its account, kept as the Jenkins credential `chaos-token` | Only through `chaosctl run --server` and `chaosctl abort` (§5.8) | CI |
| **Scheduler** | Inside every server; the database lets one of them start each run | Nothing: it acts in the name of the person who saved the schedule | Starts runs through the same admission code | Schedules, random experiments |
| **Agent** | Next to the targets, one or more per environment | Agent token, one per environment | `/agent/*` only | — |
| **Deploy pipelines** *(optional, §31)* | Jenkins / ArgoCD | Read-only service token | `GET /api/locks` | CI/CD |

### 1.3 Downstream systems (the service is the client)

> **Built today:** Kubernetes, Docker, Toxiproxy, Chaos Mesh, k6 and Prometheus, all called by the agent (or by `chaosctl run`), never by the server. The watchdog calls Docker and Toxiproxy only. Teams and the company login are later phases.

| System | Called by | Why | If it is down |
|---|---|---|---|
| Kubernetes API | Agent | Resolve targets, kill pods, create and delete Chaos Mesh objects; scale (planned) | Pre-check `Error` / rollback retries (§11) |
| Docker hosts | Agent, Watchdog | Stop / pause containers (non-k8s targets) | Same as above |
| Toxiproxy | Agent, Watchdog | Add / remove latency and outage toxics | Same as above |
| Chaos Mesh | Agent | Network, DNS and stress faults | Creating is refused → `Error`, nothing injected. During rollback → `NeedsManualIntervention`, and a retry once it is back |
| k6 | Agent (as its own process) | Send extra traffic | `Error` before injection (§15) |
| Prometheus | Agent | Steady-state checks, abort rules | Pre-check `Error` / mid-run abort (§9) |
| Microsoft Teams (optional) | Server, watchdog | Messages when somebody has to act ([§5.22](#522-a-message-to-people)) | Logged and tried again for an hour; never blocks a run or a rollback |
| Company login | UI / reverse proxy | Who is the user, which groups | Nobody can log in; running experiments are unaffected |

### 1.4 Use cases per actor

```mermaid
flowchart LR
  VIEW(["Viewer"])
  ENG(["Engineer: service engineer,<br/>owner, QA, on-call"])
  ADM(["Admin"])
  OWN(["Service owner"])
  JK(["Jenkins"])
  SCH(["Scheduler"])

  UC4["Watch a run live"]
  UC6["Read report / export YAML"]
  UC10["Press the kill switch"]
  UC1["Create / edit experiment"]
  UC2["Dry run"]
  UC3["Start run"]
  UC5["Abort run"]
  UC9["Retry rollback"]
  UC11["Reset kill switch"]
  UC14["Manage accounts"]
  UC15["Approve or decline a run<br/>on the own service"]
  UC16["Teams, members, owners"]
  UC7["Opt in service in the app,<br/>set thresholds"]
  UC8["Plan experiments"]
  UC12["Traffic limits, safety rules"]
  UC13["Read audit log"]

  VIEW --> UC4 & UC6 & UC10 & UC13
  ENG -- "all of Viewer, and" --> UC1 & UC2 & UC3 & UC5 & UC8 & UC9
  ADM -- "all of Engineer, and" --> UC11 & UC12 & UC14 & UC16
  OWN --> UC15
  SCH --> UC3
  JK --> UC3 & UC4 & UC5
  OWN -.-> UC7
  classDef planned stroke-dasharray:5 5
  class UC7 planned
```

> **Anyone logged in can press the kill switch** (stopping chaos must never be blocked by permissions). Only an admin can reset it.

---

## 2. Entry points

Everything but the web app ships as one image, `chaosctl`, with one subcommand per process. The web app has its own image, nginx with the app's files. Every way into the system is listed here — there is no other.

```mermaid
flowchart TB
  subgraph Inbound["Inbound HTTP — localhost, or the Ingress of a cluster"]
    E1["/ — Angular app (web container)"]
    E2["/api/* — REST API"]
    E3["/api/runs/{id}/events — SSE stream"]
    E4["/agent/* — agent protocol"]
    E5["/healthz, /readyz — probes"]
  end

  subgraph Timers["Internal timers (no inbound request)"]
    T1["Scheduler tick every 10s — runs that are due"]
    T2["Reaper tick every 5s — expired leases, runs that waited too long"]
    T3["Agent self-abort — 40s without the server"]
    T4["Watchdog loop every 15s — faults past their end time"]
  end

  subgraph Local["Local process (no server)"]
    L1["chaosctl run --local file.yaml"]
    L2["chaosctl prune --older-than 90d"]
  end

  WEB["web container (nginx)"] --- E1
  WEB -->|"forwards /api"| E2
  SERVE["chaosctl serve"] --- E2 & E3 & E4 & E5 & T1 & T2
  AGENT["chaosctl agent"] --- T3
  WATCH["chaosctl watchdog"] --- T4
  RUN["chaosctl run"] --- L1
  PRUNE["chaosctl prune"] --- L2
```

Dashed = not built yet.

| # | Entry point | Protocol | Caller | Auth | Process | Phase |
|---|---|---|---|---|---|---|
| E1 | `/` | HTTP(S) | Browser | None for the files; the app signs in through E2 | web container | 2 ✅ |
| E2 | `/api/*` | HTTP(S) + JSON | The web app, scripts, `chaosctl --server` | Session cookie of a person, or the token of a pipeline | `serve` | 2 ✅ |
| E3 | `/api/runs/{id}/events` | Server-Sent Events | Same as E2 | Same as E2 | `serve` | 2 ✅ |
| E4 | `/agent/*` | HTTP(S) + JSON, asked every 2 s | Agents | Agent token, scoped to one environment | `serve` | 2 ✅ |
| E5 | `/healthz`, `/readyz` | HTTP | Docker, later Kubernetes | None | `serve` | 2 ✅ |
| T1 | Scheduler tick, every 10 s | Timer | — | The person who saved the schedule; must still be allowed to start | `serve` | 4 ✅ |
| T2 | Reaper tick | Timer | — | System | `serve` | 2 ✅ |
| T3 | Self-abort timer | Timer | — | Local | `agent` | 2 ✅ |
| T4 | Watchdog loop | Timer | — | Docker socket, Toxiproxy's address | `watchdog` | 3 ✅ |
| T5 | `/healthz` of the watchdog | HTTP, inside its container | Docker | None | `watchdog` | 3 ✅ |
| L1 | `chaosctl run --local` | CLI → targets directly | Engineer, Jenkins | User's kubeconfig, Docker access | `run` | 1 ✅ |
| L2 | `chaosctl prune` | CLI → storage directly | Administrator | The address of the database, as in the server's container; or access to the state dir | `prune` | 1 ✅ |
| L3 | `chaosctl storage setup` | CLI → storage directly | Database administrator | A login that may create tables; none with `--print-sql` | `storage setup` | 1 ✅ |

The server has no `/metrics` of its own yet ([review 22](review/22-server-packaging.md#open-points)). It accepts plain `http` only on localhost.

Design rule: **all inbound traffic is internal-only**, and agents only make **outbound** calls — nothing calls into a target cluster from outside.

---

## 3. Identity & permissions

> **Phase 2 as built:** accounts in the app (no company login yet), roles `viewer`, `engineer` and `admin`, and one agent token per environment. An engineer may write and abort every experiment in the configured environments, and start it on every service without an owner or of the own team. A service of another team needs that team's approval ([5.21](#521-a-run-on-the-service-of-another-team)). Pipelines such as Jenkins have a role of their own. The login of the company and the read-only deploy token are later steps.

### 3.1 Roles and identities

| Identity | How it is proven | Scope |
|---|---|---|
| `viewer` | Company login, any employee group allowed | Read everything except secrets |
| `engineer` | Company login + member of a team group | Write experiments, runs and schedules **for their own team's services** |
| `admin` | Company login + platform admin group | Everything, all teams |
| `pipeline` | Bearer token, one for each account, 90 days or a year ([design §17.1](design.md#171-the-account-of-a-pipeline)) | Start saved experiments on services without an owner or of its own team, watch them, abort the runs it started. It can't sign in |
| `system:scheduler` | Internal: no account can have a name with a colon | Only a name in the audit log, for a planned run that did not start. A run that starts belongs to the person who saved the schedule |
| Agent token | Bearer token per cluster (k8s Secret) | `/agent/*` for **its own cluster only** |
| Deploy-pipeline token | Bearer token, read-only | `GET /api/locks` |

### 3.2 Permission matrix

| Action | viewer | engineer (own team) | admin | pipeline | scheduler | agent |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| Read runs, their events and reports, the list of experiments | ✅ | ✅ | ✅ | ✅ | — | — |
| Read the rest: one experiment, plugins, environments, dashboard | ✅ | ✅ | ✅ | — | — | — |
| Create / edit experiment, dry run | — | ✅ | ✅ | — | — | — |
| Start run | — | ✅ | ✅ | ✅ | ✅ | — |
| Start run on another team's service | — | after its approval | after its approval | — | — | — |
| Approve or decline a run of someone else | — | ✅ (own service) | ✅ | — | — | — |
| Teams, members, owners of services | — | — | ✅ | — | — | — |
| Accounts, passwords, tokens of pipelines | — | — | ✅ | — | — | — |
| Abort run | — | ✅ | ✅ | ✅ (own runs) | — | — |
| Opt in service, thresholds *(not built)* | — | ✅ (owners) | ✅ | — | — | — |
| Create, change, switch, delete a schedule | — | ✅ | ✅ | — | — | — |
| Retry rollback / resolve | — | ✅ (owners, on-call) | ✅ | — | — | — |
| **Activate** kill switch | ✅ | ✅ | ✅ | — | — | — |
| Reset kill switch | — | — | ✅ | — | — | — |
| Traffic limit and safety rules of an environment | — | — | ✅ | — | — | — |
| Outer limits, addresses, clusters: in `chaosctl.yaml` only | — | — | — | — | — | — |
| Audit log | ✅ | ✅ | ✅ | — | — | — |
| Claim / heartbeat / report | — | — | — | — | — | ✅ |

### 3.3 Authentication & authorization decision

> **As built:** a person has a session cookie, a pipeline a bearer token, and neither works in place of the other. The role decides who may call what; the team decides only whether a run needs an approval and who may give it. A changing request must also come from the server's own address ([design §26](design.md#26-auth--security)).

```mermaid
flowchart TD
  A[Request arrives] --> SS{"Changes something, and comes<br/>from another site?"}
  SS -- yes --> R403[403 Forbidden]
  SS -- no --> B{Path?}
  B -- "/agent/*" --> AT{Known agent token?}
  AT -- no --> R401[401 Unauthorized]
  AT -- yes --> AC["The token names the environment:<br/>the agent sees only its runs"]
  AC --> LE{"Writes to a run:<br/>is the fencing token current?"}
  LE -- no --> R409[409 STALE_LEASE]
  LE -- yes --> OK[Handler]

  B -- "/api/*" --> H{"Cookie of a person, or token of a pipeline:<br/>known, not expired, account not disabled?"}
  H -- no --> R401
  H -- yes --> P{"Role high enough, or a call<br/>that is open for pipelines? See 3.2"}
  P -- no --> R403
  P -- yes --> T{"An approval: does the caller<br/>belong to the team, or is an admin?"}
  T -- no --> R403
  T -- "yes, or no approval" --> OK
  OK --> AU[Audit entry for every change a person makes]
```

---

## 4. What every API request goes through

> **As built:** request ID and log → body limit → same-site check → session or token → role → handler → audit row. Only sign-in is rate limited. The Ingress exists in a cluster only ([§5.23](#523-an-update-of-the-tool-during-a-run)); on one machine the web container is the entrance. Messages are not part of a request: the server sends them by itself ([§5.22](#522-a-message-to-people)). The audit row is written right after the change, not in the same transaction.

```mermaid
flowchart LR
  C[Client] --> ING["Ingress<br/>TLS ends here"]
  ING --> WEB["web (nginx)<br/>forwards /api"]
  WEB --> MW1["Request ID<br/>body limit"]
  MW1 --> SS["Same-site check"]
  SS --> MW2["Session or token → role (§3)<br/>sign-in: rate limit"]
  MW2 --> HND["Handler<br/>decode + validate<br/>plugins check the fault params"]
  HND --> TX[("Change in the DB")]
  TX --> AU[("Audit row")]
  AU --> RES["Response JSON<br/>+ log line"]
```

**Errors** use one format (`application/problem+json`) so the UI, CLI and Jenkins can all handle them the same way:

```json
{
  "title": "Conflict",
  "status": 409,
  "code": "TARGET_BUSY",
  "detail": "target mesh/docker//… is locked by run r20261222… (until 14:05:00)",
  "requestId": "c1f9…"
}
```

An experiment with mistakes also has `problems`, a list with every one of them.

| Status | When | Client should |
|---|---|---|
| 200 / 201 | Success / created | — |
| 202 | Accepted, work happens asynchronously (abort, kill switch) | Watch status |
| 400 | Malformed JSON / YAML | Fix request |
| 401 | Not logged in / bad token | Log in |
| 403 | Not allowed (role, environment, fault, not opted in) | Ask owner / admin |
| 404 | Unknown resource | — |
| 409 | Conflict: stale version (edit), target busy, idempotency key used for something else, stale fencing token | Reload / retry later |
| 413 | The request is too large | Send less |
| 422 | Valid JSON but rejected by rules: a mistake in the experiment, a guardrail | Change experiment |
| 423 | Kill switch active | Wait for admin reset |
| 429 | Too many failed sign-ins | Wait a minute |
| 503 | DB unavailable / shutting down | Retry with backoff |

---

## 5. Request flows

Each flow shows: the sequence, **what is written / changed**, and **what the caller gets back** in each case.

### 5.1 Log in & open the dashboard

The browser only talks to the web container (nginx). It serves the app and forwards every `/api` call to the server unchanged, so the diagrams below leave it out. `/agent` is not forwarded. After signing in the app returns to the page the person asked for.

```mermaid
sequenceDiagram
  autonumber
  actor U as User
  participant B as Browser (web app)
  participant API
  participant DB

  U->>B: name and password
  B->>API: POST /api/login
  API->>DB: count the attempt, check the password hash
  alt wrong name or password, or account disabled
    API-->>B: 401 BAD_LOGIN
  else 5 failed attempts within a minute
    API-->>B: 429 TOO_MANY_ATTEMPTS
  else ok
    API->>DB: new session (only the token's hash), audit row
    API-->>B: session cookie, valid 12 h
  end
  B->>API: GET /api/me
  API-->>B: name, role
  par dashboard data
    B->>API: GET /api/runs?state=unfinished
    B->>API: GET /api/runs?limit=20
    B->>API: GET /api/killswitch
  end
  API->>DB: read
  API-->>B: active runs, recent results, kill switch state
```

- An admin creates the accounts; the first one comes from `chaosctl user add NAME --role admin` on the server.
- Signing out or being disabled never affects a **running experiment**: it lives on the server.
- Company login (AD / OIDC) can replace the password step later.

### 5.2 Opt in a service

A service can only be targeted after its owner opts it in. Without this, every run is rejected (§7).

> **As built:** the opt-in lives at the target only: a label on the namespace or container (`chaos.company/enabled=true`), or the proxy list in `chaosctl.yaml`. The page, `/api/targets` and the second lock in the database below are **not built**, and have no phase yet.

```mermaid
sequenceDiagram
  autonumber
  actor O as Service owner
  participant UI
  participant API
  participant DB
  participant AG as Agent (target cluster)

  O->>UI: Targets → Add service
  UI->>API: GET /api/environments
  API-->>UI: staging, perf (+ namespaces seen by agents)
  O->>UI: pick env, namespace, selector, owners, Teams channel, default thresholds
  UI->>API: POST /api/targets
  API->>API: check caller is owner of team (or admin)
  API->>DB: insert TARGET (opted_in = true) + audit
  API-->>UI: 201 target
  Note over AG: Namespace must also carry label<br/>chaos.company/enabled=true<br/>(set by platform via GitOps — agent RBAC)
  AG->>API: next heartbeat reports labelled namespaces
  API->>DB: mark target "reachable" or "namespace not enabled"
  UI-->>O: Target shows ✅ ready or ⚠️ namespace not enabled
```

Two locks must both be open before anything can be hit: the **opt-in row** (owner's decision, in the DB) and the **namespace label** (platform's decision, in the cluster). Either one alone is not enough.

### 5.3 Create or edit an experiment

```mermaid
sequenceDiagram
  autonumber
  actor E as Engineer
  participant C as Web app or script
  participant S as Server
  participant DB
  participant AG as Agent
  participant X as Targets + Prometheus

  C->>S: GET /api/plugins, /api/environments, /api/check-templates
  S-->>C: faults and their parameters, guardrails, ready-made checks
  E->>C: fill in target, fault, blast radius, thresholds
  C->>S: POST /api/experiments/dry-run (JSON or YAML)
  alt mistakes, or over a guardrail
    S-->>C: 422 with every mistake, or 403
  else ok
    S->>DB: queue a run of kind dryrun (no target lock)
    S-->>C: 202 + run ID
    AG->>S: claim
    AG->>X: resolve targets, run each query once
    AG->>S: events and report
    C->>S: GET /api/runs/{id}/events, /report
    S-->>C: targets that would be hit, spared ones with the reason, current values
  end
  E->>C: Save
  C->>S: POST /api/experiments, or PUT /api/experiments/{id} with the version
  alt someone saved first
    S-->>C: 409 → reload and merge
  else ok
    S->>DB: a new version that never changes + audit
    S-->>C: 201 / 200
  end
```

- Saving **never** affects a running run: runs are pinned to a version (§5).
- Dry run **never injects** anything; it only reads the targets and Prometheus. It needs a connected agent, because only the agent can see the targets.
- On the command line: `chaosctl validate file.yaml` checks the file, and `chaosctl run file.yaml --dry-run` shows the targets. Neither saves anything on the server.

### 5.4 Start a run

```mermaid
sequenceDiagram
  autonumber
  actor E as Engineer
  participant S as Server
  participant ADM as Admission (§7)
  participant DB

  E->>S: POST /api/runs {experimentId, version?}<br/>Idempotency-Key: abc
  S->>DB: key used before?
  alt yes
    S-->>E: 200 the first run
  else no
    S->>ADM: kill switch, environment, fault, guardrails
    alt refused
      S-->>E: 403 / 422 / 423 problem+json
    else admitted
      S->>DB: lock the target, unless a team must approve first (5.21)
      alt another run has it
        S-->>E: 409 TARGET_BUSY
      else
        S->>DB: queue the run (checks the kill switch and the key again)
        S-->>E: 201 run (Pending) + queue position on GET
      end
    end
  end
```

| Result | HTTP | Code | Run? | Lock? |
|---|---|---|---|---|
| Admitted | `201` | — | ✅ `Pending` | ✅ |
| Same idempotency key | `200` | — | the first run | — |
| Same key, but for another experiment or version | `409` | `CONFLICT` | which run used the key | — |
| Kill switch on | `423` | `KILL_SWITCH_ACTIVE` | — | — |
| Environment or fault not allowed | `403` | `ENV_NOT_ALLOWED`, `FAULT_NOT_ALLOWED` | — | — |
| Invalid, or over a guardrail | `422` | `INVALID_PARAMS`, `GUARDRAIL_EXCEEDED` | — | — |
| Target used by another run | `409` | `TARGET_BUSY` | — | — |
| It would not end inside the [time window](design.md#72-time-windows) of the environment | `409` | `OUTSIDE_WINDOW` | when it can start | — |
| Experiment archived | `409` | `CONFLICT` | — | — |
| A service of another team | `201` | — | ✅ `WaitingApproval` ([5.21](#521-a-run-on-the-service-of-another-team)) | — |

A target that isn't opted in passes here, because the server can't see targets. The agent finds out, and the run ends `Rejected`. A refused start doesn't use up its key. **After `201` the run belongs to the server**: closing the browser doesn't stop it. A run that waits over 30 minutes is cancelled. The time window is checked again when an agent takes the run.

A **dry run** (`POST /api/experiments/dry-run`) goes the same way as a run of kind `dryrun`. It takes no lock and doesn't wait for running experiments.

### 5.5 Run execution inside the cluster

> The full target flow. As built there is no copy of the record in the cluster, messages come from the server and not from the agent ([§5.22](#522-a-message-to-people)), and an agent asks for work every 2 s for its environment instead of a long poll per cluster; §5.14 has the calls the agent really makes.

What happens after `201`, until the final status. The happy path is shown; every `alt` branch is a failure case from §6–§16.

```mermaid
sequenceDiagram
  autonumber
  participant AG as Agent (staging)
  participant API
  participant DB
  participant K8S as Kubernetes / Docker / Toxiproxy / Chaos Mesh
  participant K6 as k6, started by the agent
  participant PROM as Prometheus
  participant T as Teams (later)

  AG->>API: POST /agent/claim, every 2s (its token names the environment)
  API->>DB: atomic claim → owner=AG, token 9, lease 60s
  API->>API: admission and target lock again
  alt rules changed while queued
    API->>DB: run = Rejected, lock released
  end
  API-->>AG: run 413 + experiment + fencing token 9
  AG->>AG: admission with its own config
  AG->>API: event PreCheck (token 9)
  AG->>PROM: query steady-state metrics
  alt unhealthy already / metrics missing
    AG->>API: Skipped or Error (nothing injected)
  end
  AG->>K8S: resolve targets, snapshot state, disruption budgets (§8)
  alt none can be hit (not ready, protected)
    AG->>API: Skipped (nothing injected)
  end
  opt extra traffic (§5.18)
    AG->>K6: start
    K6-->>AG: rate reached
    AG->>PROM: still healthy with this traffic?
  end
  AG->>API: event Injecting
  loop each target
    AG->>API: save rollback record (intent)
    AG->>K8S: inject the fault (tagged with the run ID)
    AG->>API: save rollback record (applied)
  end
  alt partial injection
    AG->>K8S: roll back applied ones → Error
  else a disruption budget refuses a pod (§8.1)
    AG->>API: Skipped, or Inconclusive if a pod was killed before
  end
  AG->>API: event Observing
  AG--)T: "Run 413 injecting: 2 of 4 pods, 5m"
  loop every 5s until duration ends
    AG->>K8S: was the target deployed, deleted or scaled? (§5.25)
    AG->>K8S: is the fault still in place?
    AG->>PROM: steady-state + abort queries
    AG->>API: samples as events (token 9)
  end
  Note over AG,API: every 10s, all through the run: heartbeat (token 9)<br/>answer: continue, or abort (user, kill switch)
  AG->>API: event RollingBack
  AG->>K8S: rollback (reverse order, idempotent) + sweep by run ID
  AG->>API: event Verifying
  AG->>PROM: steady state back within recovery.within?
  opt extra traffic
    AG->>K6: stop
  end
  AG->>API: final = Passed / Failed / Inconclusive + report
  API->>DB: finish run, release TARGET_LOCK, store report
  API--)T: "Run 413 Passed — p99 1.2s, error rate 0.4%, recovered in 38s"
```

State changes the client sees on the SSE stream: `Pending → Claimed → PreCheck → Injecting → Observing → RollingBack → Verifying → Passed`. The full state machine is in §6.

### 5.6 Watch a run live

```mermaid
sequenceDiagram
  autonumber
  participant C as Browser
  participant S as Any server replica
  participant DB

  C->>S: GET /api/runs/{id}/events
  S-->>C: event: run, id 1..n (everything so far)
  S-->>C: event: status (the run as it is now)
  loop until the run is done
    S->>DB: new events or a new status?
    S-->>C: event: run (id n+1…), event: status
    S-->>C: comment ping every 15s (keeps proxies open)
  end
  S-->>C: event: end
  Note over C,S: connection lost (laptop sleep, proxy timeout)
  C->>S: reconnect with Last-Event-ID: 57
  S-->>C: events 58… then live again
```

- Events are stored and numbered per run, so any replica can serve any stream, with no gap and no duplicate.
- The session is checked again every 30 s: signing out or disabling the account ends the stream.
- Watching is read-only; disconnecting never affects the run.

### 5.7 Abort a run

```mermaid
sequenceDiagram
  autonumber
  actor E as Engineer
  participant S as Server
  participant DB
  participant AG as Agent running it

  E->>S: POST /api/runs/{id}/abort {reason?}
  alt already done
    S-->>E: 202, nothing changes
  else waiting
    S->>DB: Cancelled, lock released
    S-->>E: 202 Cancelled
  else active
    S->>DB: abort requested (who, why)
    S-->>E: 202
    AG->>S: next heartbeat (≤ 10s)
    S-->>AG: abort + reason
    AG->>AG: stop observing → roll back → verify
    AG->>S: Inconclusive "aborted by E: reason"
  end
```

- Calling it twice is fine; the first reason stays.
- If the agent can't be reached, it rolls back by itself after 40 s. If it is dead, another agent takes over after its lease.

### 5.8 Jenkins pipeline run

The build starts an experiment that is saved in the app, shows it live and waits for its result ([design §17](design.md#17-jenkins-integration), [Jenkinsfile](../examples/jenkins/Jenkinsfile)). The server owns the run: if the build dies, the run ends as planned.

```mermaid
sequenceDiagram
  autonumber
  participant J as Jenkins stage
  participant CLI as chaosctl (in Jenkins pod)
  participant API
  participant AG as Agent

  J->>CLI: chaosctl run NAME --server URL<br/>--idempotency-key job:build:stage --junit chaos.xml
  CLI->>API: GET /api/experiments: which one has this name?
  CLI->>API: POST /api/runs {experimentId, seed, buildUrl}<br/>(token, Idempotency-Key)
  opt 5xx, 429 or no answer
    CLI->>API: again, at most 3 times: the key prevents a second run
  end
  alt refused by a rule
    API-->>CLI: 403 / 409 / 422 / 423 with the reason
    CLI-->>J: exit 2, JUnit "skipped" with the reason
  else 401, or no answer at all
    CLI-->>J: exit 3
  else 201, or 200 if this key has a run already
    API-->>CLI: the run
    CLI->>API: GET /api/runs/{id}/events (SSE)
    Note over API,AG: the run goes as in 5.5
    loop until the run ended
      API-->>CLI: events, shown in the log of the build
      Note over CLI,API: connection lost: again from Last-Event-ID,<br/>exit 3 after 5 minutes without the server
    end
    CLI->>API: GET /api/runs/{id} and /report
    CLI->>CLI: write chaos.xml and chaos.json
    CLI-->>J: exit code of the run
  end
  opt the build is stopped
    J->>CLI: SIGTERM
    CLI->>API: POST /api/runs/{id}/abort
    API-->>CLI: events until the fault is undone
    CLI-->>J: exit 2
    J->>CLI: post aborted: chaosctl abort --idempotency-key …<br/>(waits for the end: Jenkins gives the first one<br/>only a few seconds)
  end
```

| Final status | `chaosctl` exit | Jenkins result in the sample |
|---|---|---|
| Passed / Measured | 0 | SUCCESS, the only one that goes on to production |
| Failed | 1 | FAILURE (resilience problem found) |
| Inconclusive / Skipped / Rejected / Cancelled | 2 | UNSTABLE |
| Error, wrong token, server not reachable | 3 | UNSTABLE |
| NeedsManualIntervention | 4 | FAILURE. The message **Needs attention** is out already |
| Any: Jenkins was restarted and lost `chaosctl` | none (Jenkins says -1) | UNSTABLE. The run ends as planned |

`chaosctl abort` waits until the run is over. It exits 0 if nothing is active any more or if the key has no run, and 4 if a fault may still be active.

### 5.9 CLI: server mode vs local mode

```mermaid
flowchart TD
  A["chaosctl run"] --> B{"--server?"}
  B -- "yes: name of a saved experiment" --> S1["POST /api/runs, as in 5.4 and 5.8"]
  S1 --> S2["The run executes on the agent (5.5),<br/>the CLI only watches"]
  S2 --> S3["The CLI may die: the run goes on"]

  B -- "no: a file, local mode" --> L1["Load kubeconfig of the user"]
  L1 --> L2{"Context in allowed list?<br/>never prod"}
  L2 -- no --> LX["Refuse: context not allowed"]
  L2 -- yes --> L3["Same runner code runs in-process:<br/>precheck → inject → observe → rollback"]
  L3 --> L4["Ctrl+C or SIGTERM → rollback before exit"]
  L4 --> L5["Record in the store, and the run ID on what was injected,<br/>so 'chaosctl cleanup' can undo a crashed CLI"]
```

| | Server mode (`--server`) | Local mode |
|---|---|---|
| Who executes | An agent next to the target | The CLI process itself |
| What it needs | The address of the app and a token | `chaosctl.yaml`, access to the target, the shared database |
| Survives laptop / pod dying | ✅ | ❌ — use `chaosctl cleanup` (record, then sweep by run ID) |
| Admission, locks, kill switch | ✅ | The same admission rules. Locks are shared with SQL Server storage. A kill switch on the same storage refuses new runs, but doesn't stop one in progress |
| History | Runs, events and reports in the database | `chaosctl runs` and `report` from the store, JUnit file |

### 5.10 A run that starts by itself

An engineer saves a schedule, and a server starts the run when nobody is there ([design §18](design.md#18-schedules-and-random-experiments)).

```mermaid
sequenceDiagram
  autonumber
  actor E as Engineer
  participant API as Server
  participant DB as Database
  participant S as Any server
  participant T as Teams

  E->>API: POST /api/schedules {name, on, plan}
  API->>DB: experiments, owners, rules
  alt it could not start as planned
    API-->>E: 403 / 409 / 422 with the reason
  else
    API->>DB: store it with its next time, audit
    API-->>E: 201, with the next time (a time span for a surprise)
  end
  Note over S,T: 10 minutes before
  S--)T: "Starts soon: …"
  loop every 10 s
    S->>DB: schedules
    opt one is due
      S->>DB: claim this start for 1 minute
      alt another server has it
        DB-->>S: no
      else
        DB-->>S: yours
        S->>S: late? last run ended? person still allowed? pick one
        S->>DB: start, as in 5.4, with the key schedule:id:time
        alt started
          S->>DB: run and next time on the schedule
        else refused
          S->>DB: reason and next time on the schedule, audit
          S--)T: "Did not start: …"
        end
      end
    end
  end
```

| Case | What happens |
|---|---|
| The server dies after the start, before it could write it down | After a minute another one finds the run by its key. It starts nothing |
| The database can't be reached at that moment | Nothing is decided. The next try comes a minute later, for 10 minutes |
| Someone saves the schedule while it starts | The run goes on. The new next time stays |
| `POST /api/experiments/{id}/archive` for an experiment of a schedule | 409 `IN_USE`, with the name of the schedule |

### 5.11 Kill switch

The diagram and the edge cases are in [design §14](design.md#14-kill-switch).

| Request | Who | Result |
|---|---|---|
| `POST /api/killswitch {reason}` | anyone signed in | 202. No reason → 422 `REASON_REQUIRED` |
| `POST /api/runs`, dry run, `chaosctl run` on the same storage | — | 423, or `Rejected` with `KILL_SWITCH_ACTIVE` |
| Abort, retry rollback, recovery by an agent | — | Still work |
| `DELETE /api/killswitch` | admin | 200; 409 while a run is still rolling back; 403 for others |

### 5.12 Change the safety rules

An administrator makes an environment stricter than the settings file, or gives it back the rules of the file ([design §7.3](design.md#73-safety-rules-in-the-app)). Whoever starts an experiment, in the app or with `chaosctl run` on the same database, meets the new rules at once.

```mermaid
sequenceDiagram
  autonumber
  actor A as Admin
  actor T as Tester
  participant API as Server
  participant DB as Database
  participant AG as Agent

  A->>API: GET /api/rules
  API-->>A: per environment: the file, what was set, its version
  A->>API: PUT /api/environments/mesh/rules {rules, version}
  alt looser than the file, or not readable
    API-->>A: 422, with every reason
  else someone else changed them meanwhile
    API-->>A: 409, reload
  else
    API->>DB: store them, audit old and new values
    API-->>A: 200
  end
  T->>API: POST /api/runs
  API->>DB: rules of the environment
  API->>API: the stricter one of file and rules
  API-->>T: 201, or 403 / 409 / 422 with the reason
  AG->>API: claim
  API->>DB: rules of the environment, again
  alt the run doesn't fit any more
    API->>DB: Rejected, with the reason
  else
    API-->>AG: the run, and the most targets at once
    AG->>AG: check its own copy of the file too
  end
```

A run that is active keeps the rules it started with. The addresses, the clusters and the outer limits are in `chaosctl.yaml`: change the file and restart. Addresses of Teams channels are secrets and stay in environment variables.

### 5.13 Handle "Needs manual intervention"

The only state where a fault **may still be active**.

```mermaid
sequenceDiagram
  autonumber
  participant AG as Agent
  participant S as Server
  actor OC as Engineer
  participant T as Target

  AG->>T: rollback fails 5 times
  AG->>S: report NeedsManualIntervention (exit 4)
  Note over S: the target stays locked
  OC->>S: GET /api/runs?state=attention, then /api/runs/{id}
  S-->>OC: what failed + the undo steps to run by hand
  opt the platform is still broken
    OC->>T: repair it, or undo by hand
  end
  OC->>S: POST /api/runs/{id}/retry-rollback
  S-->>OC: 202
  AG->>S: claim (recover)
  AG->>T: roll back, sweep, verify
  alt clean
    AG->>S: Inconclusive, lock released
  else
    AG->>S: NeedsManualIntervention again
  end
```

**Retry rollback** is also the way to close a run that was repaired by hand: the agent finds nothing left and closes it. If Microsoft Teams is set up, a message arrives as soon as a run ends this way ([§5.22](#522-a-message-to-people)).

### 5.14 Agent protocol

Agents never accept inbound connections. Everything is a call from the agent to the server, with its environment's token.

```mermaid
sequenceDiagram
  autonumber
  participant AG as Agent (environment mesh)
  participant S as Server
  participant DB

  AG->>S: POST /agent/register {name, version}
  S-->>AG: 200 {renew 10s, self-abort 40s}
  loop every 2s, separately for runs and for dry runs
    AG->>S: POST /agent/claim {name, kind}
    alt no work
      S-->>AG: 204
    else work
      S->>DB: atomic claim, token +1, lease 60s
      S->>S: admission and target lock again
      S-->>AG: 200 run, token, experiment (recover: + rollback record)
      par keep the lease
        AG->>S: heartbeat {token} every 10s
        S-->>AG: 200 {abort?, reason} or 409
      and run it
        AG->>S: record {token}, before and after every injection
        AG->>S: events {token}, in batches
      end
      AG->>S: report {token, status, reason, exit code, report}
    end
  end
```

| Situation | What the agent does |
|---|---|
| Heartbeat says abort | Rolls back and reports |
| No answer for 40 s | Rolls back by itself, then keeps trying to report |
| 409 `STALE_LEASE` | Stops, undoes only what it injected itself, reports nothing ([design §12](design.md#12-runner-crash-leases--fencing)) |
| The intent can't be saved | Injects nothing |
| SIGTERM, for example an update ([§5.23](#523-an-update-of-the-tool-during-a-run)) | Takes no new work, rolls back its run, reports "the agent was stopped", exits |
| Claimed with `recover` | Only rolls back; never injects or observes |

| Call | Success | Errors |
|---|---|---|
| `/agent/register` | 200 | 401 bad token; 403 `WRONG_CLUSTER` ([§5.24](#524-an-agent-in-another-cluster)) |
| `/agent/claim` | 200 run · 204 no work | 401; 403 `WRONG_CLUSTER` |
| `/agent/runs/{id}/…` | 200 / 204 | 401; 409 stale token; 404 unknown run |

### 5.15 Deploy pipeline checks the target lock

> **Not built**, and `/api/locks` doesn't exist. Optional: it depends on the answer to §31 ("should deploy pipelines respect target locks?").

```mermaid
sequenceDiagram
  autonumber
  participant D as Deploy pipeline
  participant API

  D->>API: GET /api/locks?target=payments/payment-service
  alt no active run
    API-->>D: 200 {locked: false}
    D->>D: deploy
  else chaos run active
    API-->>D: 200 {locked: true, runId: 413, endsAt}
    D->>D: wait until endsAt (or fail by policy)
  end
```

If a deploy happens anyway, the running experiment notices it and ends as `Inconclusive` ([§5.25](#525-a-deploy-during-a-run)).

### 5.16 Reports, export & audit

| Request | Returns | Notes |
|---|---|---|
| `GET /api/runs/{id}` | State, status, reason, queue position; manual undo steps if the fault may still be active | Any time |
| `GET /api/runs/{id}/report` | The JSON report: timeline, values against limits, targets hit, seed | Stored once the run ends; 404 before |
| `GET /api/runs?experimentId=…&state=…&limit=…` | Run history; `state` is `unfinished`, `finished`, `attention` or `approval` | The page **Results** adds `name`, `status`, `environment`, `by`, `from` and `to`; "Show older" adds `before` |
| `GET /api/experiments/{id}/export` | YAML of a version | Put it in Git; run it with the CLI |
| `GET /api/audit` | Audit entries | Everybody who is signed in. Filters: `user`, `action`, `about`, `from`, `to`, `before` |

Both lists give the newest rows first, 50 on a page and 500 a call at most:

```mermaid
sequenceDiagram
  actor V as Viewer
  participant W as Web app
  participant API
  participant DB as Database
  V->>W: Results, "Failed", since 1 December
  W->>W: the filter goes into the page's address
  W->>API: GET /api/runs?state=finished&status=Failed&from=…&limit=50
  API->>DB: the newest 50 that match (index on ended runs)
  DB-->>W: 50 rows
  V->>W: Show older
  W->>API: the same, and before=(the last run on screen)
  API->>DB: the next 50, whatever was added meanwhile
  V->>W: Download (CSV)
  loop until fewer than 500 come back, at most 20 times
    W->>API: the same filter, limit=500, before=…
  end
  W-->>V: chaos-results-2026-12-23.csv
```

| What goes wrong | What happens |
|---|---|
| A date or number that can't be read | 400, and the message names the field. The filter is never ignored silently |
| The filter changes while an answer is on its way | The old answer is dropped |
| The server can't be reached after the filter changed | A message and no rows, so nobody takes the old list for the new one |
| One call of a download fails | No file, and the message says why |
| More than 10,000 rows | The file has the newest 10,000, and the page says so |

### 5.17 A Chaos Mesh fault

The way in is the same as for every fault ([5.4](#54-start-a-run)). New are the service list of the environment and a fault that lives as an object in the cluster ([design §32.9](design.md#329-chaos-mesh-through-chaosctl)).

```mermaid
sequenceDiagram
  autonumber
  actor T as Tester
  participant UI as Web app
  participant API as Server
  participant AG as Agent of the cluster
  participant K as Kubernetes API
  participant CM as Chaos Mesh
  T->>UI: environment cluster
  UI->>API: GET /api/environments
  API-->>UI: its allowed faults and services
  T->>UI: Lose packets, payment-service, 40 %
  UI->>API: POST /api/runs
  API->>API: admission: fault allowed in this environment?
  AG->>API: claim
  AG->>K: opted in? pick pods
  AG->>API: save the intent
  AG->>K: create the object, with a time limit of its own
  CM->>K: fault applied
  loop until the duration ends, or abort, or kill switch
    AG->>K: still applied, to the same pod?
  end
  AG->>K: delete the object
  alt Chaos Mesh answers
    CM->>K: fault undone, object gone
    AG->>API: Passed or Failed
  else it doesn't
    AG->>API: NeedsManualIntervention, with the steps
    T->>UI: Retry rollback, once Chaos Mesh is back
  end
  Note over K,CM: Agent, server and database all gone?<br/>The time limit ends the fault.
```

### 5.18 A fault under extra traffic

An administrator sets how much traffic is allowed, a tester asks for some, and the agent sends it with k6 around the fault ([design §15](design.md#15-load-generation-edge-cases)).

```mermaid
sequenceDiagram
  autonumber
  actor AD as Admin
  actor T as Tester
  participant API as Server
  participant AG as Agent
  participant K6 as k6, in the agent's container
  participant S as Services
  AD->>API: PUT /api/environments/mesh/traffic-limit {limit, version}
  alt someone else changed it meanwhile
    API-->>AD: 409, reload
  else above the hard limit
    API-->>AD: 422
  else
    API->>API: store it, audit old and new value
  end
  T->>API: POST /api/runs
  API->>API: target allowed? rate within the limit?
  AG->>API: claim
  API->>API: check the limit again
  AG->>AG: check the hard limit in its own file
  AG->>S: healthy? (Prometheus)
  AG->>K6: start with the normal rate
  K6->>S: requests, until the recovery is over
  AG->>S: still healthy, 30 s later?
  AG->>S: inject the fault
  AG->>K6: start the peak, if there is one
  loop every tick
    AG->>K6: how much was sent?
    AG->>API: event "traffic"
  end
  AG->>S: roll back, wait for the recovery
  AG->>K6: stop
  AG->>API: verdict and totals
  Note over AG,K6: Abort or "Stop everything": k6 stops first, then the rollback.<br/>Agent dies: k6 dies with it.
```

Without the server, `chaosctl run` does the same with the start limit of its own settings file. It needs the program k6 on that computer.

### 5.19 How much traffic a service can take

The same requests to the server as any run. Only what the agent does is different: nothing is injected, and the traffic grows until a health check breaks ([design §15.9](design.md#159-how-much-traffic-it-can-take)).

```mermaid
sequenceDiagram
  autonumber
  actor T as Tester
  participant API as Server
  participant AG as Agent
  participant K6 as k6, in the agent's container
  participant S as Services
  T->>API: POST /api/experiments (steps 25 to 125, no fault)
  API->>API: target allowed? last step within the limit? not too long?
  API-->>T: 201, or 422 with the reason
  T->>API: POST /api/runs
  AG->>API: claim, lock the environment's traffic target
  AG->>S: healthy? (Prometheus)
  AG->>K6: start with all steps in one plan
  loop each step
    K6->>S: requests at this step's rate
    Note over AG,S: 30 s settle: only abort rules count
    AG->>S: health checks count until the step ends
    AG->>API: event "step": running, held or broke
  end
  Note over AG: Stops at the first broken step, after the last one,<br/>or when k6 can't send enough
  AG->>K6: stop
  AG->>S: healthy again, without extra traffic?
  AG->>API: Measured, Passed or Failed, with all steps
  Note over AG,K6: Abort or "Stop everything": k6 stops at once.<br/>Agent dies: k6 dies with it, and the next agent closes the run.
```

### 5.20 Nobody is left to undo a fault

No request at all: the watchdog finds the fault by its end time ([design §13](design.md#13-dead-man-switch)). It has no address of the server.

```mermaid
sequenceDiagram
  autonumber
  participant AG as Agent (or chaosctl run)
  participant X as Toxiproxy / Docker
  participant WD as Watchdog
  participant API as Server
  AG->>X: inject, with the end time on the fault
  Note over AG: killed, and no other agent is there
  loop every 15 s
    WD->>X: any fault past its end time?
    X-->>WD: no
  end
  Note over X,WD: planned end + 2 to 3 minutes at most
  WD->>X: any fault past its end time?
  X-->>WD: yes, run r…
  WD->>X: remove it (start or unpause the container)
  WD->>WD: log the run, the target and how late it was
  Note over AG,API: later, an agent is back
  AG->>API: any work for me?
  API-->>AG: recover run r…
  AG->>X: anything left? No
  AG->>API: Inconclusive, target free again
```

### 5.21 A run on the service of another team

The owner decides, not the person who starts ([design §7.1](design.md#71-teams-and-approvals)).

```mermaid
sequenceDiagram
  autonumber
  actor E as Engineer
  actor O as Engineer of team Shop
  participant S as Server
  participant DB
  participant AG as Agent

  E->>S: POST /api/experiments/approvers
  S-->>E: team Shop will be asked
  E->>S: POST /api/runs
  S->>DB: queue the run as WaitingApproval, no target lock
  S-->>E: 201, waiting for approval
  Note over AG: asks for work, never gets this run
  O->>S: GET /api/runs?state=approval
  O->>S: POST /api/runs/{id}/approval {team, approved, reason}
  alt declined
    S->>DB: Cancelled, with the reason
  else another team has not answered yet
    S->>DB: keep this answer, go on waiting
  else the last one approved
    S->>S: rules and owners again
    S->>DB: lock the target, run = Pending
    S-->>O: 200
    AG->>S: claim
    S->>S: rules and owners again
    S-->>AG: the run
  end
```

| Answer | HTTP | Code | What to do |
|---|---|---|---|
| Stored | `200` | — | |
| Declined without a reason | `422` | `REASON_REQUIRED` | Say why |
| Viewer, another team, the own run, or this team answered already | `403` | `FORBIDDEN` | Ask an engineer of the team |
| The target is used by another run | `409` | `TARGET_BUSY` | Approve again when that run is done |
| The environment is closed, or closes before the run would end | `409` | `OUTSIDE_WINDOW` | Approve again when it is open. The run goes on waiting, at most 24 hours |
| The run doesn't wait any more: cancelled, stopped, or 24 hours are over | `409` | `CONFLICT` | Start it again |
| An owner or a team changed, so someone else must be asked | `403` | `NEEDS_APPROVAL` | Start it again |

### 5.22 A message to people

Nobody asks for it: the server looks every 5 seconds whether somebody should know something ([design §21.1](design.md#211-messages-in-microsoft-teams)).

```mermaid
sequenceDiagram
  autonumber
  participant S as Server
  participant DB
  participant T as Teams workflow
  actor P as People in the channel
  loop every 5 s
    S->>DB: runs of the last hour, kill switch, schedules
    DB-->>S: run r… waits for team Shop
    S->>DB: reserve this message for 1 minute
    alt sent already, or another server has it
      DB-->>S: no
    else
      DB-->>S: yours
      S->>T: POST card to the channel of Shop
      alt accepted
        T-->>S: 202
        S->>DB: sent
        T->>P: "Approval needed: …"
      else refused, or no answer within 10 s
        S->>S: log it, without the address
        Note over S,DB: free again after 1 minute,<br/>given up after 1 hour
      end
    end
  end
  P->>S: opens the link, signs in, answers in the app
```

The watchdog has no database. It sends its message directly, three tries, while it goes on cleaning up.

### 5.23 An update of the tool during a run

In a cluster the tool is updated with `helm upgrade` ([design §23.1](design.md#231-the-deployment-in-a-cluster)). A run that is active at that moment must not leave a fault behind.

```mermaid
sequenceDiagram
  autonumber
  actor A as Administrator
  participant K as Kubernetes
  participant S as Server
  participant O as Old agent
  participant N as New agent
  participant P as Pods with the fault
  A->>K: helm upgrade
  K->>S: start the new server, wait until it is ready, stop the old one
  Note over S,O: the lease is in the database,<br/>so the agent just goes on
  K->>N: start
  N->>S: any work?
  K->>O: please stop, you have 5 minutes
  O->>P: undo the fault
  O->>S: Inconclusive: the agent was stopped
  O-->>K: done
  N->>S: any work?
  S-->>N: the next run in the queue
```

If the old agent can't finish, for example because its machine is gone, its lease runs out and another agent undoes the fault ([§5.14](#514-agent-protocol)).

### 5.24 An agent in another cluster

One server works for several clusters ([design §23](design.md#23-several-clusters)). The agents of the others come in through the Ingress, and first show that they are in the right place.

```mermaid
sequenceDiagram
  autonumber
  participant A as Agent in cluster perf
  participant I as Ingress of the first cluster
  participant S as Server
  participant K as Kubernetes API of perf
  A->>I: https, POST /agent/register {name, version} + token
  I->>S: only /agent/ goes here
  S-->>A: 200 {environment perf, cluster 7c1e…}
  Note over S: not saved: no cluster was named
  A->>K: get namespace kube-system
  K-->>A: its ID
  alt it is 7c1e…
    A->>S: register {…, cluster 7c1e…}
    S-->>A: 200, shown as connected
    loop every 2s
      A->>S: claim {name, kind, cluster 7c1e…}
      S-->>A: 204, or 200 with a run
    end
  else it is another one
    A->>A: exit, the log says which cluster it is and which one was expected
  end
```

| Situation | What happens |
|---|---|
| No token, or a wrong one | 401. The Ingress passes on nothing else but `/agent/` |
| The token is right, the cluster isn't | 403 `WRONG_CLUSTER`, and the app doesn't show the agent |
| The cluster doesn't answer yet | The agent waits and tries again. It gets no work meanwhile |
| The server's answer changes later, for example because a new agent met the old server first during an update | The agent notices it within 10 seconds and looks again where it is. If it is in the wrong cluster, it undoes its run and stops |
| The connection is cut during a run | After 40 seconds the agent undoes its fault by itself. When the connection is back, the run is closed as `Inconclusive` ([§5.14](#514-agent-protocol)) |

### 5.25 A deploy during a run

Nobody calls the chaos service here: a colleague or a pipeline changes the service while it is being tested. The agent notices it by itself ([design §16](design.md#16-environment-changes-during-a-run)).

```mermaid
sequenceDiagram
  autonumber
  actor C as Colleague or pipeline
  participant K as Kubernetes API
  participant A as Agent
  participant S as Server
  actor T as Tester
  A->>K: before the fault: pods, workloads, how a new pod looks
  A->>K: fault
  loop every 5s
    A->>K: namespace, workloads, pods
    A->>A: same as before? then check the fault and measure
  end
  C->>K: a new version
  A->>K: namespace, workloads, pods
  K-->>A: the template of the pods is another one
  A->>K: undo the fault
  A->>S: Inconclusive: a deploy happened during the run
  S-->>T: No verdict, with the reason
```

| Situation | What happens |
|---|---|
| The namespace is deleted | `Error`: there is nothing left to test. The agent waits until the fault is gone with it |
| A node is emptied, or somebody scales the service | The run goes on. The page of the run lists it under the result |
| A health check had failed before the deploy | `Failed`, as without the deploy. The deploy is listed under the result |
| The cluster doesn't answer | A warning in the timeline. The run goes on, and the check of the fault decides |

### 5.26 Old runs are removed

An administrator runs a command in the server's container. The server isn't asked and goes on working; both use the same database ([design §33](design.md#old-runs)).

```mermaid
sequenceDiagram
  autonumber
  actor A as Administrator
  participant P as chaosctl prune
  participant DB as Database
  participant S as Server
  A->>P: --older-than 90d --dry-run
  P->>DB: which runs ended before that time?
  P-->>A: would remove 120 runs
  A->>P: --older-than 90d
  P->>DB: what time is it, and which runs still need a cleanup?
  P->>DB: which runs ended before that time?
  loop 100 runs at a time
    P->>DB: check them again, remove record, report, result and events
  end
  P->>DB: audit log: system:prune, how many, before when
  P-->>A: removed 120 runs, kept 1 that still needs a cleanup
  S->>DB: a tester opens a removed run
  S-->>A: 404: it may have been removed
```

| Situation | What happens |
|---|---|
| A run was never closed, or its fault may still be active | It stays, and the command names it |
| The command is stopped with Ctrl+C | What was removed is gone and in the audit log, everything else is whole. Run it again |
| A pipeline starts a run again with the key of a removed run | A new run starts. That's why the newest day always stays |

### 5.27 An administrator sets up the tables

The server's login may only read and write rows. So the tables of a new version come first, from someone who may create them ([design §33](design.md#who-sets-up-the-tables)).

```mermaid
sequenceDiagram
  autonumber
  actor A as Database administrator
  participant C as chaosctl storage setup
  participant DB as Database
  participant N as New server
  participant O as Old server
  A->>C: --print-sql
  C-->>A: the SQL of this version
  A->>DB: runs it with a login that may create tables
  Note over O,DB: the old server goes on working
  N->>DB: which version do the tables have?
  alt the same as the program
    N->>N: ready, the old server stops
  else older
    N->>DB: create what is missing
    DB-->>N: refused: this login may not
    N-->>A: log: run chaosctl storage setup first
    Note over O: stays, because the new one never gets ready
  end
```

Without `--print-sql`, chaosctl runs the SQL itself. It then needs the address of the database with a login that may create tables.

| Situation | What happens |
|---|---|
| The SQL runs a second time | Nothing changes: every step looks at the version first |
| It runs in a system database such as `master` | Nothing happens, and it says so |
| It fails half-way | The step that failed is undone, earlier ones stay. Run it again |
| The login has no rights on the tables | chaosctl ends and lists the four rights |
| The tables are newer than the program | It ends: upgrade chaosctl. A server that was already running goes on |

---

## 6. Request → side-effects cheat sheet

What exists after Phase 2. Every change also writes an audit row.

| Request | Who | Writes | Starts async work | Response |
|---|---|---|---|---|
| `POST/PUT /api/experiments` | Engineer | a new experiment version | — | 201 / 200 / 409 |
| `POST /api/experiments/dry-run` | Engineer | a queued dry run | An agent reads targets and metrics | 202 |
| `POST /api/runs` | Engineer | a queued run, the target lock (not while it waits for an approval) | An agent claims it | 201 / 200 / 4xx |
| `POST/PUT/DELETE /api/schedules` | Engineer | the schedule with its next time | A server starts the run at that time | 201 / 200 / 204 / 403 / 404 / 409 / 422 |
| `POST /api/runs/{id}/approval` | Engineer of the team, admin | the answer; with the last approval the target lock | An agent claims it | 200 / 403 / 409 / 422 |
| `POST/DELETE /api/teams`, `PUT /api/users/{name}/team`, `PUT /api/owners` | Admin | the team, its member, the owner | — | 201 / 200 / 204 / 404 / 409 / 422 |
| `GET /api/runs/{id}/events` | Anyone signed in | nothing | — | SSE stream |
| `POST /api/runs/{id}/abort` | Engineer | the abort request, or `Cancelled` | The agent rolls back | 202 |
| `POST /api/runs/{id}/retry-rollback` | Engineer | the run goes back to the queue | An agent rolls back | 202 / 409 |
| `POST /api/killswitch` | Anyone signed in | the switch, an abort for every run | All agents roll back | 202 |
| `DELETE /api/killswitch` | Admin | the switch | — | 200 / 409 |
| `PUT /api/environments/{name}/traffic-limit` | Admin | the limit, with a version | — | 200 / 404 / 409 / 422 |
| `PUT /api/environments/{name}/rules` | Admin | the safety rules, with a version | — | 200 / 404 / 409 / 422 |
| `POST /api/users`, `PATCH /api/users/{name}` | Admin | the account; ends its sessions on a new password or when disabled | — | 201 / 200 / 409 / 422 |
| `POST /agent/runs/{id}/*` | Agent | lease, rollback record, events, result | — | 200 / 204 / 409 |
| none: the server looks every 10 s | Server | the run, the target lock, the next time of the schedule | An agent claims it ([§5.10](#510-a-run-that-starts-by-itself)) | — |
| none: the server looks every 5 s | Server | which messages were sent | A message in Microsoft Teams, if set up ([§5.22](#522-a-message-to-people)) | — |

---

## 7. Where state lives

```mermaid
flowchart LR
  subgraph DB["Database (source of truth)"]
    R1[Experiments + versions]
    R2[Queue, runs, events, reports]
    R3[Rollback records]
    R4[Locks, kill switch]
    R5[Accounts, sessions, audit log]
    R6[Traffic limits, safety rules, schedules]
  end

  subgraph Agent["Agent (memory)"]
    A1["Copy of its run's rollback record"]
  end

  subgraph Target["At the target"]
    C1["Toxic named<br/>chaos-&lt;run&gt;-latency-until-&lt;end time&gt;"]
    C2["Marker volume with the labels<br/>chaos.company/run-id and until"]
    C3["Planned: record in a ConfigMap,<br/>original state as annotations"]
  end

  subgraph Files["Config files"]
    F1["chaosctl.yaml: environments, outer limits"]
  end

  subgraph Client["Clients (nothing important)"]
    X1["Web app: view state only"]
    X2["Jenkins: report.xml"]
  end

  A1 -- "saved before every injection" --> R3
  C1 & C2 -- "found by run ID,<br/>even without the record" --> SW["Sweep: agent or chaosctl cleanup"]
  C1 & C2 -- "past the end time" --> WD["Watchdog"]
  classDef planned stroke-dasharray:5 5
  class C3 planned
```

**Rule:** a client can disappear at any moment without leaving a fault active. Everything needed to undo a fault lives in the database, in the agent's memory while it runs, **and** at the target itself. `chaosctl run` keeps its record in the storage of `chaosctl.yaml` instead (files or SQL Server).
