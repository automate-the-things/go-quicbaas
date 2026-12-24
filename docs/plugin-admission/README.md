# Plugin admission

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Trust in a plugin comes from its publisher's signature, its measurement, its isolation class and its grant, decided by a signed admission policy at install and at every launch.

## Acceptance

A package is installed and launched only when its signature chains to a publisher the admission policy allows, its release is in the transparency log, its provenance and SBOM meet the policy and its isolation class meets the floor for its publisher class; each refusal is typed

The policy is the `plugin-admission` kind of the policy model ([service-policy/engineering.md](../service-policy/engineering.md)); the floors are in the capability grant contract ([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md) §6): `container` for a third-party plugin on the installer's own nodes, `confidential-vm` for a third-party plugin of scope `system` on shared nodes, `process` for the first-party publisher unless the operator's policy says otherwise

Every plugin unit launch is in the node measurement log with the package digest and the manifest digest (`measured-launch`)

Seams: go-xkms `publisher-identity`, `package-signing` and `transparency-log`

Depends on `plugin-manifest`, `service-policy`, `oci-registry`, `measured-launch` and `unit-isolation`; the `confidential-vm` floor needs a node of an attested platform class, a local guest or a cloud instance
