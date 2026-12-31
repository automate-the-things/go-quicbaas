# Plugin capabilities

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists.

## Scope

A plugin holds nothing it did not request and nothing a tenant administrator did not approve. An operator installs; each tenant enables. The grant is a stored, signed, audited record; its host API part is a go-qrdb role bound to the plugin's workload identity, and everything else is signed policy of the existing kinds. The contract is [engineering.md](engineering.md).

## On main

- `pkg/policy` stores and verifies signed policy documents ([Policy model](../service-policy/engineering.md)), but it has no `plugin-grant` kind.
- `pkg/systemunits` derives a role `ext.quicbaas.<name>` for each first-party unit from its manifest's `permissions.calls`, and `StoreRoles` stores it in the system tenant. The server does not call it yet.
- There is no grant record and no enable verb.

## Acceptance

This feature is done when all of the following hold.

A plugin's host API call outside its grant is refused; a grant is the role `ext.<plugin id>`, holding exactly the permissions approved at enable, and, inside another tenant, that tenant's delegation; revoking either refuses the next call. A plugin has no call that writes a role or a grant

Install and enable are separate. An operator installs a package into the deployment (`plugin-admission`); a tenant administrator enables it for their tenant and approves its permission list, and can disable it for that tenant at any time. A system-wide plugin is granted by the operator and acts inside a tenant only on that tenant's delegation, which the tenant can narrow and revoke

One instance serves one enabling tenant: it is started for that tenant on first use and stopped when idle. A plugin that declares `tenancy: shared` runs one instance for several tenants only where the operator's policy allows it, and serves a tenant with it only on that tenant's own consent: it is asked by name at enable, is no unless given, is recorded in the grant and in the tenant's audit trail, and can be withdrawn at any time. Every other tenant gets an instance of its own. A tenant whose placement requires a dedicated node, a container or a confidential machine is never served by a shared one

A plugin's permissions are ordinary permissions under `ext.<id>.`, registered at install and removed at uninstall and decided by go-qrdb's decision point, with the ordinary rate limits and audit; there is no second authorization engine. An in-process plugin is held to its grant in the same way

The request, the grant record, its binding and the isolation floors are the capability grant contract ([engineering.md](engineering.md)); egress, mounts, devices and isolation class are bound as signed policy documents (`service-policy`), default deny

The grant's signature scheme is an identified parameter, per the cryptographic agility contract (planned in [go-xkms](https://github.com/jeremyhahn/go-xkms)); default envelope: DSSE

Acceptance: tests show a call outside the grant refused, a call after the tenant disabled the plugin refused, and two enabling tenants served by two instances

Seams: go-qrdb `delegation-principals`, `permission-namespaces` and `namespace-scoped-grants`

Depends on `plugin-manifest` and `service-policy`
