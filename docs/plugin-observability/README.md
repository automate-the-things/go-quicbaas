# Plugin observability

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

The node agent collects a plugin unit's logs, metrics and traces as it does any unit's, and the host records per-plugin call counts, latency and refusals. A failing plugin degrades the host's report and never its health.

## Acceptance

Every log line, metric, trace and audit record of a plugin carries its id, version, tenant and instance, and host health reports each plugin separately

A plugin sends logs, metrics and traces to the host on its channel in the OpenTelemetry protocol; the host writes those labels and drops any the plugin set; limits per instance bound the volume. Audit records are written by the host

Acceptance: tests show a label a plugin set replaced by the host's, a flood cut at the limit, and a shared instance's records with the tenant of their call

Depends on `plugin-host` and `plugin-call-context`

Plan: [plans/3570.md](../plans/3570.md)
