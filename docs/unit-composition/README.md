# Unit composition

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3535](../plans/3535.md).

## Scope

Lifts the one-container limit of `services` and `container-runtime`. A unit is one sandbox (one address, one identity, one network namespace) holding an ordered list of containers with roles `init`, `main` and `sidecar`. Every container start is measured into the node measurement log as a single container is measured.

## On main

- The manifest of `pkg/serviceplane` carries a list of containers, each with the role `main`, `init` or `sidecar`.
- The launcher starts a manifest with exactly one `main` container and refuses any other.

## Acceptance

This feature is done when all of the following hold.

A unit runs its `init` containers in order to completion, then its `main` and `sidecar` containers in one sandbox sharing its network and declared volumes; each container start is a separate measured launch
