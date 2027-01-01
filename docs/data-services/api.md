# Data Services — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/data-services/`.

go-qrdb owns the database itself: database management (`/v1/databases`,
the `qrdb_database_*` MCP tools), key-value, collections, indexes, MVCC and
time series. A QuicBaaS node serves go-qrdb's built-in REST surface under
`/v1`. See go-qrdb's
[Databases API](https://github.com/automate-the-things/go-qrdb/blob/main/docs/databases/api.md)
for those routes, schemas and errors.

This page covers what go-quicbaas adds: the `Client.QRDBData()` accessor in
the Go SDK, `QRDBCreateIfAbsent`, and the QuicBaaS entity services
`quicbaas.KV`, `quicbaas.Batch`, `quicbaas.Transaction` and `quicbaas.Query`.

## How the columns are read

- **SDK method**: the method the SDK client in `sdk/go/client/<pkg>` passes
  to `transport.Request` (or `RequestStream`).
- **REST**: the method and path `sdk/go/transport/rest` sends, and whether
  the server's route table (`pkg/api/rest/routes.go`) serves that pair.
- **QUIC**: `sdk/go/transport/quic` embeds the REST transport and only swaps
  its HTTP client for an HTTP/3 one, so a QUIC row is its REST row over
  HTTP/3, on the REST port.
- **gRPC**: whether `sdk/go/transport/grpc` reaches a method of the
  `quicbaas.v1.QuicBaaS` service (`api/proto/quicbaas.proto`).
- **Unix**: the Unix transport is the gRPC transport over a Unix socket, so
  it matches the gRPC column.
- **MCP**: the tool name `sdk/go/transport/mcp` calls, and whether the
  server registers it (`pkg/api/mcp/tools.go`).
- **Embedded**: whether `sdk/go/transport/embedded` registers the
  `service/method` key.
- **Permission**: `resource:action` from
  `pkg/api/rest/routes_permissions_generated.go` (REST),
  `pkg/api/grpc/authz_mapping.go` (gRPC) and `pkg/api/mcp/authz_qrdb.go`
  (MCP). One value means all three agree.

## go-qrdb data services: `Client.QRDBData()`

`Client.QRDBData()` returns `(QRDBDataService, error)`. Each accessor is a
go-qrdb SDK client, by type alias, carried on the transport the QuicBaaS
client was built with (the embedded go-qrdb node when the client is built
with `WithEmbeddedQRDB`):

| Accessor | Returns (alias of go-qrdb `sdk/go/transport`) |
|---|---|
| `KV()` | `QRDBKVClient` (`KVClient`) |
| `Batch()` | `QRDBBatchClient` (`BatchClient`) |
| `Transaction()` | `QRDBTransactionClient` (`TransactionClient`) |
| `MVCC()` | `QRDBMVCCClient` (`MVCCClient`) |
| `Collections()` | `QRDBCollectionClient` (`CollectionClient`) |
| `Index()` | `QRDBIndexClient` (`IndexClient`) |

Their methods and permissions are go-qrdb's. go-quicbaas adds only the
caller's credentials and tenant to a call:

- Over gRPC and Unix, a token set with `WithAuthToken` rides each call.
- Over REST, QUIC and MCP, `QRDBData()` returns Unimplemented when the
  client has a token (`WithAuthToken`; on MCP also `WithMCPAuthToken` and
  `WithMCPCredentials`).
- The embedded client refuses (Forbidden) a call for a tenant other than
  the system tenant, unless the data service it was given resolves tenants
  (`QRDBTenantResolvingData`).

Over a Unix socket with TLS (`WithUnix` and `WithTLSConfig`), `QRDBData()`
dials gRPC's `unix://` target, whose default TLS verification name is
`localhost`. The certificate the server issues itself names `localhost`.
An operator certificate (`security.tls_cert_file` and
`security.tls_key_file`) is served as it is and may not. Against such a
certificate, set `ServerName` in the `tls.Config` passed to `WithTLSConfig`
to a DNS name the certificate carries. A certificate that names neither is
not refused at once: each call waits until its timeout (`WithTimeout`)
ends it.

### `QRDBCreateIfAbsent`

```go
func QRDBCreateIfAbsent(ctx context.Context, kv QRDBKVClient, key string, value []byte) (created bool, err error)
```

Writes `value` under `key` only when the key is absent. `kv` is what
`QRDBData().KV()` returns. The store decides atomically, in its state
machine, so the outcome holds for every client across processes and nodes;
the call never runs `Exists` then `Put`. Of several clients racing one
absent key, at most one call is told `true`, the others are told `false`,
and the key holds the winner's value.

- `true`, nil: this call stored the value.
- `false`, nil: the key already existed and was left as it was.
- InvalidInput: `kv` is nil or `key` is empty. Nothing was sent.
- Unimplemented: `kv` does not offer go-qrdb's store-decided `PutIfAbsent`
  (`QRDBGuardedKVClient`, alias of `GuardedKVClient`). Nothing was sent.
- Forbidden from the embedded client: the call's context binds conflicting
  tenants (for example a go-qrdb binding of one tenant and a QuicBaaS SDK
  binding of another), or a tenant the embedded data service does not
  serve. Nothing was sent.
- Forbidden from the node: the tenant guard refused the key, as it does
  for `Put`.
- Any other error (a deadline, a cancellation, a transport failure) may
  come after the request reached the store, and leaves the outcome
  unknown: the node may have committed the write and lost the reply. Only
  after such an error, read the key to learn whether it holds the value
  written.

| Capability | REST | QUIC | gRPC | Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| `QRDBCreateIfAbsent` | MISSING | MISSING | `/qrdb.v1.QRDBService/PutIfAbsent` | as gRPC | MISSING | yes | `kv:put` |

## `quicbaas.KV`: SDK package `sdk/go/client/kv`

| SDK method | REST | QUIC | gRPC (`QuicBaaS`) | Unix | MCP tool | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| `Put` | `PUT /api/v1/kv/{type}/{id}` | as REST | `Put` | as gRPC | `quicbaas_kv_put` | yes | `kv:put` |
| `Get` | `GET /api/v1/kv/{type}/{id}` | as REST | `Get` | as gRPC | `quicbaas_kv_get` | yes | `kv:get` |
| `Delete` | `DELETE /api/v1/kv/{type}/{id}` | as REST | `Delete` | as gRPC | `quicbaas_kv_delete` | yes | `kv:delete` |
| `List` | `GET /api/v1/kv/{type}` (the server serves it with and without a trailing slash) | as REST | `List` | as gRPC | `quicbaas_kv_list` | yes | REST `kv:get`, gRPC `kv:list`, MCP `kv:range` |
| `Watch`, `WatchPrefix` (stream) | MISSING | MISSING | MISSING: the SDK opens `/quicbaas.KV/Watch`, which the server does not register; the server's method is `QuicBaaS.Watch` | as gRPC | MISSING | yes | — |

The server also serves the entity routes `GET`, `PUT` and `DELETE
/api/v1/entities/{type}/{id}` and `GET` and `POST /api/v1/entities/{type}/`
(`kv:get`, `kv:put`, `kv:delete`). The SDK's dedicated KV handler does not
use them.

## `quicbaas.Batch`: SDK package `sdk/go/client/batch`

| SDK method | REST | QUIC | gRPC (`QuicBaaS`) | Unix | MCP tool | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| `Put` | `POST /api/v1/batch/put` | as REST | `BatchPut` | as gRPC | `quicbaas_batch_put` | yes | `batch:execute` |
| `Get` | `POST /api/v1/batch/get` | as REST | `BatchGet` | as gRPC | `quicbaas_batch_get` | yes | `batch:execute` |
| `Delete` | `POST /api/v1/batch/delete` | as REST | `BatchDelete` | as gRPC | `quicbaas_batch_delete` | yes | `batch:execute` |
| `Execute` | `POST /api/v1/batch/execute` | as REST | `BatchExecute` | as gRPC | `quicbaas_batch_execute` | yes | `batch:execute` |

## `quicbaas.Transaction`: SDK package `sdk/go/client/transaction`

| SDK method | REST | QUIC | gRPC (`QuicBaaS`) | Unix | MCP tool | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| `Execute` | MISSING: the SDK sends `POST /api/v1/transaction/execute`; the server serves `POST /api/v1/transaction` | as REST | MISSING: the gRPC transport answers Unimplemented; the server has `Transaction` | as gRPC | MISSING: the server's tool is `quicbaas_transaction`, which the SDK does not call | yes | `transaction:execute` |

## `quicbaas.Query`: SDK package `sdk/go/client/query`

| SDK method | REST | QUIC | gRPC (`QuicBaaS`) | Unix | MCP tool | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| `Execute` | `GET /api/v1/query/{type}/{index}` | as REST | `Query` | as gRPC | MISSING: the server's tool is `quicbaas_query`, which the SDK does not call | yes | REST `kv:range` (`GET /api/v1/query/{type}/{index}`), `index:scan` (`POST /api/v1/query/range`); gRPC and MCP `kv:range` |

The REST, QUIC, gRPC, Unix and embedded transports refuse a query that sets
`Limit` or `Cursor`, and every operator but equality: the query service
matches one value and serves no paging. REST and QUIC also refuse an empty
value, which the route does not take.

`POST /api/v1/query/range`, `QuicBaaS.ScanIndex`, the MCP tool
`quicbaas_scan_index` (`index:scan`) and the embedded stream
`quicbaas.Query/ScanIndex` serve the range query
([engineering.md](engineering.md#query)). gRPC takes no bounds, so it scans
every value of the field; its `page_size` is the limit, and a `page_token` is
refused. The embedded transport also serves the stream
`quicbaas.Query/Query`.

## REST replies of the KV routes

- `PUT` and `POST /api/v1/kv/{type}/{key}` take a JSON body: an object with a
  `value` field, or the value itself. An empty body, a body that is not JSON
  and a body that is not valid UTF-8 are answered 400 with the reason, and
  nothing is stored. To store a null, send the JSON `null`.
- `POST /api/v1/batch/put` answers `success` once every entity is stored, and
  one item per entity with `id`, `entity_type` and `timestamp`. An item has no
  `created` field: the store does not report whether the entity was new.
- An item of `GET /api/v1/entities/{type}/` and `GET
  /api/v1/query/{type}/{index}` has `id`, `entity_type` and `data`. Its
  `timestamp`, the time of the last change, is absent where the store reports
  no such time, which is the case for both routes today. `POST
  /api/v1/query/range` builds its items the same way.

## Related

- [Data Services CLI](cli.md)
- [Multi-Tenant Architecture](../multi-tenancy/architecture.md)
- [go-qrdb Databases API](https://github.com/automate-the-things/go-qrdb/blob/main/docs/databases/api.md)
