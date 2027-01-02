# Audit Logging — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Design, component boundaries and data flow. Feature folder: `docs/audit-logging/`.

## Overview

Every audit record of a node goes to one place, go-qrdb's audit sink. Two API
models write to it and read from it.

```mermaid
flowchart LR
    IAM[QuicBaaS IAM components] --> N[iam.NodeAuditLogger]
    R["/api/v1/iam/audit and its gRPC and MCP forms"] --> N
    M[go-qrdb modules] --> S
    Q["go-qrdb audit API"] --> S
    N --> S[go-qrdb audit sink]
    S --> F["audit/node-audit.log"]
```

- **QuicBaaS's own model.** `iam.AuditEvent` behind the interface
  `iam.AuditLogger`. `pkg/server/iam_init.go` builds one `NodeAuditLogger` over
  the node's sink and hands it to every IAM component. Fields without a
  counterpart in the go-qrdb event travel in its attributes.
- **go-qrdb's model.** `Security().QRDBAudit()` in the SDK, and go-qrdb's own
  audit routes. go-qrdb documents it: [architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/audit/architecture.md).

An event written through either model is on the same chain and both can return
it. For an export or as evidence, query one of the two: combining them
duplicates records.

## The sink

`newQRDBAuditSink` (`pkg/server/qrdb_node.go`) opens go-qrdb's chained file
logger at `audit/node-audit.log` under the storage data directory.

| Property | Behavior |
|---|---|
| Integrity | Each record carries the SHA-256 hash of the record before it, computed over that record's previous hash and content |
| Durability | Synced to disk on every write |
| Rotation | At 100 MiB, to `node-audit-YYYY-MM-DD-NNN.log`; the chain continues in the new file |
| Retention | Rotated files older than 90 days are removed when the server starts |
| Files | Folder mode 0750, file mode 0600 |
| No data directory, or the folder or file cannot be opened | The last 1024 events are kept in memory and lost at a restart; the server logs a warning |

No configuration key changes these values.

## Event model

`iam.AuditEvent` (`pkg/iam/audit_types.go`):

| Field | Content |
|---|---|
| `id`, `timestamp` | Set by the logger when absent |
| `tenant_id` | The tenant the event belongs to |
| `event_type` | `authentication`, `authorization`, `user_management`, `role_management`, `policy_change`, `mfa`, `session`, `tenant`, `application`; some components write other strings |
| `category` | `authentication`, `authorization`, `administration`, `security` |
| `action` | What was done |
| `outcome` | `success`, `failure`, `denied`, `pending` (attempted; a later record states the result) |
| `actor` | User ID, username and email, client and session, the token's `jti`, scopes and roles, the service identity, and the impersonating user |
| `resource` | `type`, `id`, `name` |
| `details` | Free key-value data |
| `ip_address`, `user_agent` | Origin of the request |
| `impersonation_session_id`, `correlation_id` | Links to an impersonation session and to related events |

## Writing

- `Log` writes synchronously and returns the sink's error.
- `LogAsync` returns no error. It writes to the sink directly, without a queue;
  a failure is logged as a warning.
- `AdminManager` (`pkg/iam/admin.go`) records an admin role assignment and the
  start of an impersonation session before it stores them, with outcome
  `pending`. If that record cannot be written, or no audit logger is configured,
  nothing is stored. After the store, a second record for the same action and
  resource states the confirmed outcome, `success` or `failure`, and names the
  first in its `resolves_event_id` detail. When the store's answer leaves the
  result unknown, no second record is written. A `pending` record that no later
  record resolves is an indeterminate outcome, not a success.
- `iam.LogDualIdentity` records the calling service's identity beside the user.

## Query limits

`NodeAuditLogger.Query` walks the tenant's events from the oldest and stops after
5000. Only the time range narrows the walk; the other filters apply to what it
returned. Therefore:

- events after the first 5000 in the time range are not found;
- `total` counts the matches among the events examined;
- `GetEvent` finds an event only among the tenant's first 5000;
- a rotated file is not read.

## Deletion

`DeleteOlderThan` always returns 0 and deletes nothing. Only the retention of
rotated files removes records. There is no retention setting per tenant:
`iam.AuditPolicy` has a `RetentionDays` field, but nothing in the server uses the
type.

## Tenant isolation

The routes confine a caller to its own tenant, and every query carries that
tenant to the sink.
