# Plugin metering

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

A plugin declares the usage dimensions it reports in its manifest. The host records them per tenant and interval beside the allocation it measures itself.

## Acceptance

A plugin's declared usage dimensions are recorded per tenant and interval and handed to the usage-record seam; an undeclared dimension is refused

Seam: go-trusted-platform `signed-usage-records` carries the dimensions beside the allocation

Depends on `plugin-manifest` and `plugin-host`
