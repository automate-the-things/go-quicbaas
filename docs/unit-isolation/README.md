# Unit isolation

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet. Plan: [3540](../plans/3540.md).

## Scope

An isolation class on the unit template: `node`, the default, runs the unit's containers on a node that units of several tenants may share; `confidential-vm` runs the unit in a confidential VM of its own. The class is carried in the manifest from the start; go-trusted-platform implements the sandbox provider for the `confidential-vm` class.

## Whose node a unit runs on

The class says what separates a unit from its neighbours. Whose node it runs on is the tenant's setting (row `unit-node-tenancy`, plan [4754](../plans/4754.md)). Units of several tenants share a node by default. A tenant gets a node of its own where its signed placement policy says so (go-qrdb `serving-set-placement`), in one of four kinds:

| Kind | How it is asked for | Which layer provides it |
|---|---|---|
| A standard node | `dedicated_node` | go-quicbaas |
| A confidential node | `dedicated_node`, `require_attestation` and a selector on the platform class | go-trusted-platform (`confidential-node`) |
| A container | `dedicated_node`, with a node set that names the tenant's own node in a container | go-quicbaas (`tenant-node-container`) |
| A container in a confidential node | The two lines above together | go-trusted-platform the confidential node, go-quicbaas the container |

go-quicbaas on its own has no confidential node. A tenant that asks for one there gets a typed error that names the missing platform class, and its unit does not run on a standard node instead.

A tenant that asks for nothing runs on whatever node can take its unit. A platform that has confidential nodes puts them first for such a tenant, and a standard node takes the unit where none of them can. The status and the manifest show which it was.

## Acceptance

This feature is done when all of the following hold.

A unit template names an isolation class, `node` by default; the `confidential-vm` class runs the unit in a confidential VM of its own through a sandbox-provider seam

The Confidential Containers runtime class names for SEV-SNP and TDX guests (`kata-qemu-snp`, `kata-qemu-tdx`) are accepted as aliases of the `confidential-vm` class

The hardware a `confidential-vm` unit runs on is selected by attested platform class, a value from go-xkms's registry of evidence formats; a new platform needs a registered format and a sandbox provider, and no change to the manifest

Seam: go-trusted-platform implements the sandbox provider
