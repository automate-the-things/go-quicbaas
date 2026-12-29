# Plugin data

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned: nothing on this page is on main yet. Only the prefix `ext/` is reserved ([Plugin namespace](../plugin-namespace/README.md)).

## Scope

A plugin's data lives in the enabling tenant's store, under the tenant's key, in namespaces that belong to the plugin. It reaches them only through the host API under its own identity: never a store handle, a file or a Raft group.

## Acceptance

This feature is done when all of the following hold.

A plugin reads and writes only its own namespaces (`ext/<id>/`) in the enabling tenant's store and object storage and uses only its own key ring; a test shows it refused every other namespace and key

A tenant's plugin data is destroyed by that tenant's own act. Disabling keeps it. Removing the plugin from the tenant starts the retention its manifest states: until it ends the tenant can export the data or enable the plugin again; then the key ring is destroyed and the namespaces removed. The operator's uninstall is refused while any tenant has the plugin enabled or is inside its retention

It reaches them through the ordinary data and key APIs under its role, which is confined to that prefix; it opens no database file and has no storage path. The data is encrypted under the tenant's key and follows the tenant's backup, export and deletion with no plugin code. Core data is reached only through an API permission in the grant; storage, key and object quotas are set per namespace

Seams: go-qrdb `namespace-scoped-grants`; go-xkms `key-ring-namespaces`

Depends on `plugin-capabilities`

Plan: [plans/3565.md](../plans/3565.md)
