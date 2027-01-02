# Service scale

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3534](../plans/3534.md).

## Scope

Lifts the one-replica limit of [services](../service-plane/architecture.md#services-and-lifecycle-verbs). A service's scale is a replica count, or one instance per node over a node selector; its instances form one placement group in the placement engine. Stable identity gives ordinal names, per-instance volumes and ordered rollout. Rolling update is a further strategy on the one `Strategy` interface, never a second controller.

## On main

- The manifest of `pkg/serviceplane` carries `scale` (`replicas`, `perNode`, `stableIdentity`, `minAvailable`) and `rollout` (`strategy`, `maxSurge`, `maxUnavailable`).
- The plane serves one replica with the `ab-switch` strategy. It refuses every other value with an error that says the field is not served yet.

## Acceptance

This feature is done when all of the following hold.

A service runs its declared replica count, or one instance per node matching a node selector, and keeps it through node loss; a service with stable identity gives ordinal names and per-instance volumes and rolls in order; a minimum available is honoured during drain and rollout; a rolling strategy bounds surge and unavailable instances
