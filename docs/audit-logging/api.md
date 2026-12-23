# Audit Logging — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The audit verbs on every transport. Feature folder: `docs/audit-logging/`.

A node has two audit APIs over one store: QuicBaaS's own (`IAM().Audit()`,
`/api/v1/iam/audit`) and go-qrdb's (`Security().QRDBAudit()`). QuicBaaS's own
API is a parallel implementation that [SPEC](../SPEC.md) row `audit-logging`
plans to remove.

## QuicBaaS audit API

| Capability | REST and QUIC | gRPC and Unix socket | MCP | Embedded SDK | Permission |
|---|---|---|---|---|---|
| Query events | `GET /api/v1/iam/audit` | `QueryAuditEvents` | `quicbaas_iam_audit_query` | `Audit().Query` | `audit:query` |
| Get one event | `GET /api/v1/iam/audit/{id}` | `GetAuditEvent` | `quicbaas_iam_audit_get` | `Audit().Get` | `audit:read` |
| Record an event | `POST /api/v1/iam/audit` | `RecordAuditEvent` | MISSING | `Audit().Record`, `RecordAsync` | `audit_events:record` |
| Delete old events (removes nothing) | `DELETE /api/v1/iam/audit` | MISSING | `quicbaas_iam_audit_delete` | `Audit().Delete` | `audit_events:delete` |

The gRPC service is `quicbaas.iam.v1.AuditService`. A caller reads and records
only in its own tenant: naming another tenant is refused with 403
(`PermissionDenied` on gRPC).

### Query parameters

| REST parameter | Meaning |
|---|---|
| `tenant_id` | Tenant to read; must be the caller's |
| `event_type`, `category`, `outcome` | Exact match; values in [architecture.md](architecture.md#event-model) |
| `actor_id`, `resource_id` | Exact match on the actor's user ID and the resource's ID |
| `start_time` | RFC 3339, inclusive |
| `end_time` | RFC 3339, exclusive |
| `limit` | 1 to 1000; any other value gives the default, 100 |
| `offset` | Events to skip, default 0 |

- The answer holds `events`, `total`, `limit` and `offset`. Events come
  oldest first.
- A `start_time` or `end_time` that is not RFC 3339 is ignored, not refused.
- A query examines a limited number of events, starting at the oldest one in
  the time range. Give a `start_time` to reach recent events in a busy log:
  see [Query limits](architecture.md#query-limits).
- The gRPC request takes lists of event types, categories and outcomes. A gRPC
  answer returns only those details whose value is a string.
- The MCP query needs `tenant_id` and has no event type filter.

### Record

The body holds `tenant_id`, `event` and `async`. A synchronous call answers 201
with `event_id` once the event is stored. With `async: true` it answers 202
with an empty `event_id`, and a write that fails is only logged.

### Delete

The log is append-only, so a delete removes nothing and answers
`deleted_count: 0`. `before` (RFC 3339) is required. `dry_run` and
`event_types` are refused with 400. Besides the permission, the caller needs an
admin role that grants `audit_events:delete`, which only the super admin role
does.

### Which filters the Go SDK sends

`IAM().Audit().Query` accepts more filters than each transport carries. A filter
that is not listed here is dropped without an error on the network transports.

| Transport | Filters that take effect |
|---|---|
| gRPC, Unix | tenant, actor, resource, limit, offset |
| REST, QUIC | tenant, actor |
| MCP | tenant, actor, resource, start and end time, limit, offset |
| Embedded | tenant, actor, resource, event types, outcome, start and end time, limit, offset |

The embedded transport refuses the other fields of the filter, such as
`action` or `severity`. Over gRPC and the Unix socket `Delete` answers an
unimplemented error. The TypeScript SDK sends every REST filter.

### Errors

| REST status | Cause |
|---|---|
| 400 | Missing or malformed `before`, or an unsupported delete option |
| 403 | Missing permission, or another tenant's ID |
| 404 | No such event among those a lookup examines |

The error body holds `error` and `error_description`. On gRPC every failed
`GetAuditEvent` in the caller's tenant answers `NotFound`.

## go-qrdb audit API

go-qrdb owns this API and documents it in its
[audit API page](https://github.com/automate-the-things/go-qrdb/blob/main/docs/audit/api.md). QuicBaaS adds the SDK entry point
`Security().QRDBAudit()`.

| Capability | REST and QUIC | gRPC and Unix socket | MCP | Embedded SDK | Permission |
|---|---|---|---|---|---|
| Query events | `GET /v1/audit/events` | `qrdb.v1.AuditService` `Query` | `qrdb_audit_query` | `QueryAudit` | `audit:query` |
| Emit an event | MISSING | MISSING | MISSING | `EmitAudit` | none checked in process |

`EmitAudit` over a network transport returns `NotImplementedError`.
