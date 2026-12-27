# Time Series — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

## Ownership

go-qrdb owns time-series storage, replication, aggregation and the retention
policy. This project adds the tenant scope, the permissions, the transports and
the `quicbaas timeseries` command. See
[go-qrdb's documentation](https://github.com/automate-the-things/go-qrdb/blob/main/docs/README.md)
for the engine.

## Write path

1. A transport authenticates the caller and checks the permission.
2. The service reads the tenant from the call and puts it before the metric
   name.
3. The service sends the write to go-qrdb through its SDK, on the one shard
   that `timeseries.shard_id` names. There is no routing by metric.
4. go-qrdb replicates the write with Raft and stores it.

Writes, series deletes and retention changes take this path. A point without a
timestamp gets the server's current time. An empty metric name is an invalid
input. An empty batch succeeds and writes nothing.

## Read path

Queries, the metric list and the retention policy come from the time-series
storage of the node (`pkg/server/node_timeseries_storage.go`). The service
scopes the metric in the same way, and removes the scope from the names that it
returns.

## Tenant isolation

| Caller | Stored metric name |
|---|---|
| System tenant | `{metric}` |
| Any other tenant | `ts-tenant/{tenantID}/{metric}` |

- The tenant always comes from the authenticated call, never from the metric.
- A call without a tenant is refused. A tenant ID has at most 128 characters:
  letters, digits, hyphen and underscore.
- `ListMetrics` returns only the caller's metrics.
- An attempt to reach a metric of another tenant is a cross-tenant access
  error (`errors.ErrCrossTenantAccess`).

`service.TenantScopedMetric` and `service.SplitTenantScopedMetric`
(`pkg/service/timeseries_tenant.go`) are the only functions that build and
split the stored name.
