# Kubernetes CRI

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

The Kubernetes Container Runtime Interface served by the node agent, so an unmodified upstream kubelet starts every container as a unit container under the tenant's signed launch policy. Sandboxes attach to the SDN directly; there is no CNI plugin and no kube-proxy. Built only under the `kubernetes` build tag. This row makes no Kubernetes conformance claim.

## Acceptance

The node agent serves the Kubernetes CRI runtime and image services over its runtime: sandboxes attached to the SDN, each container a measured launch under launch policy, the pull of `image-encryption`, and exec, attach and port-forward gated by policy; an upstream kubelet pointed at it passes the upstream CRI validation suite (`critest`)
