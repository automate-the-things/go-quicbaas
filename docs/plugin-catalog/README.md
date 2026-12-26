# Plugin catalog

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-19
> Conflicts with this document are defects. Fix them here first.

## Scope

The catalog is the tenant-visible list of installed and available packages. A tenant administrator enables a plugin for their tenant from it; the catalog, like every permission prompt, is a core screen.

## Acceptance

The catalog lists each installed and available package with publisher, verification status, requested capabilities, contract versions and conformance result, and never lists one the admission policy refuses

Verification status states who the publisher is, never that the code is safe

Depends on `plugin-admission` and `plugin-conformance`
