# Audit Logging — Architecture

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Design, component boundaries and data flow. Feature folder: `docs/audit-logging/`.

## Overview

The QuicBaaS IAM module includes comprehensive audit logging capabilities to track all security-relevant events across authentication, authorization, and administrative operations.

## Features

- **Event Types**: Authentication, authorization, user/role/policy management, MFA, sessions, tenants, applications
- **Categories**: Authentication, authorization, administration, security
- **Outcomes**: Success, failure, denied
- **Storage**: go-qrdb's audit sink (docs/SPEC.md: "the audit sink is go-qrdb's") — an append-only, hash-chained, tamper-evident chain; no event is ever erased
- **Async Logging**: Non-blocking logging for hot paths
- **Query Capabilities**: Multi-criteria filtering, time ranges, pagination
- **Tenant Isolation**: All events are tenant-scoped

## Quick Start

### Enable Audit Logging

```go
import "github.com/jeremyhahn/go-quicbaas/pkg/iam"

// Create audit logger
logger, err := iam.NewAuditLogger(
    iam.WithAsyncChannelSize(1000),
    iam.WithAuditStorage(customStorage), // Optional
)
if err != nil {
    return err
}
defer logger.Close()
```

### Log Events

#### Synchronous Logging

```go
event := &iam.AuditEvent{
    TenantID:  "tenant-123",
    EventType: iam.AuditEventAuthentication,
    Category:  iam.AuditCategoryAuthentication,
    Action:    "login",
    Outcome:   iam.AuditOutcomeSuccess,
    Actor: &iam.AuditActor{
        UserID: "user-456",
        Email:  "user@example.com",
    },
    IPAddress: "203.0.113.100",
    UserAgent: "Mozilla/5.0...",
}

err := logger.Log(ctx, event)
```

#### Asynchronous Logging (Hot Paths)

```go
// Non-blocking - suitable for high-throughput operations
logger.LogAsync(event)
```

#### Helper Methods

```go
// Authentication events
err := logger.LogAuthentication(ctx, tenantID, actor, "login", iam.AuditOutcomeSuccess, map[string]interface{}{
    "method": "password",
    "mfa_verified": true,
})

// Authorization checks
err := logger.LogAuthorization(ctx, tenantID, actor, resource, "read", iam.AuditOutcomeDenied)

// Administrative actions
err := logger.LogAdminAction(ctx, tenantID, actor, resource, "create_user", map[string]interface{}{
    "user_email": "newuser@example.com",
})
```

### Query Events

```go
filter := &iam.AuditFilter{
    TenantID:   "tenant-123",
    EventTypes: []iam.AuditEventType{iam.AuditEventAuthentication},
    StartTime:  &startTime,
    EndTime:    &endTime,
    Limit:      100,
    Offset:     0,
}

events, total, err := logger.Query(ctx, filter)
if err != nil {
    return err
}

for _, event := range events {
    fmt.Printf("%s: %s by %s - %s\n",
        event.Timestamp, event.Action, event.Actor.Email, event.Outcome)
}
```

### Retention: Append-Only

The audit chain is append-only. The node's logger delegates to go-qrdb's
chain (`pkg/server/node_audit_logger.go`), and its `DeleteOlderThan` is a
no-op that returns 0: "the chain is append-only and tamper-evident by
design". No API call or administrator erases an event. The node's file
sink does prune rotated files older than its retention period (90 days by
default) at startup; see Compliance below for archiving.

```go
// Always (0, nil): nothing is deleted.
count, err := logger.DeleteOlderThan(ctx, tenantID, cutoff)
```

### Two audit surfaces

A quicbaas node has two audit surfaces today:

- **The quicbaas IAM audit store.** The `/api/v1/iam/audit` routes (and their
  gRPC, MCP and embedded counterparts, `quicbaas.IAM.Audit`) record, query and
  read quicbaas's own `AuditEvent` model. The store writes each event to the
  node audit sink through `NodeAuditLogger` (`pkg/server/node_audit_logger.go`).
  Fields that have no counterpart in the go-qrdb event ride in its attributes.
  The routes run under the `audit:query`, `audit:read`, `audit_events:record`
  and `audit_events:delete` permissions. The rest of this document describes
  it.
- **go-qrdb's audit service.** `Security().QRDBAudit()` returns go-qrdb's
  `AuditClient` (`EmitAudit` / `QueryAudit`, permissions `audit:emit` and
  `audit:query`). It is the one audit plane that capability modules emit onto.
  On the node it is backed by the sink that `newQRDBAuditSink`
  (`pkg/server/qrdb_node.go`) builds: a chained file logger under the data
  directory, or an in-memory ring buffer when file audit is off. The embedded
  SDK client reaches that sink through `QRDBEmbeddedServicers.Audit`, and every
  query is confined to the caller's own tenant.

The two surfaces are two API models over one store. On a node,
`NodeAuditLogger` (built in `pkg/server/iam_init.go`) and go-qrdb's audit
service both write to the same sink, the one `newQRDBAuditSink` builds. An
event recorded through either surface lands on the same chain, and a query on
either surface can return it, subject to that surface's filters and tenant
scope.

For export or evidence, query one surface only. Combining the results of both
surfaces duplicates records. An event that one surface's model does not show
is not missing from the chain.

The quicbaas store stays until the owner rules on removing it.

## REST API

### Query Audit Events

```http
GET /api/v1/iam/audit?tenant_id=tenant-123&event_type=authentication&limit=50
```

Query Parameters:
- `tenant_id` (optional): Target tenant. Defaults to the caller's own
  authenticated tenant and must equal it — any other value is rejected 403
  (see Access Control below)
- `event_type`: Filter by event type
- `category`: Filter by category
- `outcome`: Filter by outcome (success, failure, denied)
- `actor_id`: Filter by actor user ID
- `resource_id`: Filter by resource ID
- `start_time`: ISO8601 timestamp (inclusive)
- `end_time`: ISO8601 timestamp (inclusive)
- `limit`: Results per page (default: 100, max: 1000)
- `offset`: Pagination offset

Response:
```json
{
  "events": [
    {
      "id": "event-uuid",
      "tenant_id": "tenant-123",
      "timestamp": "2025-12-23T07:30:00Z",
      "event_type": "authentication",
      "category": "authentication",
      "action": "login",
      "outcome": "success",
      "actor": {
        "user_id": "user-456",
        "email": "user@example.com"
      },
      "ip_address": "203.0.113.100",
      "user_agent": "Mozilla/5.0..."
    }
  ],
  "total": 1234,
  "limit": 50,
  "offset": 0
}
```

### Get Specific Event

```http
GET /api/v1/iam/audit/{event_id}?tenant_id=tenant-123
```

### Delete Old Events (append-only: deletes nothing)

```http
DELETE /api/v1/iam/audit?tenant_id=tenant-123&before=2025-09-23T00:00:00Z
Authorization: Bearer <admin_token>
```

**Required Permission**: `audit_events:delete`

The chain is append-only, so an authorized request erases no event and
always answers `deleted_count: 0`. The endpoint stays so that a delete
attempt is authorized and audited, and callers learn the contract.

**Access Control**: This operation is restricted to administrators with the `audit_events:delete` permission. Only `super_admin` role holders have this permission by default. Tenant admins and audit admins do NOT have delete permissions to ensure audit trail integrity.

| Admin Role | Can Delete Audit Events |
|------------|------------------------|
| `super_admin` | Yes |
| `tenant_admin` | No |
| `audit_admin` | No |
| `user_admin` | No |
| Other roles | No |

Response:
```json
{
  "deleted_count": 0,
  "before": "2025-09-23T00:00:00Z"
}
```

Error Response (403 Forbidden):
```json
{
  "error": "forbidden",
  "error_description": "The audit_events:delete permission is required to delete audit events"
}
```

## Permission Model

The audit system uses the following permissions for access control:

| Permission | Description | Default Roles |
|------------|-------------|---------------|
| `audit:read` | Query and view audit events | `super_admin`, `tenant_admin`, `audit_admin`, `read_only` |
| `audit:export` | Export audit events to external systems | `super_admin`, `audit_admin` |
| `audit_events:delete` | Call the delete endpoint (append-only: erases nothing) | `super_admin` only |

### Why Delete is Restricted

The `audit_events:delete` permission is intentionally restricted to `super_admin` only:

1. **Audit Trail Integrity**: Audit logs provide a tamper-evident record of all security events
2. **Compliance Requirements**: Regulations like SOC 2, HIPAA, and GDPR require audit log retention
3. **Forensic Value**: Audit logs are critical for security incident investigation
4. **Separation of Duties**: Tenant admins should not be able to cover their tracks

To grant `audit_events:delete` to additional users, explicitly assign the permission:

```go
assignment := &iam.AdminAssignment{
    UserID:      "user-123",
    AdminRole:   iam.AdminRoleAuditAdmin,
    TenantIDs:   []string{"tenant-456"},
    Permissions: []iam.AdminPermission{
        iam.PermAuditRead,
        iam.PermAuditExport,
        iam.PermAuditDelete, // Explicitly grant delete
    },
    GrantedBy: "super-admin-id",
}
```

## Tenant Configuration

Configure audit logging in tenant settings:

```yaml
audit_policy:
  enabled: true
  retention_days: 90
  log_auth_events: true
  log_admin_events: true
  log_policy_checks: true
```

Or via API:

```go
tenant.Settings.AuditPolicy = &iam.AuditPolicy{
    Enabled:         true,
    RetentionDays:   90,
    LogAuthEvents:   true,
    LogAdminEvents:  true,
    LogPolicyChecks: true,
}
```

`retention_days` is policy metadata only: the chain is append-only, and no
event is erased when it ages past the setting.

## Event Types

### Authentication Events
- Login attempts (success/failure)
- Logout
- MFA enrollment
- MFA verification
- Password changes
- Session creation/termination
- WebAuthn credential registration
- WebAuthn authentication

### Authorization Events
- Policy evaluation results
- Permission checks
- Access denials

### Administrative Events
- User creation/modification/deletion
- Role assignments/revocations
- Policy creation/updates/deletion
- Tenant configuration changes
- Application registration
- Audit event deletion (logged before execution)

### MFA Events
- Enrollment started/completed
- Challenge creation/verification
- Backup code usage
- MFA disabled

### Session Events
- Session created
- Session extended
- Session expired
- Session revoked

## Storage Implementation

### In-Memory Storage

The default in-memory storage is suitable for development and small deployments:

```go
storage := iam.NewMemoryAuditStorage(
    iam.WithMaxEventsPerTenant(10000), // FIFO eviction after limit
)

logger, err := iam.NewAuditLogger(
    iam.WithAuditStorage(storage),
)
```

Features:
- Thread-safe (RWMutex)
- Tenant-indexed for fast queries
- Time-ordered events
- FIFO eviction when limits reached
- Memory-bounded growth

### Custom Storage Backend

Implement the `AuditStorage` interface for persistent storage:

```go
type AuditStorage interface {
    SaveEvent(ctx context.Context, event *AuditEvent) error
    GetEvent(ctx context.Context, tenantID, eventID string) (*AuditEvent, error)
    QueryEvents(ctx context.Context, filter *AuditFilter) ([]*AuditEvent, int, error)
    DeleteEventsBefore(ctx context.Context, tenantID string, before time.Time) (int, error)
    Close() error
}
```

## Performance Considerations

### Async Logging

Use `LogAsync()` for high-throughput operations to avoid blocking:

```go
// Hot path - authentication middleware
logger.LogAsync(&iam.AuditEvent{
    TenantID:  tenantID,
    EventType: iam.AuditEventAuthentication,
    Action:    "api_call",
    Outcome:   iam.AuditOutcomeSuccess,
})
```

Channel buffer size can be configured:

```go
logger, err := iam.NewAuditLogger(
    iam.WithAsyncChannelSize(5000), // Larger buffer for high load
)
```

### Query Optimization

- Use specific filters to reduce result sets
- Limit time ranges for better performance
- Use pagination for large result sets
- Index on tenant, event type, and timestamp

### Memory Management

Configure max events per tenant to prevent unbounded growth:

```go
storage := iam.NewMemoryAuditStorage(
    iam.WithMaxEventsPerTenant(50000),
)
```

When limit is reached, oldest events are automatically evicted (FIFO).

## Security Considerations

### Access Control

- REST list/query requires `audit:query`; the single-event read requires
  `audit:read` (both self-scoped, mapped by the REST PEP). The gRPC
  `AuditService` methods are mapped by the gRPC PEP onto the same self-scoped
  permissions (`QueryAuditEvents` `audit:query`, `GetAuditEvent`
  `audit:read`, `RecordAuditEvent` `audit_events:record`), and go-qrdb's
  `AuditService/Query` onto `audit:query` in the caller's tenant
- Export operations require `audit:export` permission
- Deletion operations require `audit_events:delete` permission (super_admin only by default)
- Audit events are immutable after creation
- Sensitive data should not be logged in details
- Every audit surface (Query/Get/Delete/Record, REST and gRPC alike) confines
  the caller to its own authenticated tenant: a `tenant_id` naming any other
  tenant is rejected before reaching storage, regardless of who the caller
  is — the system-tenant principal included (go-quicbaas#356). A tenant's
  audit chain is tenant data; the platform operator holds no implicit right
  to it. go-qrdb v0.28 makes this absolute: every audit query is confined to
  the caller's own tenant on every transport, and `audit:read:cross` no
  longer exists, so there is no cross-tenant audit read at all.

### Compliance

- The chain is append-only and no API call deletes events: `Delete` is a
  no-op that is itself audited. The node's audit file sink
  (`<data_dir>/audit/node-audit.log`) does rotate its files, though, and when
  the node starts it deletes rotated files older than its retention period,
  90 days by default. The node passes the sink no retention option
  (`pkg/server/qrdb_node.go`), so that default applies. A deployment whose
  retention requirement is longer must archive rotated audit files (or export
  events) to durable storage before they age out
- Authentication events help with SOC 2, ISO 27001 compliance
- Authorization events support principle of least privilege auditing
- Administrative actions provide audit trail for governance
- Delete attempts are themselves audited, and erase nothing

### Data Protection

- Consider encrypting audit events at rest
- The chain is append-only and hash-chained, so tampering is evident
- Export to a SIEM for analysis, and archive rotated audit files to durable
  storage for long-term retention: the sink deletes rotated files past its
  retention period (90 days by default) at node startup

## Best Practices

1. **Log Consistently**: Use helper methods for consistent event structure
2. **Include Context**: Add relevant details to the Details field
3. **Use Async for Hot Paths**: Avoid blocking critical paths
4. **Plan for Growth**: Size storage for every event within the sink's retention period (90 days by default)
5. **Monitor Storage**: Alert on storage growth or dropped events
6. **No Cleanup Jobs**: No API erases audit events, and the sink prunes its own rotated files; do not schedule another cleanup
7. **Secure Access**: Restrict audit log access to administrators
8. **Archive and Export**: Archive rotated audit files to durable storage when your retention requirement is longer than the sink's retention, and integrate with a SIEM for security monitoring
9. **Protect Delete Access**: Only grant `audit_events:delete` to trusted super admins
10. **Audit the Auditors**: Monitor who accesses audit logs and who attempts deletes

## Examples

### Complete Authentication Flow

```go
// Login attempt
actor := &iam.AuditActor{
    Email: email,
}

// Failed login
logger.LogAuthentication(ctx, tenantID, actor, "login", iam.AuditOutcomeFailure, map[string]interface{}{
    "reason": "invalid_password",
})

// Successful login
actor.UserID = user.ID
logger.LogAuthentication(ctx, tenantID, actor, "login", iam.AuditOutcomeSuccess, map[string]interface{}{
    "method": "password",
})

// MFA challenge
logger.LogAsync(&iam.AuditEvent{
    TenantID:  tenantID,
    EventType: iam.AuditEventMFAEvent,
    Category:  iam.AuditCategorySecurity,
    Action:    "mfa_challenge",
    Outcome:   iam.AuditOutcomeSuccess,
    Actor:     actor,
})
```

### Policy Enforcement Logging

```go
// Denied by policy
logger.LogAuthorization(ctx, tenantID,
    &iam.AuditActor{UserID: user.ID, Email: user.Email},
    &iam.AuditResource{Type: "document", ID: docID, Name: filename},
    "read",
    iam.AuditOutcomeDenied,
)
```

### Administrative Changes

```go
// User creation
logger.LogAdminAction(ctx, tenantID,
    &iam.AuditActor{UserID: adminID, Email: adminEmail},
    &iam.AuditResource{Type: "user", ID: newUser.ID, Name: newUser.Email},
    "create_user",
    map[string]interface{}{
        "roles": newUser.Roles,
    },
)
```

### Audited Delete Attempt

```go
// Log the attempt itself
logger.LogAdminAction(ctx, tenantID,
    &iam.AuditActor{UserID: adminID, Email: adminEmail},
    &iam.AuditResource{Type: "audit", ID: tenantID},
    "delete_audit_events",
    map[string]interface{}{
        "before":     cutoffTime,
        "permission": "audit_events:delete",
    },
)

// The chain is append-only: this is a no-op and count is always 0
count, err := logger.DeleteOlderThan(ctx, tenantID, cutoffTime)
```

## Monitoring

### Metrics to Track

- Events logged per second
- Async queue depth
- Storage utilization
- Query latency
- Dropped events (when async queue full)

### Alerts

- High async queue depth (> 80% capacity)
- Storage approaching limits
- Unusual event patterns (e.g., spike in failed logins)
- Unauthorized audit delete attempts

## Troubleshooting

### Async Events Not Appearing

- Check async channel buffer size
- Verify worker goroutine is running
- Check for panics in storage layer
- Ensure Close() is called on shutdown for event draining

### High Memory Usage

- Reduce the async queue buffer size
- Audit events live in go-qrdb's on-disk chain, not in process memory; look elsewhere for the growth

### Slow Queries

- Add more specific filters
- Reduce time ranges
- Use pagination
- Consider storage backend with better indexing

### Audit Delete Permission Denied

- Verify the user has `super_admin` role
- Check if `audit_events:delete` is explicitly granted in the assignment
- Verify the assignment is active and not expired
- Check tenant scope matches the target tenant

## See Also

- Admin & Impersonation - Delegated administration roles
- API Reference - Complete API documentation
- GDPR Compliance - Data export and deletion
