# Plugin metering

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

A plugin declares the usage dimensions it reports in its manifest. The host records them per tenant and interval beside the allocation it measures itself.

## Acceptance

A plugin's declared usage dimensions are recorded per tenant and interval and handed to the usage-record seam; an undeclared dimension is refused

The tenant comes from the call context or the tenant handle; a retried report is counted once; every record says the plugin reported it

Seam: letstrust.net `signed-usage-records` carries the dimensions beside the allocation

Depends on `plugin-manifest`, `plugin-host` and `plugin-call-context`

Plan: [plans/3576.md](../plans/3576.md)
