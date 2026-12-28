# Deployment

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-23
> Conflicts with this document are defects. Fix them here first.

## Scope

How a go-quicbaas node and a 3-node Raft cluster are configured, deployed and upgraded.

| Page | What it holds |
|---|---|
| [configuration.md](configuration.md) | Every configuration key, its type, default and environment variable |
| [upgrade.md](upgrade.md) | Moving a node and a cluster to a newer release |
| [kubernetes.md](kubernetes.md) | The Kubernetes manifests and how to run them |
| [production-checklist.md](production-checklist.md) | Hardware, limits, monitoring and tuning before going live |
| [`configs/README.md`](../../configs/README.md) | The example configuration files and Docker Compose files |

## Acceptance

One command creates, wipes and re-creates the 3-node Raft cluster from the `node` module (`node-package`) and a signed seed (`seed`); every node runs one go-quicbaas tag; formation, smoke and leader failover pass on that tag in CI. **Planned:** the repository has no such command and no `node` module yet. A cluster is formed today from three `quicbaasd node` processes, under Docker Compose (`test/integration/docker-compose.cluster.yml`) or Kubernetes.

The deployment CA and every certificate under it are regenerated on each wipe during development; clients take the new CA bundle from the command's outputs. **Planned**, with the command.

A production checklist for hardware, limits, monitoring and tuning ([production-checklist.md](production-checklist.md)).

The Kubernetes deployment stays: its manifests, their guide, their tests and the `kubernetes` discovery value are kept.

## The Kubernetes deployment

| What | Where |
|---|---|
| The Kubernetes manifests | `deployments/kubernetes/` |
| The Kubernetes guide | [kubernetes.md](kubernetes.md) |
| The manifest and guide tests | `cmd/quicbaasd/kubernetes_config_test.go`; `test/buildgates/kubernetes_test.go`; `TestHealthPath_KubernetesProbesHitServedRoutes` in `pkg/api/rest/health_paths_test.go` |
| The `kubernetes` discovery value | The `--discovery` flag of `quicbaasd node` (`multicast`, `static`, `dns`, `kubernetes`; `kubernetes` uses the static peer list); `discoveryMethodMap` in `pkg/server/qrdb_node.go` |
| The `KubeConfig` configuration field | `pkg/config/config.go` (`kube_config`) |
| Make targets | `integration-test-minikube`, `integration-test-minikube-cleanup`, `integration-test-minikube-full-cleanup`. `deploy-dev`, `deploy-staging` and `deploy-prod` apply `deployments/kubernetes/dev/`, `staging/` and `prod/`, which the repository does not hold; use `kubectl apply -k deployments/kubernetes` |

Also kept: the 3-node formation, smoke and failover proof (`test/integration/cluster/deployment_proof_test.go`, `test/integration/docker-compose.cluster.yml`, `make integration-test-cluster` and `make integration-test-cluster-failover`), the production-checklist gate, and the `--auth k8s` mode of `quicbaas secrets`, which authenticates a client that runs in a Kubernetes cluster.
