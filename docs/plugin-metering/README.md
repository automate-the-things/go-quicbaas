# Plugin metering

> **Status: NORMATIVE** · Last verified: 2026-12-29
> Planned: nothing on this page is on main yet.

## Scope

A plugin declares the usage dimensions it reports in its manifest. The host hands them to go-qrdb's usage record (go-qrdb `tenant-usage-record`), which keeps them per tenant and hour beside what the platform measures itself.

## Acceptance

This feature is done when all of the following hold.

A plugin's declared usage dimensions are recorded per tenant and hour in go-qrdb's usage record and handed to the usage-record seam; an undeclared dimension is refused

The tenant comes from the call context or the tenant handle; a retried report is counted once; every record says the plugin reported it

Seam: letstrust.net `signed-usage-records` carries the dimensions beside the allocation

Depends on `plugin-manifest`, `plugin-host` and `plugin-call-context`

Plan: [plans/3576.md](../plans/3576.md)
