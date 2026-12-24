### Changed

- The `quicbaas object` verbs run through the Go SDK on every transport
  (#1673). Breaking CLI changes:
  - `object delete` needs `--permanent`. The server keeps no soft-deleted
    copy, so a delete without the flag is refused before anything is deleted.
  - The object-level `--tls`, `--tls-cert`, `--tls-key` and `--tls-ca` flags
    are gone. The root flags apply by the rule every other verb uses:
    `--tls-ca`, else the data directory's CA, plus an optional client pair.
  - `object list [bucket]` takes zero or one argument; `--prefix` narrows
    within the bucket.
  - `object list-by-tenant` needs an explicit `--tenant`.
  - Keys are typed and shown as `<bucket>/<key>`.
- The REST `GET /api/v1/objects/by-tenant/{tenant}` route needs `objstore:list` instead of
  `objstore:get`.
- GetObject and HeadObject carry the tenant, the times, the backend and the
  replica count. DeleteObject reports `permanent`. REST GET and HEAD send them
  as headers, including `X-Tenant-ID`. REST GET sends `X-Object-Tags` only
  with `?metadata=true`. A tag-encoding failure answers with the standard
  internal-error body.
- The SDK's REST object transport sends requests over https only (plain http
  only to a loopback host). The gRPC and MCP transports send put and delete
  once and retry only reads.
- MCP `object_delete` refuses a `permanent` argument that is present and not
  `true`.
- `QUICBAAS_OBJECT_STORAGE_ENABLED` is the one environment variable that turns
  object storage on or off. The spelling `QUICBAAS_OBJECTSTORAGE_ENABLED` is no
  longer read; rename it in a node's environment.
