# Deployment

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

How a go-quicbaas cluster is created: one command renders the `node` module (`node-package`) for each node, starts the 3-node Raft cluster from a signed seed (`seed`), and can wipe and re-create it. A node is a local QEMU/KVM guest or a cloud instance; the command is the same. The Kubernetes deployment of go-quicbaas stays: a cluster someone else runs is among the nodes and the network go-quicbaas is given. Kubernetes workloads run on the platform through the unit rows.

## Acceptance

One command creates, wipes and re-creates the 3-node Raft cluster from the `node` module (`node-package`) and a signed seed (`seed`); every node runs one go-quicbaas tag; formation, smoke and leader failover pass on that tag in CI

The deployment CA and every certificate under it are regenerated on each wipe during development; clients take the new CA bundle from the command's outputs

A production checklist for hardware, limits, monitoring and tuning ([production-checklist.md](production-checklist.md))

The Kubernetes deployment stays: its manifests, their guide, their tests and the `kubernetes` discovery value are kept

## The Kubernetes deployment

Kept, and changed only as the product changes:

| What | Where |
|---|---|
| The Kubernetes manifests | `deployments/kubernetes/` |
| The Kubernetes guide | [kubernetes.md](kubernetes.md) |
| The manifest and guide tests | `cmd/quicbaasd/kubernetes_config_test.go`; `test/buildgates/kubernetes_test.go`; `TestHealthPath_KubernetesProbesHitServedRoutes` in `pkg/api/rest/health_paths_test.go` |
| The `kubernetes` discovery value | The `--discovery` flag of `quicbaasd`; `discoveryMethodMap` in `pkg/server/qrdb_node.go` |
| The `KubeConfig` configuration field | `pkg/config/config.go` (`kube_config`) |
| Make targets | `integration-test-minikube`, `integration-test-minikube-cleanup`, `integration-test-minikube-full-cleanup`; `deploy-dev`, `deploy-staging` and `deploy-prod` |

Also kept: the 3-node formation, smoke and failover proof (`test/integration/cluster/deployment_proof_test.go`, `test/integration/docker-compose.cluster.yml`), the production-checklist gate, and the `--auth k8s` mode of `quicbaas secrets`, which authenticates a client that runs in a Kubernetes cluster.
