# CI coverage of the test suites

> **Status: REFERENCE** · Last verified: 2026-12-27

This page lists the test suites that the default gating runs do not reach:
the race shards (`make coverage-shard`), the unit-pass legs (`UNIT_PASSES`)
and the integration shards (`test/integration/shard_packages.sh`). For
each suite it names the CI job that runs it, or says why no CI job runs it.
`test/buildgates/ci_integration_tagged_test.go` fails when a package outside
`test/integration` gains integration-only tests that no CI job runs and that
this page does not name. `test/buildgates/ci_make_targets_test.go` fails when a
`make` test target is neither called by a workflow nor listed here with a
reason.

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
| ARM64 node roles (`arm-node-roles`) | No | Yes | Yes | Yes | No |
| Secrets in the diff (`gitleaks`) | Yes | Yes | Yes | No | No |
| FIPS, tenant barrier, Go SDK integration, three-node deployment proof, the state backend and node package make targets, scans (`nightly.yml`) | No | No | No | No | Yes |

- **ARM64 node roles.** On GitHub, `arm-node-roles` builds and runs the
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
  `gitleaks`, `containerruntime-integration` and `arm-node-roles` always run. A push to main skips every suite but
  `preflight` and `template-tests` when the `merge_group` run of the same commit passed.

Nightly runs two suites through their own make targets. The state backend tests
also run in their integration shard, wherever the `integration` row above says
"Yes": on a `ci:full` pull request, in the merge queue and on a push to main.
For the node package the table names the shard that holds the package. A short
pull request run holds neither suite.

| Suite | Nightly job | Integration shard |
|---|---|---|
| `test/integration/state-backend` | `state-backend-integration` (`make integration-test-state-backend`). It starts the integration stack in Docker. | `rest2-1` |
| `test/integration/node-package` | `node-package-integration` (`make integration-test-node-package`). It runs on the runner itself and needs Docker with buildx, OpenTofu and a simulated TPM. | `rest1-2` |

## Integration-tagged tests outside `test/integration`

The integration tag drops each package's `!integration` unit files, which the
race shards already run, and keeps its integration-only files.

| Package | CI job |
|---|---|
| `cmd/quicbaas` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/api/grpc` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/backup` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/cache` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/sdlc` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged`. It skips the live forge tests (`INTEGRATION_TAGGED_SKIP`), which need a forge and its credentials. |
| `pkg/server` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/storage/file` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/storage/memory` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `pkg/watch` | ci.yml `unit-pass`, leg `unit-pass-integration-tagged` |
| `test/benchmark` | None. It holds benchmarks and no test. |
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
| `rag` tests of `sdk/go/transport/embedded` and `sdk/go/transport/grpc`, `mcp rag` tests of `sdk/go/transport/mcp` | ci.yml `unit-pass`, leg `test-sdk-go`, in tagged passes of their own: the leg's general pass sets no tag and does not build them. |

## Make targets that no workflow calls

This table lists every `test*`, `integration-test*`, `interop-test*` and
`perf-test*` target that no workflow calls. A row goes away when a workflow
starts to call its target.

| Target | Why no workflow calls it |
|---|---|
| `make test-unit`, `make test-integration`, `make test-all` | Aliases or combinations of `make test` and `make integration-test`, which CI runs. |
| `make test-verbose`, `make test-docker` | The whole module with verbose output, or in a container. The race shards run the same unit tests. |
| `make test-minimal`, `make test-standard`, `make test-lean` | The `unit-pass-minimal`, `unit-pass-standard` and `unit-pass-lean` legs run the packages whose test binary differs from the race run. The unfiltered pass would repeat the race shards. |
| `make test-all-tags` | It is the three passes above plus `make test` and `make test-desktop`. |
| `make test-desktop` | The Wails bindings need the webkit2gtk development libraries, which the toolchain image lacks. `make check-build-tags` reports the `desktop` constraint as compiled by no CI job. |
| `make test-fips`, `make test-fips-conformance` | Subsets of the packages that nightly `fips` (`make test-fips-shard`) tests under `GODEBUG=fips140=only`. |
| `make test-fips-gate` | Nightly `fips` runs `make test-fips-shard` over the same packages with more build tags. A required ci.yml job for the gate waits on #2846. |
| `make test-integration-tagged` | It runs `./pkg/...`, `./cmd/...` and `./internal/...` with the integration tag alone. The `unit-pass-integration-tagged` leg runs the packages in `INTEGRATION_TAGGED_PKGS` under the full test tag set. |
| `make test-account`, `make test-acp`, `make test-attestation`, `make test-containerruntime`, `make test-cri`, `make test-dynamic-secrets`, `make test-embedding`, `make test-fleet`, `make test-fleet-placement`, `make test-iam`, `make test-kvstore`, `make test-ollama`, `make test-placement`, `make test-prompts`, `make test-rag`, `make test-registry`, `make test-sdlc`, `make test-secrets-resolver`, `make test-storage-file`, `make test-triage`, `make test-uicontract`, `make test-vector-autoindex`, `make test-vector-compaction`, `make test-vector-distributed`, `make test-vector-filter`, `make test-vector-gpu` | Local shortcuts to one feature. The race shards run the same packages under `./pkg`, `./cmd` and `./internal`, and the `test-sdk-go` leg runs the Go SDK ones. |
| `make test-iam-coverage`, `make test-ollama-coverage`, `make test-rag-coverage`, `make test-sdk-go-coverage`, `make test-sdk-go-coverage-html` | Local coverage reports of tests that the race shards and the `test-sdk-go` leg run. |
| `make test-hnsw-distance`, `make test-vector-bloom`, `make test-vector-quantization`, `make test-vector-scalar-index` | They run no test here: the code and its tests moved to go-qrdb. |
| `make test-npu-sidecar` | A gap: the Python tests of the NPU sidecar need no device, but no CI job installs their virtual environment. |
| `make test-npu-sidecar-device` | It needs OpenVINO and an Intel NPU. |
| `make test-worker-image` | It builds the worker image in Docker and probes it. The `test-software-factory-worker` leg runs the unit tests of the package without a container engine. |
| `make interop-test`, `make interop-test-oidc`, `make interop-test-http3`, `make interop-test-grpc`, `make interop-test-mcp` | Each leg runs an external implementation in Docker, and no CI job starts one. |
| `make perf-test`, `make perf-test-quick`, `make perf-test-all` | Benchmarks. They assert nothing, and shared runners give no stable numbers. |
| `make integration-test-account`, `make integration-test-agent-catalog`, `make integration-test-attestation`, `make integration-test-backup`, `make integration-test-barrier`, `make integration-test-durability`, `make integration-test-fleet-enrollment`, `make integration-test-fleet-node-enrolment`, `make integration-test-iac-contract`, `make integration-test-iam`, `make integration-test-init`, `make integration-test-kubernetes-build-tag`, `make integration-test-login`, `make integration-test-multiprotocol`, `make integration-test-ociregistry`, `make integration-test-placement`, `make integration-test-plugin-ingress`, `make integration-test-plugin-namespace`, `make integration-test-quicbaasd`, `make integration-test-registry`, `make integration-test-services`, `make integration-test-session-attach`, `make integration-test-timeseries` | Local shortcuts to part of what the integration shards run. |
| `make integration-test-storage-file` | The `unit-pass-integration-tagged` leg runs `pkg/storage/file`. |
| `make integration-test-merge-result` | The `unit-pass-integration-tagged` leg runs the same `pkg/sdlc` tests in the toolchain image. |
| `make integration-test-plugin-kit` | The `test-tooling` and `test-sdk-go` legs run the same packages. The protoc check skips there when the image has no `protoc`. |
| `make integration-test-sdk-go-mock` | The `test-sdk-go` leg runs the mock suite, and nightly `sdk-go-integration` runs the integration suite against a server. |
| `make integration-test-sdk-js`, `make integration-test-sdk` | The JavaScript suite needs Node and a standalone server in Docker. The second target adds `make integration-test-sdk-go`, which nightly runs. |
| `make integration-test-cluster`, `make integration-test-cluster-membership`, `make integration-test-cluster-scheduler` | Each needs its own multi-node compose cluster. The dynamic-membership test skips in the shards, which start no fourth node. Nightly runs `make integration-test-cluster-failover`. |
| `make integration-test-cache-redis` | It needs Redis in Docker. |
| `make integration-test-seal`, `make integration-test-seal-hardware` | They need KMS and Vault emulators, or SoftHSM2 and swtpm. |
| `make integration-test-signalbridge` | It needs the go-signal stack. |
| `make integration-test-agent`, `make integration-test-fleet-runtime`, `make integration-test-ollama-cpu`, `make integration-test-orchestration`, `make integration-test-orchestrator`, `make integration-test-rag` | They need an Ollama model backend. |
| `make integration-test-ollama-gpu`, `make integration-test-orchestration-gpu` | They need an NVIDIA GPU and Ollama. |
| `make integration-test-agents` | It needs host OIDC credentials for real agents, and CI holds no credentials. |
| `make integration-test-forge-gitea`, `make integration-test-forge-github` | They need a live forge and its credentials (`FORGE_ITEST_*`, `GITHUB_ITEST_*`). |
| `make integration-test-minikube`, `make integration-test-minikube-cleanup`, `make integration-test-minikube-full-cleanup` | They need a Minikube cluster. The last two only remove it. |

## FIPS coverage by build tag

Nightly `fips` (`make test-fips-shard`) runs `FIPS_PKGS` (`./...`) under
`GODEBUG=fips140=only` with the unit-test tag set (`FIPS_TEST_TAGS`), so the
tests gated on `rest`, `mcp` and `rag` run there. Two tags stay out, because
their tests reach an operation that the Go Cryptographic Module refuses:

- `tpm_simulator`: the TPM reference protocol encrypts parameters with AES-CFB.
- `quicbaas_signal`: `pkg/signal` calls HKDF with a key shorter than 112 bits.

`make test-fips-gate` runs the same packages with no build tags, minus
`FIPS_EXCLUDE`, which is empty. It fails on an entry that names no package.
