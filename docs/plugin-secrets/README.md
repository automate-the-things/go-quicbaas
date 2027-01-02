# Plugin secrets

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned: nothing on this page is on main yet.

## Scope

A provider credential a plugin needs (an API token of an outside service, a signing key) stays in the tenant's secret store. The plugin is bound to a handle and asks the platform to send the secret in a request or to sign with it; it never reads the value. The contract is [plugin-host/engineering.md](../plugin-host/engineering.md) §10.

## Acceptance

This feature is done when all of the following hold.

A secret a tenant stored is never read by a plugin and never leaves the control plane. The tenant's Admin approves the plugin with the handles it asks for; an account with the role Operator stores the secret in the tenant's secret store and binds it to an approved handle (the project owner's decision, company ruling 2442). After a rotation an Operator binds it again, with no new approval. The plugin holds a handle, and the binding is a line of the tenant's grant

Send: a control-plane member puts the secret into one HTTPS request to the host the handle names, at the place the manifest declares (a header, basic authentication, a field of the body), and returns the response. The manifest's entry for the secret also names, in its field `redact`, the parts of the response, in the body and in the headers, that a tenant's detection engines see redacted (`traffic-inspection`). Sign: the secret is a key in the plugin's key ring that cannot be exported, and the plugin gets a signature or a message authentication code. No form names a provider; helpers for the common schemes are in the plugin kit

No call returns a stored value to the plugin. A node agent carries a request with a handle and never holds a value

Where the secret's key policy says so, it is used only for an instance whose evidence meets the release condition: the member asks go-xkms with `CheckKeyRelease`, with fresh evidence for each use, and uses the secret only after a yes

Acceptance: a test shows a plugin made an authenticated call to an outside host with a bound secret, by send and by sign; that no host API call open to it returned the value, and that the value is in none of its environment, files, logs or responses; a handle of another tenant or of another plugin is refused with a typed error

Seams: go-xkms `attested-key-release`, `key-ring-namespaces`

Depends on `plugin-host`, `plugin-capabilities`, `plugin-egress`, `plugin-data`, `plugin-kit`, `secrets`, `service-principals` and `measured-launch` (a secret with a release condition)

Plan: [plans/3814.md](../plans/3814.md)
