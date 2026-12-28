# Plugin metering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A plugin declares the usage dimensions it reports in its manifest. The host records them per tenant and interval beside the allocation it measures itself.

## Acceptance

This feature is done when all of the following hold.

A plugin's declared usage dimensions are recorded per tenant and interval and handed to the usage-record seam; an undeclared dimension is refused

The tenant comes from the call context or the tenant handle; a retried report is counted once; every record says the plugin reported it

Seam: letstrust.net `signed-usage-records` carries the dimensions beside the allocation

Depends on `plugin-manifest`, `plugin-host` and `plugin-call-context`

Plan: [plans/3576.md](../plans/3576.md)
