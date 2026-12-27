# Unit health

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet. Plan: [3536](../plans/3536.md).

## Scope

Probes and restart policy for unit containers. Readiness gates registration in the service registry and membership of the service address; liveness and startup probes drive restart or replacement by the rollout controller.

## Acceptance

This feature is done when all of the following hold.

Liveness, readiness and startup probes run per container; an unready instance leaves the service registry and the service address; a failed instance is restarted or replaced as its restart policy says
