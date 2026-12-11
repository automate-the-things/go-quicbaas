# Plugin capabilities

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

A plugin holds nothing it did not request and nothing the installer did not grant. The grant is a stored, signed, audited record; its host API part is a go-qrdb role bound to the plugin's workload identity, and everything else is signed policy of the existing kinds. The contract is [engineering.md](engineering.md).

## Acceptance

A plugin's host API call outside its grant is refused; a grant is a role and, inside another tenant, that tenant's delegation; revoking either refuses the next call

The request, the grant record, its binding and the isolation floors are the capability grant contract ([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md)); egress, mounts, devices and isolation class are bound as signed policy documents (`service-policy`), default deny

The grant's signature scheme is an identified parameter, per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); default envelope: DSSE

Seams: go-qrdb `delegation-principals`, `permission-namespaces` and `namespace-scoped-grants`

Depends on `plugin-manifest` and `service-policy`
