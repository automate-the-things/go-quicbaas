### Breaking

- `quicbaas object` changes with the move to the Go SDK (#1673):
  - `object delete` needs `--permanent`. The server keeps no soft-deleted
    copy, so a delete without the flag is refused before anything is deleted.
  - The object-level `--tls`, `--tls-cert`, `--tls-key` and `--tls-ca` flags
    are gone. The root flags apply by the rule every other verb uses:
    `--tls-ca`, else the data directory's CA, plus an optional client pair.
  - `object list [bucket]` takes zero or one argument; `--prefix` narrows
    within the bucket.
  - `object list-by-tenant` needs an explicit `--tenant`.
  - Keys are typed and shown as `<bucket>/<key>`.

### Changed

- A put, copy or batch put replaces an existing object only when the caller
  also holds `objstore:delete` (#1673). A caller with `objstore:put` alone
  creates objects; for a key that exists it gets an already-exists error and
  the stored object is unchanged.
- The SDK's object client refuses a delete whose `Permanent` is false before it
  sends anything, and so do its gRPC, REST and QUIC transports.
- The gRPC object calls act for the tenant named in `x-tenant-id` metadata. A
  request whose tenant field names another one is an invalid argument, and the
  SDK's gRPC object calls refuse it before they send.
- The SDK's MCP object calls act in the tenant bound to the context, and a
  request that names another one is refused.
- Listing by tenant and the tenant usage work for the system tenant, which got
  an error: they cover its own objects and no other tenant's.
- The SDK's MCP batch put refuses a batch whose objects name different tenants
  or target backends before it sends anything.
- With `--transport embedded` the caller of the object verbs is the node's local
  operator, acting for the system tenant; another `--tenant` is refused.
- Six `quicbaas object` verbs run through the Go SDK on every transport
  (#1673): `put`, `get`, `delete`, `head`, `list` and `list-by-tenant`. The
  other verbs are not served yet and answer with an unsupported-transport
  error: `list-by-tag`, `metadata get`, `metadata update`, `copy`, `archive`,
  `restore`, `verify`, `replicate`, `migrate`, `stats`, `lifecycle set` and
  `lifecycle get`.
- With `--transport embedded` the object verbs keep their objects in the store
  that `--data-dir` or `QUICBAAS_EMBEDDED_DATA_DIR` names, else under
  `embedded` in the configured `storage.data_dir`. The objects are encrypted
  on disk with a key of the node's own KMS. A store whose key cannot be used
  does not open; one that was used before and has lost its key names the key to
  restore. A directory another user owns or can write to is refused. An object
  an earlier build stored unencrypted is refused on read: put it again.
- The SDK's object `ListByTenant` lists the tenant bound to the context when
  the request names none, and refuses a request that names another one.
- The SDK's REST and MCP object transports refuse a redirect that leaves the
  configured server, and one that changes the HTTP method: a put or a delete
  answered with 301, 302 or 303 gets an error and is not sent on as a GET.
- The SDK's REST and QUIC object calls accept a key with a `.` or `..` segment
  after its namespace, and take no redirect answer for an object: a client that
  does not follow redirects gets an error.
- The REST `GET /api/v1/objects/by-tenant/{tenant}` route needs `objstore:list` instead of
  `objstore:get`.
- GetObject and HeadObject carry the tenant, the times, the backend and the
  replica count. DeleteObject reports `permanent` and the size of
  the deleted object. REST GET and HEAD send them as headers, including `X-Tenant-ID`. REST GET sends `X-Object-Tags` only
  with `?metadata=true`. A tag-encoding failure answers with the standard
  internal-error body.
- The SDK's REST object transport sends requests over https only (plain http
  only to a loopback host). The gRPC and MCP transports send put and delete
  once and retry only reads. Over MCP this rule and the redirect rule also hold
  for a call that gives the full tool name (`quicbaas_object_put`), whatever
  service it names, and its numbers keep their exact digits.
- An object delete removes every copy its catalog entry names at the moment the
  entry is removed, also one another node added while the delete ran. A delete
  that finds the entry already gone answers not found.
- MCP `object_delete` refuses a `permanent` argument that is present and not
  `true`.
- `QUICBAAS_OBJECT_STORAGE_ENABLED` turns object storage on by environment as
  `QUICBAAS_OBJECTSTORAGE_ENABLED` does. A node that sets both to different
  values does not start; the error names both. Each accepts `yes`, `on`, `no`
  and `off` in any case besides `true`, `1`, `false` and `0`, also over a
  config file that sets `object_storage.enabled`. Any other value refuses the
  start.
