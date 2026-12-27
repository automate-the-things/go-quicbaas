# Data Services — API

> **Status: NORMATIVE** · Last verified: 2026-08-19
> The capability on every transport, with permissions. Feature folder: `docs/data-services/`.


## Transport matrix

Every row below is derived from source, not from prose. The columns mean:

- **SDK method** — the method name `sdk/go/client/<pkg>` passes to
  `transport.Request(ctx, serviceName, "<method>", req)`.
- **REST route (transport)** — where `sdk/go/transport/rest` sends it.
- **Served?** — whether that exact method+path pair is registered in the
  server's route table (`pkg/api/rest/*.go`). A **no** is a live SDK-to-server
  mismatch, not a documentation gap.
- **gRPC** — whether `sdk/go/transport/grpc` routes the service through a typed
  handler. **Unix inherits this column exactly**: the Unix transport is gRPC
  over `AF_UNIX` and delegates every `Request` to it
  (`sdk/go/transport/unix/transport.go:114`).
- **QUIC** is likewise not a separate column: `sdk/go/transport/quic` embeds
  `*rest.Transport` and swaps only the `http.Client` for an `http3.Transport`
  (`sdk/go/transport/quic/transport.go:86`), so every QUIC row is its REST row
  carried over HTTP/3. See the caveat in
  [../multiprotocol-api/architecture.md](../multiprotocol-api/architecture.md):
  **no component in this repository serves HTTP/3 today.**
- **MCP** — whether the SDK routes the service to an MCP tool; the registered
  server-side tool names are listed above the table.
- **Embedded** — the `service/method` key registered in
  `sdk/go/transport/embedded/transport.go`.
- **Permission** — `resource:action` from
  `pkg/api/rest/routes_permissions_generated.go`.

### go-qrdb's data services — `Client.QRDBData()`

`Client.QRDBData()` returns `QRDBDataService`, whose accessors are go-qrdb's
own clients by alias, carried on the transport the QuicBaaS client was built
with (the embedded go-qrdb node when it is built `WithEmbeddedQRDB`):

| Accessor | Returns (alias of go-qrdb `sdk/go/transport`) |
|---|---|
| `KV()` | `QRDBKVClient` (`KVClient`) |
| `Batch()` | `QRDBBatchClient` (`BatchClient`) |
| `Transaction()` | `QRDBTransactionClient` (`TransactionClient`) |
| `MVCC()` | `QRDBMVCCClient` (`MVCCClient`) |
| `Collections()` | `QRDBCollectionClient` (`CollectionClient`) |
| `Index()` | `QRDBIndexClient` (`IndexClient`) |

go-quicbaas wraps none of them; the go-qrdb SDK client (`*QRDBClient`) is
the service. Permissions are go-qrdb's.

Over a Unix socket with TLS (`WithUnix` and `WithTLSConfig`), `QRDBData()`
dials gRPC's `unix://` target, whose default TLS verification name is
`localhost`. The certificate the server issues itself names `localhost`;
an operator certificate (`security.tls_cert_file` and `security.tls_key_file`) is served as
it is and may not. Against such a certificate, set `ServerName` in the
`tls.Config` passed to `WithTLSConfig` to a DNS name the certificate
carries; the client then verifies the certificate against that name. A
certificate that names neither is not refused at once: each call waits
until its timeout (`WithTimeout`) ends it.

#### `QRDBCreateIfAbsent`

```go
func QRDBCreateIfAbsent(ctx context.Context, kv QRDBKVClient, key string, value []byte) (created bool, err error)
```

Writes `value` under `key` only when the key is absent. `kv` is what
`QRDBData().KV()` returns. The store decides atomically, in its state
machine, so the outcome holds for every client across processes and nodes;
the call never runs `Exists` then `Put`. Of several clients racing one
initially absent key (other processes over gRPC, the in-process client),
every call that returns without an error is told the store's decision: at
most one is told `true`, the others are told `false`, and the key holds the
winner's value.

InvalidInput, Unimplemented and the embedded client's local tenant refusal
(Forbidden) are returned before any request is sent: the call wrote
nothing. The embedded client prepares the call's tenant before it reaches
the node: a context that binds conflicting tenants (for example a go-qrdb
binding of one tenant and a QuicBaaS SDK binding of another), or a tenant
the embedded data service does not serve, is refused Forbidden without
dispatch, and a read with the same binding is refused the same way, so a
read-back cannot help and is not needed. Any other error, such as a
deadline, a cancellation or a transport failure, may come after the
request reached the store, and then leaves the outcome unknown. The node
may have committed the write and lost the reply: the key then holds this
caller's value, no caller was told `true`, and a retry is told `false`.
Only after such an error, where dispatch is uncertain, read the key to
learn whether it holds the value written.

- `true`, nil: this call stored the value.
- `false`, nil: the key already existed and was left as it was.
- InvalidInput: `kv` is nil or `key` is empty; nothing was sent.
- Unimplemented: `kv` does not offer go-qrdb's store-decided `PutIfAbsent`
  (`QRDBGuardedKVClient`, alias of `GuardedKVClient`); nothing was sent.
- Forbidden from the embedded client: the call's context binds conflicting
  tenants, or a tenant the embedded data service does not serve; nothing
  was sent.
- Forbidden from the node: the tenant guard refused the key, as it does
  for `Put`.
- Forbidden: the tenant guard refused the key, as it does for `Put`.

Permission: `kv:put`. Transports: embedded, gRPC and Unix serve it, with or
without an auth token (gRPC method `/qrdb.v1.QRDBService/PutIfAbsent`).
REST, QUIC and MCP are not served by go-quicbaas yet (#3064).

### `quicbaas.KV` — SDK package `sdk/go/client/kv`

Dedicated transport handlers: rest=yes, grpc=yes, mcp=no; embedded routes registered: 6; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `Delete` | `DELETE /api/v1/entities/{type}/{id}` | yes | yes | MISSING | yes | `kv:delete` |
| `Get` | `GET /api/v1/entities/{type}/{id}` | yes | yes | MISSING | yes | `kv:get` |
| `List` | `GET /api/v1/entities/{type}` | **no** | yes | MISSING | yes | — |
| `Put` | `POST /api/v1/entities/{type}` | **no** | yes | MISSING | yes | — |
| `Watch` | `POST /api/v1/kv/watch` | **no** | yes | MISSING | yes | — |

### `quicbaas.Batch` — SDK package `sdk/go/client/batch`

Dedicated transport handlers: rest=no, grpc=no, mcp=no; embedded routes registered: 3; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `Delete` | `POST /api/v1/batch/delete` | yes | MISSING | MISSING | yes | `batch:execute` |
| `Execute` | `POST /api/v1/batch/execute` *(default branch)* | **no** | MISSING | MISSING | MISSING | — |
| `Get` | `POST /api/v1/batch/get` | yes | MISSING | MISSING | yes | `batch:execute` |
| `Put` | `POST /api/v1/batch/put` | yes | MISSING | MISSING | yes | `batch:execute` |

### `quicbaas.Transaction` — SDK package `sdk/go/client/transaction`

Dedicated transport handlers: rest=no, grpc=no, mcp=no; embedded routes registered: 1; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `Execute` | `POST /api/v1/transaction/execute` | **no** | MISSING | MISSING | yes | — |

### `quicbaas.Query` — SDK package `sdk/go/client/query`

Dedicated transport handlers: rest=no, grpc=no, mcp=no; embedded routes registered: 3; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `Execute` | `POST /api/v1/query/execute` *(default branch)* | **no** | MISSING | MISSING | yes | — |


## REST replies of the KV routes

- `PUT` and `POST /api/v1/kv/{type}/{key}` take a JSON body: an object with a
  `value` field, or the value itself. A body that is not JSON is answered 400
  with the reason, and nothing is stored.
- `POST /api/v1/batch/put` answers `success` once every entity is stored, and
  one item per entity with `id`, `entity_type` and `timestamp`. An item has no
  `created` field: the store does not report whether the entity was new.
- An item of `GET /api/v1/entities/{type}/`, `GET /api/v1/query/{type}/{index}`
  and `POST /api/v1/query/range` has `id`, `entity_type` and `data`. Its
  `timestamp`, the time of the last change, is absent where the store reports
  no such time, which is the case for all three routes today.

## REST API

Base URL: `/v1/databases`

All endpoints require authentication via Bearer token. Database operations
are scoped to the tenant extracted from the JWT unless overridden by an
admin.

### Create Database

```http
POST /v1/databases
```

#### Request Body

```json
{
  "name": "orders",
  "engine": "kv",
  "backend": "raft",
  "etcd": {
    "enabled": true,
    "listen_addr": ":2379",
    "advertise_urls": ["https://node1:2379"]
  },
  "barrier": {
    "enabled": true
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `name` | string | Yes | Database name (alphanumeric, hyphens, underscores) |
| `engine` | string | No | Engine type: `kv`, `timeseries`, `vector` (default: `kv`) |
| `backend` | string | No | Backend type: `memory`, `file`, `pebble`, `raft` (default: `raft`) |
| `etcd` | object | No | etcd protocol configuration |
| `barrier` | object | No | Barrier encryption configuration |

#### Response

**201 Created**

```json
{
  "name": "acme_orders",
  "tenant_id": "acme",
  "engine": "kv",
  "backend": "raft",
  "shard_id": 104,
  "purpose": "user",
  "status": "open"
}
```

### List Databases

```http
GET /v1/databases
```

Returns databases for the authenticated tenant.

#### Response

**200 OK**

```json
{
  "databases": [
    {
      "name": "acme_orders",
      "tenant_id": "acme",
      "engine": "kv",
      "backend": "raft",
      "shard_id": 104,
      "purpose": "user",
      "status": "open"
    }
  ]
}
```

### Get Database

```http
GET /v1/databases/{name}
```

#### Response

**200 OK**

```json
{
  "name": "acme_orders",
  "tenant_id": "acme",
  "engine": "kv",
  "backend": "raft",
  "shard_id": 104,
  "purpose": "user",
  "status": "open",
  "created": "2026-03-10T14:30:00Z",
  "updated": "2026-03-10T14:30:00Z"
}
```

### Drop Database

```http
DELETE /v1/databases/{name}
```

#### Response

**200 OK**

```json
{
  "name": "acme_orders",
  "dropped": true
}
```

### Update Protocol

```http
PATCH /v1/databases/{name}/protocol
```

#### Request Body

```json
{
  "mysql": {
    "enabled": true,
    "port": 3306
  },
  "postgresql": {
    "enabled": true,
    "port": 5432
  }
}
```

### Update Etcd

```http
PATCH /v1/databases/{name}/etcd
```

#### Request Body

```json
{
  "enabled": true,
  "listen_addr": ":2379",
  "advertise_urls": ["https://node1:2379"]
}
```

### Update Raft

```http
PATCH /v1/databases/{name}/raft
```

#### Request Body

```json
{
  "election_rtt": 10,
  "heartbeat_rtt": 1
}
```

### Update Barrier

```http
PATCH /v1/databases/{name}/barrier
```

#### Request Body

```json
{
  "enabled": true,
  "key_id": "dek:tenant:acme:db:orders"
}
```

### Update Connection

```http
PATCH /v1/databases/{name}/connection
```

#### Request Body

```json
{
  "max_connections": 200,
  "idle_timeout": "60s"
}
```

---

## REST Endpoints Summary

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/v1/databases` | Create a new database |
| `GET` | `/v1/databases` | List all databases |
| `GET` | `/v1/databases/{name}` | Get database info |
| `DELETE` | `/v1/databases/{name}` | Drop a database |
| `PATCH` | `/v1/databases/{name}/protocol` | Update protocol settings |
| `PATCH` | `/v1/databases/{name}/etcd` | Update etcd protocol |
| `PATCH` | `/v1/databases/{name}/raft` | Update Raft config |
| `PATCH` | `/v1/databases/{name}/barrier` | Update barrier encryption |
| `PATCH` | `/v1/databases/{name}/connection` | Update connection settings |

---

## gRPC RPCs

Service: `quicbaas.database.v1.DatabaseService`

| RPC | Request | Response | Description |
|-----|---------|----------|-------------|
| `DatabaseCreate` | `DatabaseCreateRequest` | `DatabaseCreateResponse` | Create a database |
| `DatabaseGet` | `DatabaseGetRequest` | `DatabaseGetResponse` | Get database info |
| `DatabaseList` | `DatabaseListRequest` | `DatabaseListResponse` | List databases |
| `DatabaseDrop` | `DatabaseDropRequest` | `DatabaseDropResponse` | Drop a database |
| `DatabaseUpdateProtocol` | `DatabaseUpdateProtocolRequest` | `DatabaseUpdateProtocolResponse` | Update protocol |
| `DatabaseUpdateEtcd` | `DatabaseUpdateEtcdRequest` | `DatabaseUpdateEtcdResponse` | Update etcd |
| `DatabaseUpdateRaft` | `DatabaseUpdateRaftRequest` | `DatabaseUpdateRaftResponse` | Update Raft |
| `DatabaseUpdateBarrier` | `DatabaseUpdateBarrierRequest` | `DatabaseUpdateBarrierResponse` | Update barrier |
| `DatabaseUpdateConnection` | `DatabaseUpdateConnectionRequest` | `DatabaseUpdateConnectionResponse` | Update connection |

---

## QUIC Methods

| Method | Description |
|--------|-------------|
| `db.Create` | Create a new database |
| `db.Get` | Get database metadata |
| `db.List` | List all databases |
| `db.Drop` | Drop a database |
| `db.UpdateProtocol` | Update protocol settings |
| `db.UpdateEtcd` | Update etcd protocol |
| `db.UpdateRaft` | Update Raft config |
| `db.UpdateBarrier` | Update barrier encryption |
| `db.UpdateConnection` | Update connection settings |

---

## MCP Tools

| Tool | Description |
|------|-------------|
| `qrdb_database_create` | Create a new database |
| `qrdb_database_list` | List all databases |
| `qrdb_database_get` | Get database info |
| `qrdb_database_drop` | Drop a database |
| `qrdb_database_update_protocol` | Update protocol config |
| `qrdb_database_update_etcd` | Update etcd protocol |
| `qrdb_database_update_raft` | Update Raft config |
| `qrdb_database_update_barrier` | Update barrier encryption |
| `qrdb_database_update_connection` | Update connection settings |

### MCP Tool Example: qrdb_database_create

**Input:**

```json
{
  "name": "orders",
  "engine": "kv",
  "backend": "raft",
  "barrier_enabled": true
}
```

**Output:**

```json
{
  "name": "acme_orders",
  "tenant_id": "acme",
  "engine": "kv",
  "backend": "raft",
  "shard_id": 104,
  "status": "open"
}
```

---

## Error Codes

| HTTP Status | gRPC Code | Description |
|-------------|-----------|-------------|
| 400 | `INVALID_ARGUMENT` | Invalid database name, engine, or backend |
| 403 | `PERMISSION_DENIED` | Platform shard access denied or tenant mismatch |
| 404 | `NOT_FOUND` | Database not found |
| 409 | `ALREADY_EXISTS` | Database already exists |
| 500 | `INTERNAL` | Internal server error |

The gRPC column is the gRPC status code. REST returns no upper-case code.

### Error Response Format

REST returns the flat error body described in
[Error Handling](../multiprotocol-api/api.md#error-handling). A 404 carries no
`code` field:

```json
{
  "error": "resource not found: entity.get: not_found: database 'acme_orders' not found",
  "timestamp": "2026-10-12T12:00:00Z",
  "request_id": "…",
  "retryable": false
}
```

---

## Cross-References

- [Database CLI Reference](cli.md)
- [Multi-Tenant Architecture](../multi-tenancy/architecture.md)
- Per-Database Encryption
