# Plugin call context

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

When the host proxies a user's request to a plugin, the plugin must not be able to do for that user what the user could not do alone, and it must not choose the tenant. The host signs a call context for each proxied call, and a host API call that presents it is authorized with the intersection of the plugin's grant and the caller's permissions, in the context's tenant.

## Acceptance

This feature is done when all of the following hold.

A host call made by a plugin while serving a user's request succeeds only when both the plugin's grant and that user's permissions allow it, proven by a test in which a user without a permission cannot obtain the action through a plugin that holds it; the audit record names both

A plugin never names a tenant. Every request the host forwards carries a call context (caller subject and tenant, the permission the route required, the request binding and a lifetime, signed by the host), fixed in the extension host contract ([plugin-host/engineering.md](../plugin-host/engineering.md) §5); the plugin hands it back on each call it makes and the host reads the tenant from it

For work with no user, the plugin asks the host for a tenant handle. One is issued only while that tenant's enablement stands; a call on a handle runs with the grant alone, in that tenant, and is audited as the plugin's own act; a handle for a tenant that has not enabled the plugin, or has disabled it, is refused

The context's signature scheme is an identified parameter, per the cryptographic agility contract (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)); default: the scheme of the host's node identity key

Seam: go-qrdb `tenant-delegation`

Depends on `plugin-host` and `plugin-capabilities`
