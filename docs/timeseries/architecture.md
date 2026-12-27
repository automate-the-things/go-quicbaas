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
   that `timeseries.shard_id` names. This project does not route by metric.
4. go-qrdb replicates the write with Raft and stores it.

Point and batch writes take this path. An empty metric name is an invalid
input. The [API page](api.md) says what each transport does with a missing
timestamp and an empty batch.

## Other operations

Queries, the metric list, series deletes and both retention operations go to the
time-series storage of the node (`pkg/server/node_timeseries_storage.go`). The service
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
- `ListMetrics` returns only the caller's metrics. For the system tenant it lists
  the stored names of every tenant.
- A caller that gives the stored name of another tenant's metric gets a metric
  of that name in its own scope, not the other tenant's data.

`service.TenantScopedMetric` and `service.SplitTenantScopedMetric`
(`pkg/service/timeseries_tenant.go`) are the exported functions that build
and split the stored name.
