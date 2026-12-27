# Plugin revocation

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A signed deny list in the store names publishers, package digests and version ranges. It is enforced at the node agent and at the extension host. Disabling a plugin for the whole deployment is a hold through go-qrdb `holds`, with a source and a reason. The slices are in [plans/3569.md](../plans/3569.md).

## Acceptance

This feature is done when all of the following hold.

A denied publisher, digest or version is refused at the next launch on every node, its running instances are stopped by policy and its surface stops being served

Disabling a plugin for the whole deployment is a hold: the plugin is a kind of target of go-qrdb `holds`, the operator's verb places a hold with a source and a typed reason, and only that source lifts it; a held plugin answers `extension disabled` everywhere, its instances stop and its data stays. The deny list is a revocation and is not lifted

A tenant can always disable a plugin in its own tenant

Seams: go-xkms `publisher-identity` (a revoked publisher certificate refuses every package it signed from that time); go-qrdb `holds`

Depends on `plugin-admission` and `plugin-lifecycle`
