# Parameter Store — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done.

Keep configuration values under paths such as `/app/prod/db/host` and read them
from your applications. For passwords, tokens and keys use the
[secrets engine](../secrets/user.md) instead.

## Prerequisites

- A running server. The examples use `https://quicbaas.example.com:8443`.
- An access token in `$TOKEN`, with the `parameters:*` permissions for what you
  do; [api.md](api.md) lists them.

There is nothing to switch on. The CLI has no parameter commands: use the REST
API, an SDK or an MCP client.

## First run

Values are base64 in JSON. The path in the URL has no leading `/` of its own.

```bash
BASE=https://quicbaas.example.com:8443/api/v1/parameters

curl -X PUT "$BASE/app/prod/db/host" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d "{\"value\": \"$(printf %s db.example.com | base64)\", \"tags\": {\"env\": \"prod\"}}"

curl -s "$BASE/app/prod/db/host" -H "Authorization: Bearer $TOKEN" |
  jq -r .parameter.value | base64 -d
```

## Common tasks

### Create without replacing

Send `"overwrite": false`. The write is refused with `409` when the path
has a value, or an expired one that was not deleted.

### Let a parameter expire

Send `"ttl_seconds": 3600`. After an hour a read answers `404`. Delete the
parameter to remove it from lists.

### List a subtree

```bash
curl -s "$BASE/?prefix=/app/prod/&with_values=true&limit=100" \
  -H "Authorization: Bearer $TOKEN"
```

When `has_more` is true, send `next_cursor` back as `cursor`. Add
`recursive=false` for the direct children only. The prefix is compared as text,
so end it with `/`: `/app/prod` also reaches `/app/production`.

### Read several at once

```bash
curl -s -X POST "$BASE/batch/get" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"paths": ["/app/prod/db/host", "/app/prod/db/port"]}'
```

Look at `errors` in the answer: a path that could not be read is there and not
in `parameters`.

### Find by tag

```bash
curl -s -X POST "$BASE/search" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"tags": {"env": "prod"}, "prefix": "/app/", "with_values": true}'
```

A parameter must carry every tag you name. A tag named with an empty value also
matches the parameters that do not have that tag.

### Set several at once

```bash
curl -s -X POST "$BASE/batch/set" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"parameters": [
        {"path": "/app/database/host", "value": "ZGIuZXhhbXBsZS5jb20="},
        {"path": "/app/database/port", "value": "NTQzMg==", "type": "number"},
        {"path": "/app/database/name", "value": "bXlhcHA="}]}'
```

Every entry is checked before the first write. If a path or a value is not
valid, the whole batch is refused and nothing is stored.

A batch set is not atomic: the parameters are stored one after the other and
the first failure stops the batch. If the first parameter fails, the answer is
an error and the parameters after it were not tried. If a later one fails, the answer is
`200 OK` and the parameters before it stay stored, so read `success` of each
result:

```json
{
  "results": [
    {"path": "/app/database/host", "created": true, "success": true},
    {"path": "/app/database/port", "created": false, "success": false,
     "error": "the request could not be completed"},
    {"path": "/app/database/name", "created": false, "success": false,
     "error": "not tried: an earlier parameter of the batch failed"}
  ],
  "timestamp": "2024-01-15T12:00:00Z"
}
```

`created` is `true` if the write created the parameter and `false` if it
replaced one.

What to do next depends on the `error` of the result:

| `error` | What became of the parameter | What to do |
|---|---|---|
| `not confirmed: the parameter may have been stored; read it before you try again` | The store gave no answer to the write, so it may or may not be stored | Read the parameter. Send it again only if it does not have the new value |
| `not tried: an earlier parameter of the batch failed` | Not stored | Send it again once the failure is resolved |
| Any other text | Not stored | Resolve the failure, then send it again |

If the answer itself is a server error, or the connection ended before the
answer arrived, read the parameters of the batch before you send them again: a
server error over REST does not say whether the first write was confirmed.

Another writer may have changed a path since, and a batch set always overwrites.

### Delete

```bash
curl -X DELETE "$BASE/app/prod/db/host" -H "Authorization: Bearer $TOKEN"
```

## Troubleshooting

| Symptom | Cause |
|---|---|
| `400` on a write | The path ends with `/` or contains `//`, or the value is empty or not base64 |
| `404` for a parameter that is in the list | It has expired |
| A list shows only paths | Add `with_values=true` |
| `403` | The token lacks the permission in [api.md](api.md) |
| Part of a batch set is missing | A write failed part way and the ones after it were not made. Read `success` and `error` of each result. Read a parameter that is `not confirmed` before you send it again; send the others that were not stored again. Read the latest state of a path before you send it again |
| A value set through MCP reads back as base64 | MCP stores the text as sent; do not encode it |
| A gRPC list shows only the first level | `recursive` is false when it is absent; set it |
