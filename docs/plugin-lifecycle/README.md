# Plugin lifecycle

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned: nothing on this page is on main yet. The `Release` object (`pkg/serviceplane`) and a rollout controller (`pkg/serviceplane/rollout`) exist for services; no plugin uses them.

## Scope

Install registers a package and records its grant; nothing runs until it is enabled, per tenant or for the system. An upgrade is a new `Release` of the plugin's units and goes through the one rollout controller.

## Acceptance

This feature is done when all of the following hold.

Install, upgrade, hold and uninstall by the operator, and enable, configure, disable, export and remove by a tenant's administrator, are served on every transport; a wider capability request holds an upgrade until granted

An upgrade is a rollout: it moves every tenant whose grant covers the new version, with health checked and return to the previous generation on failure. A tenant that must approve keeps the earlier version until it approves or until a date the operator sets; after that date the plugin is disabled for it and its data kept. A sealed tenant is no failure of the upgrade: it waits with the version it was admitted with, is named in the result and moves when it opens, and no other tenant is stopped or returned because of it

A disabled or held plugin's surface answers a typed disabled error, the objects of its kinds stay readable and not writable, and its data stays

The host exports a tenant's plugin data with no plugin code, in any state of the plugin and through the retention; a plugin may also declare an export of its own in its manifest's stated format

Removing the plugin from a tenant starts the retention its manifest states and ends as `plugin-data` says; uninstall is refused while any tenant has the plugin enabled or is inside its retention

A plugin reads the data its previous version wrote, or its manifest says the upgrade cannot be returned from and the installer confirms

Acceptance: tests show an upgrade that fails health returned; a tenant that must approve kept the earlier version; a write to a disabled plugin's object refused and a read served; an export of a revoked plugin's data made with no code of the plugin

Depends on `services` (the `Release` object and the rollout controller), `plugin-host`, `plugin-capabilities`, `plugin-admission` and `plugin-data`

Plan: [plans/3566.md](../plans/3566.md)
