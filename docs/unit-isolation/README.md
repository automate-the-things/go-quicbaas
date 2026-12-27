# Unit isolation

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet. Plan: [3540](../plans/3540.md).

## Scope

An isolation class on the unit template: `node`, the default, runs the unit's containers on a node dedicated to one tenant; `confidential-vm` runs the unit in a confidential VM of its own. The class is carried in the manifest from the start; go-trusted-platform implements the sandbox provider for the `confidential-vm` class.

## Acceptance

This feature is done when all of the following hold.

A unit template names an isolation class, `node` by default; the `confidential-vm` class runs the unit in a confidential VM of its own through a sandbox-provider seam

The Confidential Containers runtime class names for SEV-SNP and TDX guests (`kata-qemu-snp`, `kata-qemu-tdx`) are accepted as aliases of the `confidential-vm` class

The hardware a `confidential-vm` unit runs on is selected by attested platform class, a value from go-xkms's registry of evidence formats; a new platform needs a registered format and a sandbox provider, and no change to the manifest

Seam: go-trusted-platform implements the sandbox provider
