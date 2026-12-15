# Plugin call context

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

When the host proxies a user's request to a plugin, the plugin must not be able to do for that user what the user could not do alone. The host signs a call context for each proxied call, and a host API call that presents it is authorized with the intersection of the plugin's grant and the caller's permissions.

## Acceptance

A host call made by a plugin while serving a user's request succeeds only when both the plugin's grant and that user's permissions allow it, proven by a test in which a user without a permission cannot obtain the action through a plugin that holds it; the audit record names both

The call context (caller subject and tenant, the permission the route required, the request binding and a lifetime, signed by the host) is fixed in the extension host contract ([plugin-host/engineering.md](../plugin-host/engineering.md) §5); a call without one runs with the grant alone and is audited as the plugin's own act

The context's signature scheme is an identified parameter, per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); default: the scheme of the host's node identity key

Depends on `plugin-host` and `plugin-capabilities`
