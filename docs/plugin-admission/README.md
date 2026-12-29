# Plugin admission

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-19
> Conflicts with this document are defects. Fix them here first.

## Scope

Trust in a plugin comes from its publisher's signature, its measurement, its isolation class and its grant, decided by a signed admission policy at install and at every launch.

## Acceptance

A package is installed and launched only when its signature chains to a publisher the admission policy allows, its release is in the transparency log, its provenance and SBOM meet the policy and its isolation class meets the floor for its publisher class; each refusal is typed. Admission is an operator's act; enabling for a tenant is `plugin-capabilities`. With no admission policy written, packages of ours only are admitted. A node cut off from every control-plane member restarts what it was already running and launches nothing else, and applies the deny list and the holds of `plugin-revocation` before any launch when it reaches a member again

The policy is the `plugin-admission` kind of the policy model ([service-policy/engineering.md](../service-policy/engineering.md)); the floors are in the capability grant contract ([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md) §6): `container` for every publisher, ours included, and `confidential-vm` for an outside publisher's plugin of scope `system` on shared nodes. An operator's policy may raise a floor and never lowers one; no plugin runs as a bare process

Every plugin unit launch is in the node measurement log with the package digest and the manifest digest (`measured-launch`)

Seams: go-xkms `publisher-identity`, `package-signing` and `transparency-log`; go-trusted-platform `plugin-unit-isolation` supplies isolation classes `vm` and `confidential-vm`

Depends on `plugin-manifest`, `service-policy`, `oci-registry`, `measured-launch` and `unit-isolation`; the `confidential-vm` floor needs a node of an attested platform class, a local guest or a cloud instance

Plan: [plans/3567.md](../plans/3567.md)
