# Unit composition

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists. Plan: [3535](../plans/3535.md).

## Scope

Lifts the one-container limit of `services` and `container-runtime`. A unit is one sandbox (one address, one identity, one network namespace) holding an ordered list of containers with roles `init`, `main` and `sidecar`. Every container start is measured into the node measurement log as a single container is measured.

## On main

- The manifest of `pkg/serviceplane` carries a list of containers, each with the role `main`, `init` or `sidecar`.
- On a container engine that provides sandboxes, the launcher creates one sandbox for the unit, runs the `init` containers in manifest order, each to exit 0 and all within ten minutes, then starts the `sidecar` containers and then the `main` containers. All of them share the sandbox's network and the unit's volumes. A step that fails undoes the launch.
- On an engine that provides none, the launcher starts a manifest with exactly one `main` container and refuses any other. The node's default engine, which drives the Docker or Podman command line, provides none.
- On a node with measured launch, every container start, `init` included, is a measured launch of its own.

## Acceptance

This feature is done when all of the following hold.

A unit runs its `init` containers in order to completion, then its `main` and `sidecar` containers in one sandbox sharing its network and declared volumes; each container start is a separate measured launch
