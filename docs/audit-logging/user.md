# Audit Logging — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Read the audit log of your tenant. Feature folder: `docs/audit-logging/`.

The server records security-relevant actions, such as sign-ins and changes to
users and roles, in an append-only log. Auditing is always on:
there is no setting to turn it on or off.

The records form a chain: each record carries the SHA-256 hash of the record
before it, computed over that record's previous hash and content. A record that
was changed or removed is therefore found when the chain is checked.

## Prerequisites

- A running server and a bearer token for your tenant.
- The permission `audit:query` to list events and `audit:read` to open one.

## First run

```bash
quicbaas --tenant "$TENANT_ID" iam audit query --limit 20
quicbaas --tenant "$TENANT_ID" iam audit get "$EVENT_ID"
```

The list starts with the oldest event. Without `--tenant` the command reads the
system tenant.

## Common tasks

### Filter events

On the command line each filter is a flag, listed in
[cli.md](cli.md#query-flags):

```bash
quicbaas --tenant "$TENANT_ID" iam audit query --outcome denied --start-time "$START"
```

The REST API has the same filters:

```bash
curl -sG https://quicbaas.example.com:8443/api/v1/iam/audit \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode "tenant_id=$TENANT_ID" \
  --data-urlencode "outcome=denied" \
  --data-urlencode "start_time=$START" \
  --data-urlencode "limit=200"
```

`$START` is an RFC 3339 time in UTC. The parameters are listed in
[api.md](api.md#query-parameters).

### See recent events

Give a `start_time` close to the period you want. A query starts at the oldest
event in the range and stops after 5000 events, so in a busy log a
query without a start time does not reach the newest ones.

### Read further pages

Raise `offset` by `limit` until you have read `total` events.

### Keep events for longer

The server keeps the log in files on its data disk and removes rotated files
that are older than 90 days when it starts. Queries read only the current file.
To keep older events, copy the files in the `audit` folder of the data directory
to an archive before then.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| 403 | The token lacks the permission, or `tenant_id` is not the token's tenant |
| Recent events are missing | The query stopped before it reached them: give a later `start_time` |
| Older events are missing | They are in a rotated file, which queries do not read |
| `--event-type` is refused over `mcp` | The MCP audit query has no event type filter: use another transport |
| A time filter is refused | The time is not RFC 3339 |
| Events are gone after a restart | The server could not open its log file and kept the log in memory: give it a writable data directory |
| A delete answers `deleted_count: 0` | The log is append-only; nothing can be deleted |
