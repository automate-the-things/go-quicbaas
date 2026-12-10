# Unit isolation

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

An isolation class on the unit template: `node`, the default, runs the unit's containers on a node dedicated to one tenant; `confidential-vm` runs the unit in a confidential VM of its own. The class is carried in the manifest from the start; go-trusted-platform implements the sandbox provider for the `confidential-vm` class.

## Acceptance

A unit template names an isolation class, `node` by default; the `confidential-vm` class runs the unit in a confidential VM of its own through a sandbox-provider seam

The Confidential Containers runtime class names for SEV-SNP and TDX guests (`kata-qemu-snp`, `kata-qemu-tdx`) are accepted as aliases of the `confidential-vm` class

Seam: go-trusted-platform implements the sandbox provider
