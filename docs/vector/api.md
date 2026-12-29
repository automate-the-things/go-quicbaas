# Vector — API

> **Status: NORMATIVE** · Last verified: 2026-08-19
> The capability on every transport, with permissions. Feature folder: `docs/vector/`.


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

### `quicbaas.Vector` — SDK package `sdk/go/client/vector`

Dedicated transport handlers: rest=yes, grpc=yes, mcp=yes; embedded routes registered: 22; MCP tools registered server-side: 23.

MCP tools: `qrdb_vector_batch_delete`, `qrdb_vector_batch_upsert`, `qrdb_vector_create_namespace`, `qrdb_vector_delete`, `qrdb_vector_delete_namespace`, `qrdb_vector_get`, `qrdb_vector_get_namespace_info`, `qrdb_vector_list`, `qrdb_vector_list_namespaces`, `qrdb_vector_rebuild_index`, `qrdb_vector_search_by_id`, `qrdb_vector_search_similar`, `qrdb_vector_update_metadata`, `qrdb_vector_upsert`, `quicbaas_vector_admin_compact_namespace`, `quicbaas_vector_admin_export_vectors`, `quicbaas_vector_admin_get_cluster_stats`, `quicbaas_vector_admin_get_compaction_progress`, `quicbaas_vector_admin_import_vectors`, `quicbaas_vector_get_index_progress`, `quicbaas_vector_get_stats`, `quicbaas_vector_health`, `quicbaas_vector_update_namespace`

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `BatchDelete` | `DELETE /api/v1/vector/namespaces/{namespace}/vectors/batch` | yes | yes | yes | `quicbaas.Vector/BatchDelete` | `vector:batch_delete` |
| `BatchUpsert` | `POST /api/v1/vector/namespaces/{namespace}/vectors/batch` | yes | yes | yes | `quicbaas.Vector/BatchUpsert` | `vector:batch_upsert` |
| `Compact` | `POST /api/v1/vector/admin/compact` | yes | yes | yes | `quicbaas.Vector/Compact` | `vector:compact` |
| `CreateNamespace` | `POST /api/v1/vector/namespaces` | **no** | yes | yes | `quicbaas.Vector/CreateNamespace` | — |
| `Delete` | `DELETE /api/v1/vector/namespaces/{namespace}/vectors/{id}` | yes | yes | yes | `quicbaas.Vector/Delete` | `vector:delete` |
| `DeleteNamespace` | `DELETE /api/v1/vector/namespaces/{namespace}` | yes | yes | yes | `quicbaas.Vector/DeleteNamespace` | `vector:namespace_delete` |
| `Export` | `POST /api/v1/vector/export` *(default branch)* | **no** | yes | yes | `quicbaas.Vector/Export` | — |
| `Get` | `GET /api/v1/vector/namespaces/{namespace}/vectors/{id}` | yes | yes | yes | `quicbaas.Vector/Get` | `vector:get` |
| `GetCompactionProgress` | `GET /api/v1/vector/admin/compact/progress` | yes | yes | yes | `quicbaas.Vector/GetCompactionProgress` | `vector:get_compaction_progress` |
| `GetIndexProgress` | `GET /api/v1/vector/namespaces/{namespace}/index/progress` | yes | yes | yes | `quicbaas.Vector/GetIndexProgress` | `vector:get_rebuild_progress` |
| `GetNamespaceInfo` | `GET /api/v1/vector/namespaces/{namespace}` | yes | yes | yes | `quicbaas.Vector/GetNamespaceInfo` | `vector:namespace_info` |
| `GetStats` | `POST /api/v1/vector/getstats` *(default branch)* | **no** | yes | yes | `quicbaas.Vector/GetStats` | — |
| `HybridSearch` | `POST /api/v1/vector/hybrid-search` | yes | yes | yes | `quicbaas.Vector/HybridSearch` | `vector:hybrid_search` |
| `Import` | `POST /api/v1/vector/import` *(default branch)* | **no** | yes | yes | `quicbaas.Vector/Import` | — |
| `List` | `POST /api/v1/vector/list` *(default branch)* | **no** | yes | yes | `quicbaas.Vector/List` | — |
| `ListNamespaces` | `GET /api/v1/vector/namespaces` | **no** | yes | yes | `quicbaas.Vector/ListNamespaces` | — |
| `RebuildIndex` | `POST /api/v1/vector/namespaces/{namespace}/index/rebuild` | yes | yes | yes | `quicbaas.Vector/RebuildIndex` | `vector:rebuild_index` |
| `SearchByID` | `POST /api/v1/vector/namespaces/{namespace}/search/by-id/{id}` | yes | yes | yes | `quicbaas.Vector/SearchByID` | `vector:search_by_id` |
| `SearchByMetadata` | `POST /api/v1/vector/search-by-metadata` | yes | yes | yes | `quicbaas.Vector/SearchByMetadata` | `vector:search_by_metadata` |
| `SearchSimilar` | `POST /api/v1/vector/namespaces/{namespace}/search/similar` | yes | yes | yes | `quicbaas.Vector/SearchSimilar` | `vector:search_similar` |
| `UpdateMetadata` | `PUT /api/v1/vector/namespaces/{namespace}/vectors/{id}/metadata` | yes | yes | yes | `quicbaas.Vector/UpdateMetadata` | `vector:update_metadata` |
| `Upsert` | `POST /api/v1/vector/namespaces/{namespace}/vectors` | **no** | yes | yes | `quicbaas.Vector/Upsert` | — |

### go-qrdb's vector and HNSW service — `sdk/go/qrdb_vector.go`

The Unix socket of a node without network serving answers go-qrdb's own
`qrdb.v1.QRDBService/Vector*` RPCs. Each call resolves the caller's tenant and
database through the node's scoped registry, takes the permission go-qrdb
declares for the RPC (`vector:upsert`, `vector:search_similar`, ...) and is
refused while the node is absent or sealed.

`Search().QRDBVector()` returns go-qrdb's own `VectorClient` on all six
transports. REST, QUIC and MCP calls ride this SDK's transport. gRPC and the
Unix socket use go-qrdb's client and send the bearer set by `WithAuthToken` as
the call's only `authorization` value: one already on the caller's context is
replaced, the context's other metadata is sent as it is, and the caller's
context is not changed. A closed client, an embedded client without a node,
and a transport installed by `NewClientWithTransport` that is not REST, QUIC or
MCP return an invalid-input or unavailable error, never an unauthenticated
client.

The embedded client calls the node in the same process. A call acts for the
tenant its context carries (`transport.ContextWithTenant`, go-qrdb's own tenant
binding, the go-qrdb identity's tenant or the authenticated QuicBaaS subject's
tenant), else for the client's `WithTenant` tenant. A context whose carriers
name different tenants, or whose go-qrdb identity carries no tenant, is refused
as forbidden. An authenticated subject without a tenant is refused as forbidden
too unless the call binds its tenant itself: the `WithTenant` tenant never
stands in for it. A call that names no tenant and has no `WithTenant` is
refused as invalid input. None of them reaches the node. A handle used after
`Close()` returns `*transport.ClosedError` on every call, whatever its context
carries. While the server is sealed every call, including one on a handle taken
before the seal, is refused; after unseal the same handle works
again.

Over MCP, go-qrdb's tools take fewer options than its other transports. An
option the tool cannot carry is refused with an invalid-input error that names
it, before the call is sent:

| Method | Refused over MCP |
|---|---|
| `CreateNamespace` | `metadata` |
| `ListVectors` | `id_prefix`, `include_vectors`, `include_metadata`, `consistency` |
| `UpdateMetadata` | `merge_metadata`, `delete_keys` |
| `SearchSimilar` | `metadata_filter`, `include_vectors`, `include_metadata` |
| `SearchByMetadata` | `filter_operator`, `include_vectors`, `include_metadata` |
| `HybridSearch` | `include_vectors`, `include_metadata` |
| `SearchByID` | `ef_search`, `min_score`, `metadata_filter`, `exclude_self`, `include_vectors`, `include_metadata` |
| `RebuildIndex` | `index_config`, `async` |
| `CompactNamespace` | `async`, `timeout_ms` |

A single vector ID or shard ID above 2^53 is refused over MCP too, because the
tool reads it as a floating-point number and would reach another vector. The
batch methods carry every ID exactly. `GetVector` over MCP returns the vector
only when `IncludeVector` is set and the metadata only when `IncludeMetadata`
is set, as on the other transports.

`QRDBClient.Vector()` returns the same `VectorClient` type, re-exported as
`quicbaas.QRDBVectorClient`. `sdk/go/qrdb_vector.go` re-exports every type a
call needs, so a consumer does not import go-qrdb:

- the request, response and result types, with a `QRDB` prefix (for example
  `QRDBCreateNamespaceRequest`, `QRDBSearchSimilarRequest` and
  `QRDBRebuildIndexRequest`)
- the namespace and vector error types, and `QRDBDimensionMismatchError` for a vector of the wrong dimension
- the distance metrics `QRDBDistanceCosine`, `QRDBDistanceEuclidean` and
  `QRDBDistanceDotProduct`
- the index types `QRDBIndexHNSW`, `QRDBIndexFlat` and `QRDBIndexIVFFlat`

HNSW parameters go in `QRDBCreateNamespaceRequest.IndexConfig` (for example
`m` and `ef_construction`) and in `QRDBSearchSimilarRequest.EfSearch`.
QuicBaaS's own `quicbaas.Vector` (above) is a parallel implementation. It
stays until the owner orders its removal.
