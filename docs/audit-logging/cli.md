# Audit Logging — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> `quicbaas iam audit`. Feature folder: `docs/audit-logging/`.

| Verb | Does | Permission |
|---|---|---|
| `quicbaas iam audit query` | Lists audit events, oldest first | `audit:query` |
| `quicbaas iam audit get <event-id>` | Shows one event | `audit:read` |

There is no verb to record or delete events: use the [API](api.md).

## Global flags

- `--tenant` picks the tenant and defaults to the system tenant. The token must
  belong to that tenant.
- `--transport` picks the transport and defaults to `unix`. It decides which
  filters below take effect.
- `--output json` prints JSON. `table` (the default) and `yaml` print a table.
  An unknown value is an error.

## Query flags

| Flag | Default | Takes effect over |
|---|---|---|
| `--actor` | none | every transport |
| `--resource` | none | `unix`, `grpc`, `mcp`, `embedded` |
| `--limit` | 100 | `unix`, `grpc`, `mcp`, `embedded` |
| `--offset` | 0 | `unix`, `grpc`, `mcp`, `embedded` |
| `--start-time`, `--end-time` | none | `mcp`, `embedded` |
| `--outcome` | none | `embedded` |
| `--event-type` | none | `embedded` |
| `--category` | none | `embedded` |

A filter that does not take effect is dropped without a message, so the answer
holds more events than were asked for. To filter by time, outcome, event type or
category, use the REST API: see [user.md](user.md#filter-events).

- `--start-time` and `--end-time` take RFC 3339 times; another format is an
  error.
- `--outcome` accepts `success`, `failure`, `denied` and `pending`.
- `--event-type` accepts `authentication`, `authorization`, `user_management`,
  `role_management`, `policy_management`, `data_access`, `configuration`,
  `system`, `gdpr` and `admin`. It does not take an action such as `user.login`.
- `--category` accepts `authentication`, `authorization`, `administration` and
  `security`, the categories the server records.
- Another value for `--outcome`, `--event-type` or `--category` is an error,
  over every transport.
- An `--offset` below zero is an error over `unix`, `grpc` and `embedded`.

## Examples

```bash
# The first 100 events of the system tenant
quicbaas iam audit query

# What one user did in one tenant, the second page of 50
quicbaas --tenant "$TENANT_ID" iam audit query --actor "$USER_ID" --limit 50 --offset 50

# The security events of one tenant
quicbaas --tenant "$TENANT_ID" iam audit query --category security --transport embedded

# One event as JSON
quicbaas iam audit get "$EVENT_ID" --output json
```

## Output

The table has the columns EVENT ID, TIMESTAMP, ACTION, OUTCOME, ACTOR and
RESOURCE and ends with `Showing N of TOTAL events (offset: O)`. An empty answer
prints `No audit events found`.

Some columns do not show the recorded value, depending on the transport:

| Transport | What the output shows |
|---|---|
| `unix`, `grpc` | OUTCOME is `success` for every event, failed and denied ones included; RESOURCE is empty; `get` shows the event type `authentication` for every event |
| `rest`, `quic`, `mcp` | TIMESTAMP is `0001-01-01 00:00:00`; ACTOR and RESOURCE are empty; TOTAL is 0 |

To see the outcome, use `--transport rest` or the REST API.

In JSON output, `event_type` and `outcome` are numbers. For `outcome`, 0 is
success, 1 is failure, 2 is denied, 3 is error and 4 is pending.

## Exit status

| Status | Meaning |
|---|---|
| 0 | The query or lookup succeeded, also when it found no events |
| 1 | An invalid flag value, a refused call, a connection error or an unknown event ID |
