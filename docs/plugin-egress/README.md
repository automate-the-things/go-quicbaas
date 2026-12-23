# Plugin egress

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A plugin sends nothing out unless its manifest named the destination and an operator approved it. The instance has no network of its own; the host carries each approved outbound call and refuses the rest.

## Acceptance

This feature is done when all of the following hold.

A plugin instance has no network interface. It reaches an outside host only through the host's egress path on the plugin channel, and only a host and port that its manifest lists and an operator approved at install; every other destination, each address of the node and of the cluster included, is refused with a typed error and audited. A wider list in an upgrade holds the upgrade until it is approved

The approved list is bound as a signed policy document (`service-policy`), default deny

Acceptance: a test shows a listed host reached, and an unlisted host, a listed host on another port, a cluster address and a name that resolves to a private address each refused

Depends on `plugin-manifest`, `plugin-host` and `plugin-capabilities`
