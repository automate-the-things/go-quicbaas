# Plugin egress

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned: nothing on this page is on main yet. The `workload-network` policy document exists, without the peer form `host`.

## Scope

A plugin sends nothing out unless its manifest named the destination and an operator approved it. The instance has no network of its own; the host carries each approved outbound connection and refuses the rest. The contract is [plugin-host/engineering.md](../plugin-host/engineering.md) §10.

## Acceptance

This feature is done when all of the following hold.

A plugin instance has no network interface. It reaches an outside host only through the host's egress path on the plugin channel, and only a host and port that its manifest lists and an operator approved at install; every other destination, each address of the node and of the cluster included, is refused with a typed error and audited. A wider list in an upgrade holds the upgrade until it is approved

A manifest entry is an exact host or a pattern; under a pattern the tenant's administrator names the hosts at enable, in the tenant's signed grant, and the instance, serving that tenant, reaches only those

A listed host given by name is resolved by the host, never by the plugin, through go-xkms `validating-resolver`; an answer that fails validation is refused with a typed error. The host dials the address it checked

A name that resolves to a private address is refused unless the operator's admission policy names the address range for that package; loopback and link-local addresses, this node's and the cluster's are refused always

The approved list is bound as a signed policy document (`service-policy`): `workload-network` egress rules with the peer form `host`, default deny

The same egress path carries the outbound connections of every unit on a node with no platform (`unit-network`)

A connection is carried untouched unless the tenant turned inspection on for it (`traffic-inspection`); every connection has a record of its host, port, bytes and duration; the operator's ceiling may carry a deny list, which wins over every allow

Acceptance: a test shows a listed host reached, and an unlisted host, a listed host on another port, a cluster address, a name that resolves to a private address and a host under a pattern that the tenant did not name each refused

Depends on `plugin-manifest`, `plugin-host` and `plugin-capabilities`

Plan: [plans/3813.md](../plans/3813.md)
