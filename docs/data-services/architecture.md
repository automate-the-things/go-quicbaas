# Data Services — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/data-services/`.

QuicBaaS serves entity data on its own transports and stores it in
go-qrdb. Storage engines, key encoding, codecs, indexes, Raft state
machines, write modes, transactions, the entity DAO and tenant database
management are go-qrdb's. See go-qrdb's
[Key-Value](https://github.com/automate-the-things/go-qrdb/blob/main/docs/key-value/architecture.md),
[Databases](https://github.com/automate-the-things/go-qrdb/blob/main/docs/databases/architecture.md),
[Storage engines](https://github.com/automate-the-things/go-qrdb/blob/main/docs/storage-engines/architecture.md),
[Secondary indexes](https://github.com/automate-the-things/go-qrdb/blob/main/docs/secondary-indexes/architecture.md),
[Transactions](https://github.com/automate-the-things/go-qrdb/blob/main/docs/transactions/architecture.md)
and [Clustering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/clustering/architecture.md).

## Components

| Component | Where | Role |
|---|---|---|
| `quicbaas data`, `quicbaas txn` | `cmd/quicbaas` | Command line; see [CLI](cli.md). |
| Entity service clients | `sdk/go/client/kv`, `batch`, `transaction`, `query` | SDK clients for the QuicBaaS entity services. |
| `Client.QRDBData()` | `sdk/go` | go-qrdb's own KV, batch, transaction, MVCC, collection and index clients, carried on the QuicBaaS client's transport. |
| `Client.DataStore()`, `NewDAO` | `sdk/go` | A go-qrdb key-value store and go-qrdb's typed entity DAO over it. |
| REST handlers | `pkg/api/rest` | `/api/v1/kv`, `/api/v1/entities`, `/api/v1/batch`, `/api/v1/query`, `/api/v1/transaction`. |
| gRPC service `quicbaas.v1.QuicBaaS` | `api/proto/quicbaas.proto` | `Put`, `Get`, `Delete`, `List`, `Watch`, `Query`, `ScanIndex`, `BatchPut`, `BatchGet`, `BatchDelete`, `BatchExecute`, `StreamBatchPut`, `Transaction` and others. The Unix socket serves the same methods. |
| MCP tools | server MCP registry | `quicbaas_kv_*`, `quicbaas_batch_*`, `quicbaas_query`, `quicbaas_scan_index` (answers not implemented), `quicbaas_transaction`. |
| Service layer | `pkg/service` (`service.QuicBaaS`) | The one interface every transport handler calls. It stores through go-qrdb. |
| Tenant databases | `pkg/server` (`startDatabases`) | Opens go-qrdb's database manager and wraps its database service for the service layer. |

Every call, its form on each transport and its permission is in the
[API reference](api.md).

## Request path

1. A client sends a request on REST, QUIC, gRPC, the Unix socket or MCP,
   or calls the embedded SDK in process.
2. The transport authenticates the caller, checks the permission and
   resolves the caller's tenant.
3. The handler converts the request to a service-layer request and calls
   `service.QuicBaaS`.
4. The service layer reads or writes go-qrdb's store for that tenant.

## REST key handling

The REST KV routes take a string key in the path. The handler hashes
`<type>:<key>` with FNV-1a to the numeric entity ID and stores the value
wrapped as `{"_key": "<key>", "_value": <value>}`, so a read returns the
original key. A REST key is always hashed, even when it is a number. An
entity written by numeric ID on another transport is therefore not found
by the same number on `/api/v1/kv`.

## go-qrdb on the node

A QuicBaaS node also serves go-qrdb's built-in REST surface: top-level
paths such as `/kv`, `/batch`, `/index`, `/sql` and `/watch`, and
everything under `/v1` (for example `/v1/databases`). A host module may
not register a route whose first path segment is one of go-qrdb's; its
routes belong under `/api/v1/<module>/`.

## Tenant databases

The database subsystem starts only when `databases.enabled` is true. It
opens every database found under `databases.data_dir`; a database that
fails to open is logged and left closed, and the server still starts.

The server uses only the first two keys below. It reads the other six from
the configuration, but no code applies them: setting one changes nothing.

| Key | Default | Meaning |
|---|---|---|
| `databases.enabled` | `false` | Start the database subsystem |
| `databases.data_dir` | `data` | Root directory of tenant databases; when set empty, `<storage.data_dir>/databases` |
| `databases.max_per_tenant` | `50` | Maximum databases per tenant |
| `databases.default_backend` | `pebble` | Backend of a new database |
| `databases.default_engine` | `kv` | Engine of a new database |
| `databases.allowed_engines` | `kv`, `timeseries`, `vector` | Engines tenants may choose |
| `databases.allowed_backends` | `memory`, `pebble` | Backends tenants may choose |
| `databases.enable_per_database_encryption` | `true` | Barrier encryption per database |

## Related

- [User guide](user.md)
- [API reference](api.md)
- [CLI reference](cli.md)
- [Engineering](engineering.md)
