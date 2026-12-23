# Service scale

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Lifts the one-replica limit of `services`. A service's scale is a replica count, or one instance per node over a node selector; its instances form one placement group in the placement engine. Stable identity gives ordinal names, per-instance volumes and ordered rollout. Rolling update is a further strategy on the one `Strategy` interface, never a second controller.

## Acceptance

A service runs its declared replica count, or one instance per node matching a node selector, and keeps it through node loss; a service with stable identity gives ordinal names and per-instance volumes and rolls in order; a minimum available is honoured during drain and rollout; a rolling strategy bounds surge and unavailable instances
