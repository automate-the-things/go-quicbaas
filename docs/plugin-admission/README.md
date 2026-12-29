# Plugin admission

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists.

## Scope

Trust in a plugin comes from its publisher's signature, its measurement, its isolation class and its grant, decided by a signed admission policy at install and at every launch.

## On main

- `pkg/policy` stores and verifies signed policy documents ([Policy model](../service-policy/engineering.md)), but it has no `plugin-admission` kind.
- Launch measurement and image admission are in `pkg/orchestration`. They know images, not plugin packages.

## Acceptance

\1\2\n
The policy is the `plugin-admission` kind of the policy model ([service-policy/engineering.md](../service-policy/engineering.md)); the floors are in the capability grant contract ([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md) §6): `container` for every publisher, ours included, and `confidential-vm` for an outside publisher's plugin of scope `system` on shared nodes. An operator's policy may raise a floor and never lowers one; no plugin runs as a bare process

Every plugin unit launch is in the node measurement log with the package digest and the manifest digest (`measured-launch`)

Seams: go-xkms `publisher-identity`, `package-signing` and `transparency-log`; go-trusted-platform `plugin-unit-isolation` supplies isolation classes `vm` and `confidential-vm`

Depends on `plugin-manifest`, `service-policy`, `oci-registry`, `measured-launch` and `unit-isolation`; the `confidential-vm` floor needs a node of an attested platform class, a local guest or a cloud instance

Plan: [plans/3567.md](../plans/3567.md)
