# Kubernetes build tag

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

One shared build tag, `kubernetes`, gates every Kubernetes-specific part of go-quicbaas: the CRI endpoint and its adapters. It is off by default; without it each gated entry point is a stub that returns a descriptive error. The unit model, key release, policy, image encryption and the SDN attachment are never behind it.

## Acceptance

The CRI endpoint and every Kubernetes adapter compile only under the shared build tag `kubernetes`, off by default; without the tag a stub returns a descriptive error and no `k8s.io` module is linked; the unit model, key release, policy and image encryption are never behind the tag
