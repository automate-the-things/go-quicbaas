# Plugin namespace

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists. Plan: [3555](../plans/3555.md).

## Scope

The names a plugin may use are reserved before any plugin exists, so no built-in route, package, tool, permission, storage name or key name can later be found inside them. A guard test holds the line in both directions.

## On main

- `pkg/pluginns` holds the reservation table (`Reservations`), derives a plugin's names from its id (`Derive`) and refuses a core name inside a reservation (`ReservedNameError`) and a plugin name outside its own (`OutsideNamespaceError`).
- `Derive` also refuses an id of ours whose second label is that of a core proto package, such as `quicbaas.iam`, because the two would share a gRPC package prefix.
- `pkg/server/module_host.go` applies the table to a host module's name, gRPC packages, MCP tools, permissions and REST routes when the server is built. `pkg/serviceplane` refuses a manifest whose namespace begins `sys-` or `ext-`, unless its tenant is the system tenant.
- Guard tests check the built-in REST routes, gRPC packages, MCP tools, permissions and storage prefixes against the table.
- `make integration-test-plugin-namespace` runs its suite.
- Not on main: reading the publisher from a package's signature, since there is no package. No code outside the tests calls `Derive` or checks a plugin's declared names yet.

## Acceptance

This feature is done when all of the following hold.

Built-in routes, gRPC packages, MCP tools, permissions, storage and key names never fall inside the reserved plugin namespaces, and a plugin's never fall outside its own; a guard test fails the build on either

A plugin has one id on every surface. A plugin of ours is `<project>.<name>` (`quicbaas.okta`), the project names being reserved first labels; any other is its publisher's verified domain reversed, plus a name (`com.example.billing`). The publisher is read from the package's signature and never claimed by the plugin. Proto package: ours `<id>.v1`, any other `ext.<id>.v1`, a hyphen of the id written as an underscore; QUIC keys, MCP tools and default REST routes derive from the package, and an outside plugin's annotated REST path begins `/api/v1/ext/<id>/`. For every plugin: permissions `ext.<id>.<resource>`, the role `ext.<id>`, stored data and keys under `ext/<id>/`

Reserved: REST `/api/v1/ext/`, the gRPC package prefix `ext.`, the MCP tool prefix `ext_`, the permission resource prefix `ext.`, the role and host module name prefix `ext.`, the storage and key prefix `ext/`, and descriptor namespaces beginning `sys-` and `ext-`; one reservation table carries them, read by the guard tests and by the reserved-name guard of `pkg/server/module_host.go`, and the rules are in the plugin manifest contract ([plugin-manifest/engineering.md](../plugin-manifest/engineering.md) §4)
