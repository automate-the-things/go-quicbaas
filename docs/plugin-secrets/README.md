# Plugin secrets

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A provider credential a plugin needs (an API token of an outside service) stays in the tenant's secret store. The plugin is bound to a handle and asks the host to use the secret on an outbound call; it never reads the value.

## Acceptance

This feature is done when all of the following hold.

A plugin holds a handle to a secret, never its value: a tenant administrator stores the secret in the tenant's secret store and binds it to the plugin; the plugin names the handle on an outbound call it makes through the host, the host puts the value into that call, and no call returns the value to the plugin

Where the secret's key policy says so, it is released only on the instance's evidence

Acceptance: a test shows a plugin made an authenticated call to an outside host with a bound secret, that no host API call open to it returned the value, and that the value is in none of its environment, files, logs or responses; a handle of another tenant or of another plugin is refused with a typed error

Seam: go-xkms `attested-key-release`

Depends on `plugin-host`, `plugin-capabilities` and `plugin-egress`
