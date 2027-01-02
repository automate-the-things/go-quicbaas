# Plugin kinds

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A plugin adds declarative kinds by registering a closed schema under its publisher's API group. The host serves every registered kind itself; the plugin reconciles. No plugin code is in the request path, so there are no conversion or admission webhooks.

## Acceptance

This feature is done when all of the following hold.

A registered kind is created, read back field for field, updated, deleted, listed, looked up by name and watched through the host with no plugin code in the request path; its reconciler sets status and finalizers; a schema change that is not additive is refused at upgrade

A kind's schema is a fixed, closed subset of JSON Schema 2020-12 ([plugin-manifest/engineering.md](../plugin-manifest/engineering.md) §6); a keyword outside it refuses the package

An object of a registered kind is the tenant's: it is stored outside the plugin's own prefix and reached only through the kind's API, and the reconciler never writes `spec`. While the plugin is disabled the objects stay readable and are not writable; removing it deletes them, and what they own, after the retention of `plugin-data`

A document of a registered kind is a native descriptor: the same envelope and signature rule, unknown fields refused against the registered schema, and `apply`, `diff` and prune unchanged; each kind declares its writer class, `descriptor` or `api`, and objects a reconciler creates are class `controller` with an owner reference (`writer-class`)

One stored version per kind; a new version is added beside the old and the plugin migrates its objects as a job at upgrade; quotas per kind and per tenant

The `iac-contract` read-back test iterates the kind registry, so a registered kind is tested as a built-in one is

Depends on `native-descriptor`, `writer-class`, `iac-contract` and `plugin-host`

Plan: [plans/3562.md](../plans/3562.md)
