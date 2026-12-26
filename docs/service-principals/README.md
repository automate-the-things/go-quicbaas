# Service principals

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-25
> Conflicts with this document are defects. Fix them here first.

## Scope

Every service in go-quicbaas is a service principal record: go-quicbaas's own service, each service outside the core, an OAuth client, a service a tenant deploys, and a plugin. None is identified or granted in code. The install step makes each built-in service's principal and role with the installer's own permissions, from the permissions the release declares, and a plugin's principal is made the same way when the plugin is enabled. A plugin has one principal for each tenant that enabled it, given authority only by the plugin host from the signed grant and usable only on the plugin channel. The record itself is go-qrdb's (`service-principals`).

## Acceptance

The acceptance is the row `service-principals` in [SPEC.md](../SPEC.md).

Plan: [plans/4027.md](../plans/4027.md)
