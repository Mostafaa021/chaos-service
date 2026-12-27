# test: tests of the whole program

[← Start page](../README.md) · [All main folders](../README.md#learn-the-code-folder-by-folder)

## What it is for

The end-to-end tests in [e2e](e2e). They build the real program and break real containers and pods with it. After **every** scenario they check that nothing is left broken and that the error rate is normal again. The small, fast unit tests are elsewhere: next to the code, in [internal](../internal/README.md).

| File | What is in it |
|---|---|
| [e2e_test.go](e2e/e2e_test.go) | The start (`TestMain`), the scenarios of the command line (`TestMesh`), and the check after each scenario |
| [server_test.go](e2e/server_test.go) | `TestServer`: server, agents, watchdog and web app (S01, S02, …) |
| [cluster_test.go](e2e/cluster_test.go) | `TestCluster`: the local cluster (C01, C02, …) |
| [deploy_test.go](e2e/deploy_test.go), [clusters_test.go](e2e/clusters_test.go) | `TestDeployment`: the Helm chart, and several clusters (D01, D02, …) |
| [nodes_test.go](e2e/nodes_test.go) | `TestNodes`: a cluster of three nodes, with the services in [testdata](e2e/testdata/nodes.yaml) |
| [pods_test.go](e2e/pods_test.go) | `TestPods`: the basic pod cases on one cluster, for example the Kubernetes of Docker Desktop |
| [jenkins_test.go](e2e/jenkins_test.go) | `TestJenkins`: the stage for pipelines in a real Jenkins (J01, J02, …) |
| [teams_test.go](e2e/teams_test.go), [pipelines_test.go](e2e/pipelines_test.go), [prune_test.go](e2e/prune_test.go), [rights_test.go](e2e/rights_test.go) | Scenarios about one topic each |
| [report_test.go](e2e/report_test.go) | Writes the report into [docs/reports](../docs/reports) |

## Trace it

1. `TestMain` in [e2e_test.go](e2e/e2e_test.go): builds `chaosctl`, starts the demo services, waits until they are healthy.
2. `TestMesh`: a list of scenarios, a few lines each. Pick one and read its name.
3. It runs an experiment from [examples/experiments](../examples/experiments) and compares the exit code and the output.
4. `scenario` then calls `assertInvariants`: no fault left, everything running, error rate normal.
5. Look up the same number in [scenarios.md](../docs/scenarios.md): what the case proves, in words.

Run two scenarios. It starts the demo services and stops them again:

```powershell
go test -tags e2e -timeout 60m -count=1 -v -run "TestMesh/(00|02)" ./test/e2e/
```

The variable `E2E_SUITE` (`server`, `cluster`, `nodes`, `pods`, `jenkins`) chooses another suite. Run one at a time, and read [what each needs](../README.md#tests) first.

## Review it

- Does a scenario measure the effect at the service, and not only what our tool says?
- Would it fail if the fault were never applied?
- Does it clean up, also when it fails?
- Could a unit test prove the same? It is much faster.

More: [review 16](../docs/review/16-e2e-suite.md) · [which suite must run when](../CLAUDE.md#shipping-gate)
