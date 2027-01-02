# Plugin observability

> **Status: NORMATIVE** · Last verified: 2026-12-29
> Planned: nothing on this page is on main yet.

## Scope

The node agent collects a plugin unit's logs, metrics and traces as it does any unit's, and the host records per-plugin call counts, latency and refusals. A failing plugin degrades the host's report and never its health.

## Acceptance

This feature is done when all of the following hold.

Every log line, metric, trace and audit record of a plugin carries its id, version, tenant and instance, and host health reports each plugin separately

A plugin sends logs, metrics and traces to the host on its channel in the OpenTelemetry protocol; the host writes those labels and drops any the plugin set; limits per instance bound the volume. Audit records are written by the host

A tenant's log lines and traces go to that tenant, to its own store or to a destination its administrator names, and never into the daemon's own log, which gets the plugin's id, the instance and counts. What waits on a node's disk is encrypted under a key of the tenant. A record of a shared instance that no call explains carries no content

The daemon's metrics route shows a plugin's series under the host's labels and the metric names its package declares; every other series or label goes to the tenant alone

Acceptance: tests show a label a plugin set replaced by the host's, a flood cut at the limit, a shared instance's records with the tenant of their call, a line of a tenant's plugin in that tenant's store and in neither the daemon's log nor a file on the node's disk, and a label or a metric name that is not declared absent from the daemon's metrics route

Depends on `plugin-host` and `plugin-call-context`

Plan: [plans/3570.md](../plans/3570.md)
