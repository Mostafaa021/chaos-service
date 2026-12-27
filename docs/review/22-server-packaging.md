# 22 · Server packaging and its e2e scenarios

🟨 Integration + 🟪 Test code · Docker Compose, Go `testing` · [`examples/server`](../../examples/server), [`internal/cli/server.go`](../../internal/cli/server.go), [`test/e2e/server_test.go`](../../test/e2e/server_test.go) · 30 min · [back to the guide](README.md)

## Role

How the service runs on one machine: a web container, a server container, an agent container, a [watchdog](28-watchdog.md) container and their SQL Server, next to the demo mesh. Server, agent and watchdog share one image. Moving to a cluster later is packaging work. The e2e scenarios S01–S37 drive exactly this setup.

## Read in this order

| Step | Code | What to look at |
|---|---|---|
| 1 | [server.go:84](../../internal/cli/server.go#L84) | Refuses a provider without a queue; stops cleanly on SIGTERM |
| 2 | [server.go:151](../../internal/cli/server.go#L151), [server.go:218](../../internal/cli/server.go#L218) | The agent's settings; the first admin, with the password from the prompt or stdin |
| 3 | [docker-compose.yml](../../examples/server/docker-compose.yml) | Who gets which network and which secret |
| 4 | [chaosctl.yaml](../../examples/server/chaosctl.yaml) | Only the mesh can be a target; the ready-made checks |
| 5 | [server_test.go:75](../../test/e2e/server_test.go#L75), [server_test.go:113](../../test/e2e/server_test.go#L113) | Own project, ports and throwaway database; a failed scenario ends its runs |
| 6 | [server_test.go:293](../../test/e2e/server_test.go#L293) | S01–S37; [S15](../../test/e2e/server_test.go#L809) runs the browser tests |

## How it works

```mermaid
flowchart LR
    B["browser"] -->|"127.0.0.1:8088"| W["web<br/>nginx"]
    C["scripts, ng serve"] -->|"127.0.0.1:8089"| S
    subgraph control["network: control"]
        W -->|"/api"| S["server<br/>no Docker socket<br/>no route to the mesh"]
        S --> DB[("SQL Server<br/>not published")]
        A["agent"] -->|"outbound, token"| S
    end
    subgraph mesh["network: chaos-mesh_default"]
        A2["the same agent"] --> T["Toxiproxy · Prometheus"]
        WD["watchdog<br/>no route to the server"] --> T
    end
    A --- A2
    A & WD -->|"/var/run/docker.sock"| D["Docker"]
```

Start it (the mesh first):

```powershell
docker compose -f examples/mesh/docker-compose.yml up -d --build --wait
```

```powershell
Copy-Item examples/server/.env.example examples/server/.env   # then set both secrets in it
```

```powershell
docker compose -f examples/server/docker-compose.yml up -d --build --wait
```

```powershell
docker compose -f examples/server/docker-compose.yml exec server chaosctl user add YOURNAME --role admin
```

Then open http://localhost:8088 and sign in. `CHAOS_PORT` and `CHAOS_API_PORT` in `.env` change the two ports.

Containers are read-only, without Linux capabilities, and publish on localhost only.

`CHAOS_MSTEAMS_WEBHOOK` in `.env` switches on [messages in Microsoft Teams](31-messages.md). Compose passes it to the server and the watchdog, never to the agent.

To add the local cluster as a second environment, see [24](24-chaosmesh-injector.md#how-it-works).

Run the scenarios (about 45 minutes). S15 needs the packages of the web app and a browser: Edge on Windows, elsewhere `npx playwright install chromium`.

```powershell
npm --prefix web ci
```

```powershell
$env:E2E_SUITE = "server"; go test -tags e2e -timeout 40m -count=1 -v ./test/e2e/
```

## Review checklist

- [ ] The agent and the watchdog have the Docker socket, which makes them root on this machine. Only the lab does this. In a cluster the agent uses a ServiceAccount.
- [ ] `sa` is the database login in the example. In a real setup use a login that only reads and writes rows ([design §33](../design.md#who-sets-up-the-tables)); the Helm chart is tested with one.
- [ ] The server scenarios run on SQL Server only, because file storage has no shared queue. The scenarios of [16](16-e2e-suite.md) run on SQL Server; file storage is optional.

## Open points

| # | Open point | Decision |
|---|---|---|
| 1 | No cluster deployment: web pod, service pod, Helm chart, Ingress with TLS | ✅ Done 2026-12-23: [review 32](32-cluster-deployment.md) |
| 2 | The server exports no metrics of its own (queue length, lease losses) | **Defer** until somebody runs it for others and wants alarms. Kubernetes watches whether it is ready |

## Tests that prove it

| Test | Proves |
|---|---|
| `TestServeAndUserCommands`, `TestServeRefusesUnsafeSetups` | The commands themselves, incl. a clean stop |
| `TestExampleConfigsLoad`, `TestServerSettingsAreValidated` | Every example config is valid; bad server settings are refused |
| e2e S01–S37 | [Scenario catalogue §15](../scenarios.md#15-the-server-and-its-agents), last full run on 2026-12-24, before S37 existed: 35 of 36 ([report](../reports/e2e-2026-12-24_073529-server.md)), and the last one after its fix ([report](../reports/e2e-2026-12-24_084100-server.md)) |

## Decision

**Keep.** It is how testers get the service today, and where the [web app](23-web-app.md) is tested.
