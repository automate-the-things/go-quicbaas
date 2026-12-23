# Plugin revocation

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A signed deny list in the store names publishers, package digests and version ranges. It is enforced at the node agent and at the extension host, and one verb disables a plugin across the fleet.

## Acceptance

This feature is done when all of the following hold.

A denied publisher, digest or version is refused at the next launch on every node, its running instances are stopped by policy and its surface stops being served; one verb disables a plugin fleet-wide

A tenant can always disable a plugin in its own tenant

Seam: go-xkms `publisher-identity` (a revoked publisher certificate refuses every package it signed from that time)

Depends on `plugin-admission` and `plugin-lifecycle`
