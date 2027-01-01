# Data Services — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/data-services/`.

This page gives the request bodies and rules of the QuicBaaS entity
services on REST (`pkg/api/rest`). gRPC and the Unix socket name some
fields differently (`api/proto/quicbaas.proto`). The routes and permissions are in the [API reference](api.md).
The entity DAO, codecs, optimistic locking, distributed transactions,
streaming internals and storage backends are go-qrdb's; see go-qrdb's
[Key-Value engineering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/key-value/engineering.md)
and [Transactions engineering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/transactions/engineering.md).

## Consistency

A request's `consistency_level` is `strong`, `linearizable` or
`eventual`. Any other value is refused with 400.

## KV: `/api/v1/kv/{type}/{key}`

`PUT` (or `POST`) takes either `{"value": <JSON>, "consistency_level":
"..."}` or the raw value as the whole body. The key is URL-decoded,
`<type>:<key>` is hashed with FNV-1a to the entity ID, and the value is
stored as `{"_key": "<key>", "_value": <value>}`. An empty type or key
is refused with 400. The value must be JSON; a raw body that is not JSON
is not stored and is answered with 500.

`GET /api/v1/kv/{type}` lists a type. Its query parameters are `limit` (1
to 1000, default 100, anything else is refused with 400), `cursor` and
`consistency`.

## Batch: `/api/v1/batch/*`

| Route | Body | Response |
|---|---|---|
| `POST /api/v1/batch/put` | `{"operations": [{"entity_type", "id", "data"}]}` | `success`, `responses`, `timestamp` |
| `POST /api/v1/batch/get` | `{"operations": [{"entity_type", "id"}], "consistency_level"}` | `success`, `responses` (each `id`, `entity_type`, `data`, `found`, `timestamp`), `timestamp` |
| `POST /api/v1/batch/delete` | `{"operations": [{"entity_type", "id"}]}` | `success`, `responses`, `timestamp` |
| `POST /api/v1/batch/execute` | `{"operations": [{"type", "entity_type", "key", "value"}]}` | `success`, `results` (each `success`), in request order |

`batch/put` and `batch/delete` apply all operations atomically.
`batch/execute` mixes puts and deletes and commits them atomically, in
order. Its `type` is `PUT` or `DELETE`; `value` is bytes, sent in JSON as
base64, and a delete ignores it. `id` is a numeric entity ID.

A batch with no operations is refused with 400, as is a `batch/put`
operation without an `entity_type` or with an `id` of 0, and a
`batch/execute` operation whose `type` is neither `PUT` nor `DELETE`.

## Transaction: `POST /api/v1/transaction`

A compare-and-swap transaction: when every condition in `compare` holds,
the `success` operations run; otherwise the `failure` operations run.

```json
{
  "compare": [
    {"entity_type": "account", "id": 42, "target": "version", "operator": "equal", "version": 3}
  ],
  "success": [
    {"type": "put", "entity_type": "account", "id": 42, "data": {"balance": 90}}
  ],
  "failure": [
    {"type": "get", "entity_type": "account", "id": 42}
  ]
}
```

| Field | Values |
|---|---|
| `compare[].target` | `version` (compares `version`), `value` (compares `value`, JSON), `exists` |
| `compare[].operator` | `equal`, `not_equal`, `greater`, `less`, `greater_equal`, `less_equal` |
| `success[].type`, `failure[].type` | `put` (with `data`), `delete`, `get` |

The request is refused with 400 when the body is not valid JSON, when it
has no `success` and no `failure` operation, when a condition has an
empty `entity_type`, an `id` of 0, or an unknown `target` or `operator`,
or when an operation has an empty `entity_type`, an `id` of 0, an unknown
`type`, or is a `put` without `data`.

The response carries `succeeded`, `responses` (each `type`,
`entity_type`, `id`, `data` for a get, `success`, `version` after a put,
`error`), `timestamp`, `message` and `revision`, the MVCC revision at
which the transaction committed.

## Query

`GET /api/v1/query/{type}/{index}?value=<value>` returns the entities whose
stored JSON has a top-level field `{index}` equal to `value`, compared as
text. It scans every entity of the type in the caller's tenant and returns
all matches at once, without paging. An empty `value` is refused with 400;
`consistency` is optional. An entity stored through `/api/v1/kv` is wrapped
in `_key` and `_value`, so its own fields are not found this way.

`POST /api/v1/query/range` takes `entity_type`, `index`, `start`, `end`,
`limit` and `consistency_level`. It returns the entities of the type, in the
caller's tenant, whose top-level field `{index}` is at least `start` and less
than `end`, ordered by that field and then by ID. A bound that is left out is
open. A JSON number is compared as a number and a JSON string as text: a bound
that is not a number matches no number, and a field of another JSON type is
returned only when both bounds are open. `limit` defaults to 100; a negative
one, or one above 10000, is refused with 400. There is no next page: when
`count` equals the limit, narrow the range to see the rest. Like the lookup, it
scans every entity of the type.

## Related

- [API reference](api.md)
- [Architecture](architecture.md)
- [CLI reference](cli.md)
