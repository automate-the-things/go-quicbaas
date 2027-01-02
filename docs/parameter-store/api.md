# Parameter Store — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions.

## Transport matrix

| Capability | REST and QUIC | gRPC and Unix | MCP | Permission |
|---|---|---|---|---|
| Get one | `GET /api/v1/parameters/{path}` | `GetParameter` | `quicbaas_parameter_get` | `parameters:read` |
| Set one | `PUT /api/v1/parameters/{path}` | `SetParameter` | `quicbaas_parameter_set` | `parameters:write` |
| Delete one | `DELETE /api/v1/parameters/{path}` | `DeleteParameter` | `quicbaas_parameter_delete` | `parameters:delete` |
| List by prefix | `GET /api/v1/parameters/` | `ListParameters` | `quicbaas_parameter_list` | `parameters:list` |
| Get many | `POST /api/v1/parameters/batch/get` | `GetParameters` | `quicbaas_parameter_batch_get` | `parameters:read` |
| Set many | `POST /api/v1/parameters/batch/set` | `SetParameters` | `quicbaas_parameter_batch_set` | `parameters:write` |
| Delete many | `POST /api/v1/parameters/batch/delete` | `DeleteParameters` | `quicbaas_parameter_batch_delete` | `parameters:delete` |
| Search by tags | `POST /api/v1/parameters/search` | `SearchByTags` | `quicbaas_parameter_search` | `parameters:search` |

The gRPC service is `quicbaas.parameterstore.v1.ParameterStore`. QUIC carries
the REST routes over HTTP/3, and the Unix socket carries the gRPC service.

## SDKs

| SDK and transport | State |
|---|---|
| Go, embedded | All eight methods |
| Go, gRPC and Unix | All eight methods |
| Go, MCP | All eight methods; a value that is not valid UTF-8 is refused |
| Go, REST and QUIC | `MISSING`: the client has no handler for this service and its calls reach no server route. Call the REST API directly |
| TypeScript, REST | All eight methods, on `client.parameters` |
| JavaScript, REST | Get, set, delete, list and the three batches, on `parameterStore()`. `value` is sent and returned as is, so encode and decode the base64 yourself. `searchByTags` calls a route the server does not have |

The Go client is `client.ParameterStore()`, with `GetParameter`,
`SetParameter`, `DeleteParameter`, `GetParameters`, `SetParameters`,
`DeleteParameters`, `ListParameters` and `SearchByTags`.

The CLI has no parameter verbs.

## REST

The path in the URL is the parameter path without its leading `/`; the server
adds it. `GET /api/v1/parameters/app/db/host` reads `/app/db/host`.

### Get

| Query | Default | Meaning |
|---|---|---|
| `with_decryption` | `true` | Accepted; it does not change the answer |

```json
{
  "parameter": {
    "path": "/app/db/host",
    "value": "ZGIuZXhhbXBsZS5jb20=",
    "type": "string",
    "tags": {"env": "prod"},
    "is_encrypted": false,
    "audit_enabled": false,
    "created_at": "2026-01-02T03:04:05Z",
    "updated_at": "2026-01-02T03:04:05Z"
  },
  "timestamp": "2026-01-02T03:04:06Z"
}
```

`value` is base64. The other fields, present when they are set, are
`description`, `kms_key_id`, `expires_at`, `created_by` and `updated_by`.

### Set

| Body field | Default | Meaning |
|---|---|---|
| `value` | required | The value, base64, not empty |
| `type` | `string` | A label: `string`, `number`, `json` or `binary` by convention. It is not checked |
| `description` | none | Free text |
| `tags` | none | Object of string to string |
| `ttl_seconds` | none | Seconds until the parameter expires |
| `overwrite` | `true` | `false` refuses the write when the path already has a value, an expired one included |
| `kms_key_id` | none | A key identifier kept with the parameter. It sets `is_encrypted` to `true`; the value is not encrypted with the key |
| `audit_enabled` | `false` | Kept with the parameter; it does not change what is audited |

The answer is `201` when the path was new or its
parameter had expired, and `200` when it was replaced, with
`path`, `created` and `timestamp`.

### List

| Query | Default | Meaning |
|---|---|---|
| `prefix` | none | Start of the path, compared as text: `/app` also matches `/application` |
| `recursive` | `true` | `false` returns only the paths with no further `/` after the prefix. The prefix is still compared as text: `/app/prod` also reaches `/app/production`. End it with `/`, as in `/app/prod/`, for the direct children of one path |
| `with_values` | `false` | `false` returns only the paths |
| `with_decryption` | `false` | Accepted; it does not change the answer |
| `limit` | `100` | 1 to 1000; any other value is read as 100 |
| `cursor` | none | `next_cursor` of the previous page, sent back unchanged |

The answer has `parameters`, `next_cursor`, `has_more`, `total_count` and
`timestamp`. `total_count` counts this page, not every match.

Pages follow the order of the paths. Inside a page with values the parameters
are in no fixed order, and expired ones and ones whose value cannot be read are
left out.

### Batch and search

| Route | Body | Answer |
|---|---|---|
| `batch/get` | `paths`, `with_decryption` | `parameters`, and `errors`: a message for each path that was not read |
| `batch/set` | `parameters`, each with `path` and the body fields of a set except `overwrite` | One result for each parameter: `path`, `created`, `success`, and `error` when it was not stored or the write was not confirmed |
| `batch/delete` | `paths` | `results` and `deleted_count` |
| `search` | `tags` (required), `prefix`, `with_values`, `with_decryption`, `limit` (100), `cursor` | `parameters`, `next_cursor`, `has_more` |

- `batch/set` always overwrites and is not atomic. It checks every entry before
  it writes the first, then writes one after another and stops at the first
  failure; the ones already written stay.
- When the first parameter of a `batch/set` fails, the answer is an error, with
  the status code of that failure, and the parameters after it were not tried.
  The first one is not stored, unless its write was not confirmed.
- When a later one fails, the answer is `200` with the result of each path, in
  the order of the request. Read `success` of each result: a `200` does not
  mean every parameter was stored. gRPC and MCP answer the same results.
- `created` is `true` if the write created the parameter and `false` if it
  replaced one or the parameter was not stored.
- An `error` that starts with `not confirmed` means the store gave no answer to
  the write, so the parameter may or may not be stored. Read it before you send
  it again. Over REST, a server error for the first parameter does not say
  whether its write was confirmed.
- `error` names the path as the caller sent it. A failure of the server, not of
  the request, gives the same stable sentence a single set answers.
- `search` returns the parameters that carry every tag named. A tag named with an
  empty value also matches the parameters that do not have that tag.

A partly stored `batch/set`:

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

### Errors

| Status | When |
|---|---|
| `400` | The path or the value is not valid, or the body cannot be read |
| `404` | The parameter does not exist or has expired |
| `409` | `overwrite` is `false` and the path has a value |
| `500` | Storage failed, or the parameter service is not running |
| `503` | The node cannot answer at the moment; retry |

## gRPC

- Booleans are used as sent, so an absent `overwrite`, `recursive` or
  `with_decryption` is `false`. Set `overwrite` to replace a value and
  `recursive` to list below the first level.
- Times are Unix nanoseconds.
- `type` is an enum; unspecified is `string`.
- `limit` is 100 when it is zero or less, and has no maximum.
- `SetParameters` always overwrites, whatever `overwrite` an entry carries.

## MCP

- Every argument is a string. `tags`, `paths` and `parameters` are JSON encoded
  in a string.
- `value` is stored as the text that was sent. It is not base64-decoded.
- `quicbaas_parameter_list` requires `prefix`.
- `overwrite` and `recursive` default to true, `limit` to 100 with no
  maximum.
