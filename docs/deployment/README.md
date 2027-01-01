# Deployment

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

How a go-quicbaas cluster is created: one command renders the `node` module (`node-package`) for each node, starts the 3-node Raft cluster from a signed seed (`seed`), and can wipe and re-create it. A node is a local QEMU/KVM guest or a cloud instance; the command is the same. go-quicbaas is not deployed on Kubernetes: Kubernetes workloads run on the platform through the unit rows, and the Kubernetes manifests of go-quicbaas itself are removed with this row.

## Acceptance

One command creates, wipes and re-creates the 3-node Raft cluster from the `node` module (`node-package`) and a signed seed (`seed`); every node runs one go-quicbaas tag; formation, smoke and leader failover pass on that tag in CI

The deployment CA and every certificate under it are regenerated on each wipe during development; clients take the new CA bundle from the command's outputs

A production checklist for hardware, limits, monitoring and tuning ([production-checklist.md](production-checklist.md))

The Kubernetes manifests, their guide, their tests and the `kubernetes` discovery value are removed in the change that implements this row; the list below is that change's removal set

## Removed with this row

The change that implements this row removes all of the following together, with a `### Removed` changelog entry under `deployment`. None of it is removed by a documentation change, because the tests and the flag are compiled code.

| What | Where |
|---|---|
| The Kubernetes manifests | `deployments/kubernetes/` (every file) |
| The Kubernetes guide | `docs/deployment/kubernetes.md` |
| The manifest and guide tests | `cmd/quicbaasd/kubernetes_config_test.go`; `test/buildgates/kubernetes_test.go`; `TestHealthPath_KubernetesProbesHitServedRoutes` in `pkg/api/rest/health_paths_test.go`; the Kubernetes mention in the `probeRouteFiles` comment of `test/buildgates/image_tags_test.go` |
| The `kubernetes` discovery value | The `--discovery` flag description, help text and example in `cmd/quicbaasd/main.go`; the `kubernetes` entry of `discoveryMethodMap` in `pkg/server/qrdb_node.go` and its test row in `pkg/server/qrdb_node_test.go`; `TestRunNode_KubernetesDiscovery` and the flag case in `cmd/quicbaasd/main_test.go`; the comment in `pkg/server/interfaces.go` |
| The `KubeConfig` configuration field | `pkg/config/config.go` (`kube_config`), and `kubernetes` in the `DiscoveryConfig.Type` comment |
| Make targets | `integration-test-minikube`, `integration-test-minikube-cleanup`, `integration-test-minikube-full-cleanup`; the `deploy-dev`, `deploy-staging` and `deploy-prod` targets that call `kubectl` |
| Workflow references | The comment in `.github/workflows/ci.yml` that names `docs/deployment/kubernetes.md` |
| CLI help | The Kubernetes `initContainers` example in `quicbaas secrets fetch --help` (`cmd/quicbaas/secrets.go`) |
| Documentation | `kubectl apply -f deployments/kubernetes/` in `README.md`; `kubernetes` among the discovery values in `docs/multiprotocol-api/cli.md`; the Kubernetes sections of `docs/cluster/architecture.md`, `docs/cluster/engineering.md`, `docs/observability/engineering.md`, `docs/secrets/architecture.md`, `docs/secrets/engineering.md` and `docs/security-hardening/engineering.md`; `cert-manager` in `production-checklist.md` |

Kept: the 3-node formation, smoke and failover proof (`test/integration/cluster/deployment_proof_test.go`, `test/integration/docker-compose.cluster.yml`), the production-checklist gate, and the `--auth k8s` mode of `quicbaas secrets`, which authenticates a client that runs in a Kubernetes cluster and is not a deployment of go-quicbaas.
