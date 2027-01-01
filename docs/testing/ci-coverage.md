# CI coverage of the test suites

> **Status: REFERENCE** · Last verified: 2026-12-27

This page lists the test suites that the default gating runs do not reach:
the race shards (`make coverage-shard`), the unit-pass legs (`UNIT_PASSES`)
and the integration shards (`test/integration/shard_packages.sh`). For
each suite it names the CI job that runs it, or says why no CI job runs it.
`test/buildgates/ci_integration_tagged_test.go` fails when a package outside
`test/integration` gains integration-only tests that no CI job runs and that
this page does not name.

"Nightly" means `nightly.yml`. It runs on a schedule and gates no change.

## Which run holds which suite

A pull request gets a short run: format, lint, build and the unit tests of the
packages it touches. The merge queue then runs the full suite once, on the
merge result, and `CI Gate` is required on both runs. A failure of a job that
only the queue runs takes the pull request out of the queue. To run those jobs
on the pull request, set the label `ci:full` before a push: the label alone
starts no run. A repository whose variable `CI_MERGE_QUEUE` is not `true` has no
short run: each pull request runs
every job on every package, and without `ci:full` only the integration shards its
diff needs.

| Suite (ci.yml job) | Short pull request run | `ci:full` pull request | `merge_group` | Push to main | Nightly |
|---|---|---|---|---|---|
| Architecture gate and CI script tests (`preflight`) | Yes | Yes | Yes | Yes | No |
| CI template tests that need PyYAML (`template-tests`) | Yes | Yes | Yes | Yes | No |
| Format, naming, actionlint, golangci-lint (`lint`) | Affected packages | Affected packages | Yes | Yes | No |
| secure-analyzer, unit tag sets (`lint-secure-analyzer`) | No | Yes | Yes | Yes | No |
| go vet, secure-analyzer integration and self-test (`lint-vet`) | No | Yes | Yes | Yes | No |
| `make lint-gates` (`lint-gates`; the Makefile has no such target yet) | No | Yes | Yes | Yes | No |
| `make build` (`image`) | Yes | Yes | Yes | Yes | No |
| TypeScript and JavaScript SDK unit tests (`image`) | When touched | Yes | Yes | Yes | No |
| Unit tests with the race detector, 4 shards (`unit`) | Affected packages | Affected packages | Yes | Yes | No |
| Coverage threshold (`coverage`) | No | Only when `unit` ran every package | Yes | Yes | No |
| Source checks and tag passes (`unit-pass`, `unit-passes`) | No | Yes | Yes | Yes | No |
| Go SDK, tooling and worker image unit tests (`unit-pass`, `unit-passes`) | When touched, in `image` | Yes | Yes | Yes | No |
| Integration, 18 shards (`integration`, with `integration-shards`, `integration-image` and `integration-test-image`) | No | Yes | Yes | Yes | No |
| Container runtime integration (`containerruntime-integration`) | No | Yes | Yes | Yes | Yes |
| ARM64 node roles (`arm64-node-roles`) | No | Yes | Yes | Yes | No |
| Secrets in the diff (`gitleaks`) | Yes | Yes | Yes | No | No |
| FIPS, tenant barrier, Go SDK integration, three-node deployment proof, scans (`nightly.yml`) | No | No | No | No | Yes |

- **ARM64 node roles.** On GitHub, `arm64-node-roles` builds and runs the
  `test/arm64-node-roles` suite on a native Linux ARM64 runner.
  It checks startup and readiness for the Raspberry Pi control-plane, compute,
  and gateway roles. Run `make integration-test-arm64-node-roles` locally.
  [Local prerequisites and emulation instructions](engineering.md#arm64-node-roles).

- **Paths.** On a pull request a job also skips when the diff cannot reach it: a
  short run of a docs-only change holds `preflight`, `template-tests`, `lint` and
  `gitleaks` only.
  "Affected packages" are the changed packages and those that import them. A
  change that the selection cannot place runs every package.
- **Docs-only push.** A push to main that changes documentation only runs only
  the docs checks: `preflight`, `template-tests` and `lint`, which there runs no
  toolchain stage. Every other suite skips.
- **Proof.** A `merge_group` run skips a job that already passed in full on the
  same tree in the pull request's run. A job that ran on a selection is never
  such a proof, and `template-tests`, `lint-secure-analyzer`, `lint-vet`,
  `gitleaks` and `containerruntime-integration` always run. A push to main skips every suite but
  `preflight` and `template-tests` when the `merge_group` run of the same commit passed.

## Integration-tagged tests outside `test/integration`

The integration tag drops each package's `!integration` unit files, which the
race shards already run, and keeps its integration-only files.

| Package | CI job |
|---|---|
| `cmd/quicbaas` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/api/grpc` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/backup` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/cache` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/sdlc` | None yet. Its integration-only tests are not confirmed to pass under the full tag set (#3438). Some of them fail, and its live forge tests need forge credentials. |
| `pkg/server` | None yet. Its integration-only tests are not confirmed to pass under the full tag set (#3438). |
| `pkg/storage/file` | None yet. Its integration-only tests are not confirmed to pass under the full tag set (#3438). |
| `pkg/storage/memory` | None yet. Its integration-only tests are not confirmed to pass under the full tag set (#3438). |
| `pkg/watch` | None yet. Its integration-only tests are not confirmed to pass under the full tag set (#3438). |
| `test/benchmark` | None yet. Its integration-only tests are not confirmed to pass under the full tag set (#3438). |
| `cmd/quicbaasd` | ci.yml `integration`, shard `rest1-2` (the compose command's `CMD_E2E_PKGS`) |
| `internal/containerruntime` | ci.yml and nightly `containerruntime-integration` (`make integration-test-containerruntime`). It needs a privileged container, a local registry and cgo, so it runs on a hosted runner and not in the integration image, which builds with `CGO_ENABLED=0`. |

`INTEGRATION_TAGGED_PKGS` in the Makefile lists the packages that the
`unit-pass-integration-tagged` leg runs.

## `test/integration` packages outside the shards

The shards run `go test -tags "integration $INTEGRATION_BUILD_TAGS"`, without
`rag` and `gpu`, and with `CGO_ENABLED=0`. A package whose files need any other
tag does not compile in a shard, so no shard runs it.

| Package | CI job, or why none |
|---|---|
| `test/integration/seal` | Shard `rest1-1` runs the files tagged only `integration`. The `awskms`, `pkcs11`, `tpm2` and `vault` files need emulators or SoftHSM2 and swtpm (`make integration-test-seal`, `make integration-test-seal-hardware`), and no CI job starts those. |
| `test/integration/tenantbarrier` | Nightly `tenantbarrier-integration` (`make integration-test-tenantbarrier`). It needs the seal-enabled harness (`docker-compose.seal.yml`), so the shards drop it. |
| `test/integration/agent` | None. It needs an Ollama model backend (`make integration-test-agent`). The shards run the Ollama phase only with `QUICBAAS_TEST_OLLAMA`, which no CI job sets. |
| `test/integration/agents` | None. It needs host OIDC credentials for real agents (`make integration-test-agents`), and CI holds no credentials. |
| `test/integration/orchestration`, `test/integration/rag` | None. They need an Ollama model backend (`make integration-test-orchestration`, `make integration-test-rag`) and run in the Ollama phase only. |
| `test/integration/cli` | Shards `cli-1` to `cli-7`, except three files that need Ollama: `embedding_test.go`, `ollama_test.go` and `orchestrator_inference_ollama_test.go`. |
| `test/integration/cluster` | Shard `core-1`, except the `deployment_proof` file (nightly `deployment-proof`), the `scheduler_proof` file (`make integration-test-cluster-scheduler`, no CI job), and `cross_node_token_test.go` and `multiprotocol_test.go`, whose build constraint names a `grpc` tag that no make target sets. |
| `test/integration/cache` | Shard `rest1-1`, except the `l2_redis` file, which needs Redis (`make integration-test-cache-redis`, no CI job). |
| `test/integration/mcp` | Shard `rest1-2`, except the `ollama` file, which no CI job compiles. |
| `test/integration/node-package` | Shard `rest1-2` compiles it, but its first-start tests skip there: they need Docker and a daemon with a simulated TPM (`make integration-test-node-package`). |
| `test/integration/fleet_runtime` | None. It needs an Ollama model, qwen3:1.7b (`make integration-test-fleet-runtime`). |
| `test/integration/containerruntime` | ci.yml and nightly `containerruntime-integration` (`make integration-test-containerruntime`). It needs cgo and a privileged container with a local registry, so the shards drop it. The package holds the compose file of that job and tests of its own; the job also runs the root-only `TestStorageLayerCommitter_` and `TestBuildImage_` tests of `internal/containerruntime`. |
| `test/integration/kubernetes-cri` | ci.yml `containerruntime-integration` (`make integration-test-kubernetes-cri`), as a second step after the container runtime tests; nightly does not run it. It needs cgo and a privileged container, so the shards drop it. |
| `test/integration/signalbridge` | Shard `rest1-2` compiles it, but its tests skip there: they need the go-signal stack (`make integration-test-signalbridge`), which no CI job starts. |
| `test/integration/orchestration_gpu` | None. It needs an NVIDIA GPU and Ollama (`make integration-test-orchestration-gpu`). |

## Go SDK suites

| Suite | CI job, or why none |
|---|---|
| `sdk/go/test/integration` | Nightly `sdk-go-integration` (`make integration-test-sdk-go`). It needs a running server. |
| `sdk/go/test/mock` | ci.yml `unit-pass`, leg `test-sdk-go`. The suite needs no tag and no server. |

## Make targets that no gating job calls

| Target | Why no gating job calls it |
|---|---|
| `make test-desktop` | The Wails bindings need the webkit2gtk development libraries, which the toolchain image lacks. `make check-build-tags` reports the `desktop` constraint as compiled by no CI job. |
| `make test-fips` | `make test-fips-conformance` covers it: the same `./pkg/fips/...`, under the stricter `GODEBUG=fips140=only`; no CI job runs either. |
| `make test-fips-conformance` | No CI job runs it. Nightly `fips` runs `make test-fips-shard`. |
| `make test-fips-gate` | Nightly `fips` runs `make test-fips-shard`, which tests all of `FIPS_PKGS` without `FIPS_EXCLUDE`. No push runs the gate yet: a ci.yml job for it waits on #2846. |
| `make interop-test` | Each leg runs an external implementation in Docker. No gating job runs these legs. |
| `make integration-test-sdk-js` | It needs Node and a standalone server in Docker. |
| `make test-minimal`, `test-standard`, `test-lean` | The `unit-pass-minimal`, `unit-pass-standard` and `unit-pass-lean` legs run the packages whose test binary differs from the race run. The unfiltered pass would repeat the race shards. |
| `make test-all-tags` | It is the three passes above plus `make test` and `make test-desktop`. |
| `make test-integration-tagged` | It runs `./pkg/...`, `./cmd/...` and `./internal/...` with the integration tag alone. `unit-pass-integration-tagged` runs the four packages in `INTEGRATION_TAGGED_PKGS`, under the full test tag set. |

### The other `integration-test-*` targets

- **Packages the shards already run, under a narrower filter:**
  `account`, `agent-catalog`, `attestation`, `backup`, `barrier`, `durability`,
  `fleet-enrollment`, `iac-contract`, `iam`, `init`, `kubernetes-build-tag`,
  `login`, `multiprotocol`, `ociregistry`, `placement`, `plugin-ingress`,
  `plugin-namespace`, `quicbaasd`, `registry`, `services`, `session-attach`,
  `state-backend`, `timeseries` and `cluster-membership`. Each target is a local shortcut to
  part of what the integration shards run.
- **Cluster stacks:** `cluster`, `cluster-scheduler` and `cluster-failover`
  each start a three-node compose cluster. Nightly `deployment-proof` runs
  `cluster-failover`.
- **Model backends:** `rag`, `orchestration`, `orchestrator`, `ollama-cpu` and
  `ollama-gpu` need Ollama.
- **Live services and credentials:** `forge-gitea` and `forge-github` need
  forge credentials (`FORGE_ITEST_*`, `GITHUB_ITEST_*`). `minikube*` needs a
  Minikube cluster. `cache-redis` needs Redis in Docker. `merge-result` needs
  real git in a container. `storage-file` runs `pkg/storage/file`, whose
  integration-only tests no CI job runs yet.

- **Suites a unit-pass leg already runs:** `plugin-kit` (`test-tooling` and
  `test-sdk-go`).

## FIPS coverage by build tag

Nightly `fips` (`make test-fips-shard`) runs `FIPS_PKGS` (`./...`) with no
build tags. The tests gated on `rest`, `mcp` and `rag` therefore never run
under `GODEBUG=fips140=only`.

`make test-fips-gate` leaves out the packages that `FIPS_EXCLUDE` lists. The
list is empty. The target fails on an entry that names no package.
