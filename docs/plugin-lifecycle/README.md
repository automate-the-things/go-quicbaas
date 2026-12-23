# Plugin lifecycle

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

Install registers a package and records its grant; nothing runs until it is enabled, per tenant or for the system. An upgrade is a new `Release` of the plugin's units and goes through the one rollout controller.

## Acceptance

This feature is done when all of the following hold.

Install, enable, configure, upgrade with return to the previous generation on failed health, disable, export and uninstall are served on every transport; a wider capability request holds an upgrade until granted

A disabled plugin's surface answers a typed disabled error, its kinds stay readable and not writable, and its data stays; uninstall exports on request in the manifest's stated format, keeps the data for the stated retention, then removes the namespaces and destroys the key ring

A plugin reads the data its previous version wrote, or its manifest says the upgrade cannot be returned from and the installer confirms

Depends on `services` (the `Release` object and the rollout controller), `plugin-host`, `plugin-capabilities` and `plugin-data`
