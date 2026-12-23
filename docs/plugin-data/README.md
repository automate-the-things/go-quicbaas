# Plugin data

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A plugin's data lives in the enabling tenant's store, under the tenant's key, in namespaces that belong to the plugin. It reaches them only through the host API under its own identity: never a store handle, a file or a Raft group.

## Acceptance

This feature is done when all of the following hold.

A plugin reads and writes only its own namespaces (`ext/<id>/`) in the enabling tenant's store and object storage and uses only its own key ring; a test shows it refused every other namespace and key; uninstall destroys the key ring and the namespaces

It reaches them through the ordinary data and key APIs under its role, which is confined to that prefix; it opens no database file and has no storage path. The data is encrypted under the tenant's key and follows the tenant's backup, export and deletion with no plugin code. Core data is reached only through an API permission in the grant; storage, key and object quotas are set per namespace

Seams: go-qrdb `namespace-scoped-grants`; go-xkms `key-ring-namespaces`

Depends on `plugin-capabilities`
