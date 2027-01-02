# Traffic inspection

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-24
> Conflicts with this document are defects. Fix them here first.

## Scope

Planned: no code of it is in this repository yet, and no outbound TLS is inspected. This folder is the contract it is to be built to.

A tenant can see inside its own outbound TLS. Inspection is off by default. Only the tenant's administrator turns it on, for that tenant, and ends it at any time; the operator cannot require it and sees counts, never a record. The inspecting point checks the real host's certificate, answers the workload with a certificate minted under the tenant's own inspection authority, applies rules by method and path, writes a record and hands the traffic to the detection engines the tenant chose. The contract is [engineering.md](engineering.md).

## Acceptance

The acceptance is the row `traffic-inspection` in [SPEC.md](../SPEC.md).

Plan: [plans/4020.md](../plans/4020.md)
