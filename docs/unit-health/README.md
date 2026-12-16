# Unit health

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Probes and restart policy for unit containers. Readiness gates registration in the service registry and membership of the service address; liveness and startup probes drive restart or replacement by the rollout controller.

## Acceptance

Liveness, readiness and startup probes run per container; an unready instance leaves the service registry and the service address; a failed instance is restarted or replaced as its restart policy says
