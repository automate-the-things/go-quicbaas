# Audit Logging — API

> **Status: NORMATIVE** · Last verified: 2026-12-27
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
| `limit` | 1 to 1000, default 100; another value is refused with 400 |
| `offset` | Events to skip, default 0 |

- The answer holds `events`, `total`, `limit` and `offset`. Events come
  oldest first.
- A `start_time` or `end_time` that is not RFC 3339 is refused with 400.
- A query examines a limited number of events, starting at the oldest one in
  the time range. Give a `start_time` to reach recent events in a busy log:
  see [Query limits](architecture.md#query-limits).
- The gRPC request takes lists of event types, categories and outcomes. A gRPC
  answer returns only those details whose value is a string.
- The MCP query has no event type filter. Its answer holds `events`, `total` and
  `timestamp`.
- gRPC applies the default of 100 to a `limit` of 0 and answers `InvalidArgument`
  for a `limit` above 1000, a `limit` below 0 and an `offset` below 0. The MCP
  query applies the default of 100 but no cap.

### Record

The body holds `event`, which is required, and optionally `tenant_id` (the
caller's tenant by default) and `async`. A synchronous call answers 201
with `event_id` once the event is stored. With `async: true` it answers 202
with an empty `event_id`, and a write that fails is only logged.

### Delete

The log is append-only, so a delete removes nothing and answers
`deleted_count: 0` (`deleted: 0` on MCP). `before` (RFC 3339) is required. A dry
run and `event_types` are refused, on REST with 400. Besides the route
permission, the caller needs an admin assignment that grants
`audit_events:delete`. Of the admin roles only super admin grants it.

### Which filters the Go SDK sends

`IAM().Audit().Query` accepts more filters than each transport carries. A filter
that the transport cannot carry, such as `severity`, is refused with an error
and no query is sent.

| Transport | Filters it sends |
|---|---|
| gRPC, Unix | tenant, actor, resource, event types, categories, outcome, start and end time, limit, offset |
| REST, QUIC | the same, with one value for each of event type, category and outcome |
| MCP | the same as REST, without the event type, which it refuses |
| Embedded | the same as gRPC |

The audit service has no filter by action. Over the network transports an
`action` that is the name of an event type is read as that event type, and any
other `action` does not narrow the answer. The embedded transport refuses
`action`, and ignores `order_by`, `order_desc` and `include_details`. Over gRPC and the Unix socket `Delete` answers an
unimplemented error. The TypeScript SDK sends every REST filter.

### Which fields the Go SDK returns

Every transport fills the outcome, event type, timestamp, actor and resource of
an `AuditEvent`, and the total of a query.

- Over gRPC, the Unix socket and the embedded transport the resource has only
  its ID. REST, QUIC and MCP also give its type and name.
- An outcome that is absent or unknown to the SDK is `AuditOutcomeUnknown` (-1),
  never a success.
- An event without a resource has nil in `Resource`.
- An event recorded without an actor still has an `Actor` over gRPC, the Unix
  socket, REST, QUIC and MCP: its ID is empty, its type is `user`, and it holds
  the IP address and user agent if the event records them.
- Over the embedded transport `Actor` is nil for such an event, unless it records
  an IP address or user agent: `Actor` then holds those, with an empty ID and
  type.

### Errors

| REST status | Cause |
|---|---|
| 400 | Delete: missing or malformed `before`, an unsupported option, or a repeated parameter. Record: an invalid body or no `event` |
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
