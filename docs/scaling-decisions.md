# Scaling decisions for later

The tool is built for one QA group on one computer. That keeps it simple, and each choice below is fine at that size. This file lists the choices to look at again when it grows: what we do today, the sign that it is time, and what we would probably do.

**How to use it:** nothing here is planned work. When a sign shows up, decide, write the decision and its date in the row, and add the work to [progress.md](progress.md). When a new shortcut is taken on purpose, add it here.

| # | Decision | Today | Look again when | Status |
|---|---|---|---|---|
| [1](#1-traffic-from-more-than-one-machine) | Traffic from more than one machine | The agent runs k6 itself | You need more than about 1,000 requests per second | ⏳ Later |
| [2](#2-own-traffic-scripts) | Own traffic scripts | One built-in script, `GET` only | Testers need sign-in, `POST` or several steps | ⏳ Later |
| [10](#10-a-more-exact-traffic-limit) | A more exact traffic limit | Even steps, one overload | Testers repeat each search with smaller steps | ⏳ Later |
| [3](#3-several-runs-at-once-in-one-environment) | Several runs at once in one environment | One at a time | Testers wait for each other | ⏳ Later |
| [4](#4-more-than-one-server) | More than one server | One, also in a cluster | One server is too slow, or a crash of a few seconds disturbs people | ⏳ Later |
| [5](#5-live-view-for-many-people) | Live view for many people | Every open view asks the database | Many people watch at once | ⏳ Later |
| [6](#6-old-runs-and-events) | Old runs and events | Removed by hand, with `chaosctl prune` | Somebody forgets it, and the database grows | ⏳ Later |
| [7](#7-settings-in-a-file) | Settings in a file | One file for the server and the agents | Settings change often, or many environments | ⏳ Later |
| [8](#8-several-teams) | Several teams | Teams can own services and approve runs on them | A team wants a lead, or its own experiments | ⏳ Later |
| [9](#9-cleanup-when-the-only-agent-is-gone) | Cleanup when the only agent is gone | The watchdog removes the fault; in a cluster Chaos Mesh does | Other people wait for the 15 minutes of Chaos Mesh | ⏳ Later |

## Traffic

### 1. Traffic from more than one machine

- **Today:** k6 runs inside the agent's container ([design §15.2](design.md#152-who-runs-k6)). Measured: 1,000 requests per second use 62 % of one core and about 860 MB. That is about what one agent is good for.
- **Look again when:** you need more than about 1,000 requests per second, runs end `Inconclusive` because k6 sent too little, or k6 slows the agent down.
- **Probably:** first give the agent more CPU, or run a second agent. Only then a Kubernetes Job per run, or the k6 operator, which spreads one test over several pods.
- **What it costs:** the agent needs the right to create Jobs, and leftover Jobs must be found and removed like faults.
- **Ready for it:** the runner only knows the port `LoadGenerator`, so this is a new adapter. The runner, the form and saved experiments stay the same.

### 2. Own traffic scripts

- **Today:** one built-in script sends `GET` requests to an allowed address.
- **Look again when:** a real service needs a sign-in, a request body or several steps.
- **Probably:** an administrator adds named scripts to the settings and testers pick one. Not free uploads: a script is a program that runs next to the agent.
- **What it costs:** a place for test accounts and secrets, and a review of every script.

### 10. A more exact traffic limit

- **Today:** the traffic grows in even steps, and the result is as exact as one step ([design §15.9](design.md#159-how-much-traffic-it-can-take)). A tester who wants more runs it again with smaller steps. Runs are compared by eye.
- **Look again when:** testers do that every time, or want to see how the limit changes from one version to the next.
- **Probably:** after the break, try values in between by itself; and a page with the limits of one experiment over time.
- **What it costs:** several overloads per run instead of one, so longer trouble for everybody in that environment.

## Runs

### 3. Several runs at once in one environment

- **Today:** `maxConcurrentRuns: 1` in both demo environments, because runs that share services spoil each other's result. The traffic limit counts per run.
- **Look again when:** testers often wait for a free slot.
- **Probably:** more environments first, since they are fully separate. If one environment has to take several runs, count the traffic of all of them against its limit, and refuse runs whose services depend on each other.
- **What it costs:** the server has to know which service calls which.

## Server and database

### 4. More than one server

- **Today:** one server. Runs, leases and sessions are in the database, so a restart loses none of them. The counter that slows down password guessing is only in the server's memory. In a cluster an update is not noticed: the new server is ready before the old one stops. After a crash Kubernetes starts another one within seconds, and an active run goes on. Messages and schedules already work with several servers: the database lets one of them do each.
- **Look again when:** one server is too slow, or those seconds disturb people.
- **Probably:** `server.replicas: 2` in the [chart](../deploy/helm/chaos/values.yaml), with that counter moved to the database. Otherwise every extra server gives a guesser extra tries.
- **What it costs:** little code, and a test with two servers.

### 5. Live view for many people

- **Today:** each open live view sends two small queries to the database every half second.
- **Look again when:** many people watch at once and the database gets busy.
- **Probably:** each server asks once per run and shares the answer with everyone who watches it.
- **What it costs:** a small change in the server. A message broker is not needed for this.

### 6. Old runs and events

- **Today:** an administrator removes runs that ended long ago, with one command ([how](../README.md#remove-old-runs)). Nothing goes by itself, and the audit log stays complete.
- **Look again when:** you know how long results are needed, or nobody thinks of the command. The lists stay fast with 20,000 runs.
- **Probably:** a Kubernetes CronJob in the Helm chart that runs the same command. A run that may still have an active fault is never removed, whoever starts it.
- **What it costs:** you decide how long to keep them, and a small manifest.

### 7. Settings in a file

- **Today:** environments, limits and allowed addresses are in `chaosctl.yaml`, and a change needs a restart. An administrator can change the traffic limit ([design §15.6](design.md#156-limits-and-safety)) and make the safety rules stricter ([§7.3](design.md#73-safety-rules-in-the-app)) in the app, without a restart. The server and each agent read their own copy. With several clusters, the same file goes into each installation ([how](../deploy/README.md#one-more-cluster)).
- **Look again when:** settings change often, or two copies differ and cause confusion.
- **Probably:** the outer limits and the list of services follow the same way. Addresses and clusters stay in the file, because whoever changes them can aim a fault at another server. The agent keeps its own copy, so that a mistake on the server can't widen anything.
- **Designed:** services with their URL, added in the app ([design §22.1](design.md#221-services-added-in-the-app)). It waits for a decision.
- **What it costs:** a page, a history of changes, and rules for who may change what.

## Organisation and safety

### 8. Several teams

- **Today:** one QA group, so everyone with the engineer role can use every allowed service. The step for more teams is built (2026-12-23): an administrator adds teams and gives them services, and a run on another team's service waits for that team's approval ([design §7.1](design.md#71-teams-and-approvals)). Until the first service has an owner, nothing changes.
- **Look again when:** a team wants only some of its people to approve, or a team wants to see and edit only its own experiments.
- **Probably:** a lead per team, and rights per team on experiments.
- **What it costs:** one more role, and a check on every page that shows experiments.

### 9. Cleanup when the only agent is gone

- **Today:** another agent takes over. If there is none, the [watchdog](design.md#13-dead-man-switch) removes a Toxiproxy or container fault at most 2 to 3 minutes after its planned end. Chaos Mesh faults end by themselves, up to 15 minutes later. Traffic ends with the agent's container. The watchdog tells people in Microsoft Teams what it removed, if that is set up.
  In a cluster there is no watchdog, because nothing there needs it: killed pods come back by themselves, and Kubernetes starts a lost agent again within seconds.
- **Look again when:** a Chaos Mesh fault disturbed others for up to 15 minutes after both agents were lost, or somebody must know at once that the watchdog is off.
- **Probably:** give Chaos Mesh faults a time limit close to the end of the run, and let the server notice when a watchdog is silent.
- **What it costs:** the limit must leave time for a slow rollback, and the watchdog must send a sign of life to the server.

### 10. Experiments of a pipeline

- **Today:** a pipeline starts an experiment that is saved in the app, by its name ([design §17](design.md#17-jenkins-integration)). It can't send a file, so a stolen token can only repeat what people made. Deploy pipelines don't ask whether an experiment is running on the service.
- **Look again when:** teams want to keep their experiments next to the code of their service and change both together, or a deploy in the middle of an experiment spoils results.
- **Probably:** an import that a person approves once for each change of the file, and a read-only call that tells a deploy which services are being tested.
- **What it costs:** rules for who is responsible for a file that nobody saved in the app, and one more right for pipelines.
