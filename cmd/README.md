# cmd: where the program starts

[← Start page](../README.md) · [All main folders](../README.md#learn-the-code-folder-by-folder)

## What it is for

One folder for each program that this repository builds. There is one, `chaosctl`, and it does every job: it is the command line, the server, the agent and the watchdog. The first word after `chaosctl` decides.

| Folder | What is in it |
|---|---|
| [chaosctl](chaosctl) | [main.go](chaosctl/main.go): starts the program and passes on its exit code |

## Trace it

1. [main.go](chaosctl/main.go) only calls `cli.Execute`.
2. `Execute` in [root.go](../internal/cli/root.go) knows all commands and turns an error into an exit code.
3. From there each command has its own function. Go on with [internal](../internal/README.md#trace-one-experiment).

```powershell
go run ./cmd/chaosctl --help
```

## Review it

- Is there still no logic here? It belongs in `internal`, where it can be tested.

More: [code walkthrough §3.1](../docs/code-walkthrough.md#31-entry-point-maingo--cliexecute)
