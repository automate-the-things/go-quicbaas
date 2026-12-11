# Unit composition

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Lifts the one-container limit of `services` and `container-runtime`. A unit is one sandbox (one address, one identity, one network namespace) holding an ordered list of containers with roles `init`, `main` and `sidecar`. Every container start is measured into the node measurement log as `measured-launch` measures a single container today.

## Acceptance

A unit runs its `init` containers in order to completion, then its `main` and `sidecar` containers in one sandbox sharing its network and declared volumes; each container start is a separate measured launch
