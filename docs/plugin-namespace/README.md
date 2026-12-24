# Plugin namespace

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

The names a plugin may use are reserved before any plugin exists, so no built-in route, package, tool, permission, storage name or key name can later be found inside them. A guard test holds the line in both directions.

## Acceptance

Built-in routes, gRPC packages, MCP tools, permissions, storage and key names never fall inside the reserved plugin namespaces, and a plugin's never fall outside its own; a guard test fails the build on either

Reserved: REST `/api/v1/ext/`, the gRPC package prefix `ext.`, the MCP tool prefix `ext_`, the permission resource prefix `ext.`, the storage and key prefix `ext/`, and descriptor namespaces beginning `sys-` and `ext-`; the reserved-name guard of `pkg/server/module_host.go` carries them, and the rules are in the plugin manifest contract ([plugin-manifest/engineering.md](../plugin-manifest/engineering.md) §4)
