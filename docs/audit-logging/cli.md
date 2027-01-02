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
- `--transport` picks the transport and defaults to `unix`. Over `mcp`,
  `--event-type` is refused: see below.
- `--output json` prints JSON. `table` (the default) and `yaml` print a table.
  An unknown value is an error.

## Query flags

| Flag | Default | Takes effect over |
|---|---|---|
| `--actor` | none | every transport |
| `--resource` | none | every transport |
| `--limit` | 100 | every transport |
| `--offset` | 0 | every transport |
| `--start-time`, `--end-time` | none | every transport |
| `--outcome` | none | every transport |
| `--event-type` | none | every transport except `mcp` |
| `--category` | none | every transport |

The MCP audit query has no event type filter, so `--event-type` over `mcp` is an
error and no query is sent.

- `--start-time` and `--end-time` take RFC 3339 times; another format is an
  error.
- `--outcome` accepts `success`, `failure`, `denied` and `pending`.
- `--event-type` accepts `authentication`, `authorization`, `user_management`,
  `role_management`, `policy_management`, `data_access`, `configuration`,
  `system`, `gdpr`, `admin`, `policy_change`, `mfa`, `session`, `tenant`,
  `application` and `key_use`. It does not take an action such as `user.login`.
- `--category` accepts `authentication`, `authorization`, `administration` and
  `security`, the categories the server records.
- Another value for `--outcome`, `--event-type` or `--category` is an error,
  over every transport. So is an empty one, such as an unset shell variable: no
  query is sent.
- An `--offset` below zero is an error over every transport.

## Examples

```bash
# The first 100 events of the system tenant
quicbaas iam audit query

# What one user did in one tenant, the second page of 50
quicbaas --tenant "$TENANT_ID" iam audit query --actor "$USER_ID" --limit 50 --offset 50

# The security events of one tenant
quicbaas --tenant "$TENANT_ID" iam audit query --category security

# One event as JSON
quicbaas iam audit get "$EVENT_ID" --output json
```

## Output

The table has the columns EVENT ID, TIMESTAMP, ACTION, OUTCOME, ACTOR and
RESOURCE and ends with `Showing N of TOTAL events (offset: O)`. An empty answer
prints `No audit events found`.

The table shows the recorded values on every transport. It shortens an ACTION
longer than 25 characters and an ACTOR or RESOURCE longer than 20, and marks the
cut with `...`; JSON output has them in full. ACTOR and RESOURCE are the IDs, and
stay empty when the event has none. An outcome that is absent or unknown to the
command reads `unknown`. Over `unix` and `grpc` a resource has only its ID, so
`get` shows no resource type there.

In JSON output, `event_type` and `outcome` are numbers. For `outcome`, 0 is
success, 1 is failure, 2 is denied, 3 is error and 4 is pending. -1 is an outcome
that is absent or unknown to the command, never a success.

## Exit status

| Status | Meaning |
|---|---|
| 0 | The query or lookup succeeded, also when it found no events |
| 1 | An invalid flag value, a refused call, a connection error or an unknown event ID |
