# Plugin observability

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

The node agent collects a plugin unit's logs, metrics and traces as it does any unit's, and the host records per-plugin call counts, latency and refusals. A failing plugin degrades the host's report and never its health.

## Acceptance

This feature is done when all of the following hold.

Every log line, metric, trace and audit record of a plugin carries its id, version, tenant and instance, and host health reports each plugin separately

Depends on `plugin-host`
