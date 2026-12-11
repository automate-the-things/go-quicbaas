# Plugin catalog

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

The catalog is the tenant-visible list of installed and available packages. On a standalone deployment it is the operator's; go-trusted-platform publishes catalog records on the network (`plugin-marketplace`).

## Acceptance

The catalog lists each installed and available package with publisher, verification status, requested capabilities, contract versions and conformance result, and never lists one the admission policy refuses

Verification status states who the publisher is, never that the code is safe

Seam: go-trusted-platform `plugin-marketplace` reads and publishes the same records

Depends on `plugin-admission` and `plugin-conformance`
