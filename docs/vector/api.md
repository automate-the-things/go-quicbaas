# Vector — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions.

## Transport matrix

The SDK column names the methods of `quicbaas.Vector`
(`sdk/go/client/vector`). Each method has the embedded key
`quicbaas.Vector/<method>`. REST paths start with `/api/v1/vector`; `{ns}` is
the namespace. `MISSING` means that the transport has no working operation.

| Capability | SDK method | REST | gRPC and Unix socket | MCP tool | Permission |
|---|---|---|---|---|---|
| Create a namespace | `CreateNamespace` | `POST /namespaces` | `CreateNamespace` | `qrdb_vector_create_namespace` | `vector:namespace_create` |
| List namespaces | `ListNamespaces` | `GET /namespaces` | `ListNamespaces` | `qrdb_vector_list_namespaces` | `vector:namespace_list` |
| Read a namespace | `GetNamespaceInfo` | `GET /namespaces/{ns}` | `GetNamespaceInfo` | `qrdb_vector_get_namespace_info` | `vector:namespace_info` |
| Update a namespace | MISSING | `PUT /namespaces/{ns}`, always refused | `UpdateNamespace`, always refused | `quicbaas_vector_update_namespace`, always refused | `vector:namespace_create` |
| Delete a namespace | `DeleteNamespace` | `DELETE /namespaces/{ns}` | `DeleteNamespace` | `qrdb_vector_delete_namespace` | `vector:namespace_delete` |
| Write a vector | `Upsert` | `POST /namespaces/{ns}/vectors`, `PUT /namespaces/{ns}/vectors/{id}` | `UpsertVector` | `qrdb_vector_upsert` | `vector:upsert` |
| Write a batch | `BatchUpsert` | `POST /namespaces/{ns}/vectors/batch` | `BatchUpsertVectors` | `qrdb_vector_batch_upsert` | `vector:batch_upsert` |
| Read a vector | `Get` | `GET /namespaces/{ns}/vectors/{id}` | `GetVector` | `qrdb_vector_get` | `vector:get` |
| List vectors | `List` | `GET /namespaces/{ns}/vectors` | `ListVectors` | `qrdb_vector_list` | `vector:list` |
| Change metadata | `UpdateMetadata` | `PUT /namespaces/{ns}/vectors/{id}/metadata` | `UpdateMetadata` | `qrdb_vector_update_metadata` | `vector:update_metadata` |
| Delete a vector | `Delete` | `DELETE /namespaces/{ns}/vectors/{id}` | `DeleteVector` | `qrdb_vector_delete` | `vector:delete` |
| Delete a batch | `BatchDelete` | `DELETE /namespaces/{ns}/vectors/batch` | `BatchDeleteVectors` | `qrdb_vector_batch_delete` | `vector:batch_delete` |
| Search by vector | `SearchSimilar` | `POST /namespaces/{ns}/search/similar` | `SearchSimilar` | `qrdb_vector_search_similar`, `quicbaas_vector_search` | `vector:search_similar` |
| Search by stored vector | `SearchByID` | `POST /namespaces/{ns}/search/by-id/{id}` | `SearchByID` | `qrdb_vector_search_by_id` | `vector:search_by_id` |
| Search by vector and metadata | `HybridSearch` | `POST /hybrid-search` | `HybridSearch` | MISSING | `vector:hybrid_search` |
| Search by metadata | `SearchByMetadata` | `POST /search-by-metadata` | `SearchByMetadata` | MISSING | `vector:search_by_metadata` |
| Rebuild the index | `RebuildIndex` | `POST /namespaces/{ns}/index/rebuild` | `RebuildIndex` | `qrdb_vector_rebuild_index` | `vector:rebuild_index` |
| Rebuild progress | `GetIndexProgress` | `GET /namespaces/{ns}/index/progress`, `GET /index/progress` | `GetIndexProgress` | `quicbaas_vector_get_index_progress` | `vector:get_rebuild_progress` |
| Namespace statistics | `GetStats` | `GET /namespaces/{ns}/stats` | `GetVectorStats` | `quicbaas_vector_get_stats` | `vector:get_index_stats` |
| Cluster statistics | MISSING | `GET /cluster/stats`, `GET /admin/stats/global` | `GetClusterStats` | `quicbaas_vector_admin_get_cluster_stats` | `vector:get_index_stats` |
| Compact a namespace | `Compact` | `POST /admin/compact` | `CompactNamespace` | `quicbaas_vector_admin_compact_namespace` | `vector:compact` |
| Compaction progress | `GetCompactionProgress` | `GET /admin/compact/progress` | `GetCompactionProgress` | `quicbaas_vector_admin_get_compaction_progress` | `vector:get_compaction_progress` |
| Export | `Export` | `POST /admin/export/{ns}` | `ExportVectors` | `quicbaas_vector_admin_export_vectors`, always refused | `vector:list` |
| Import | `Import` | `POST /admin/import/{ns}` | `ImportVectors` | `quicbaas_vector_admin_import_vectors`, always refused | `vector:batch_upsert` |
| Health | MISSING | `GET /health` | `Health` | `quicbaas_vector_health` | `vector:namespace_list` |

- The Unix socket carries gRPC.
- QUIC is the REST row over HTTP/3, on the REST port; see
  [the multiprotocol page](../multiprotocol-api/architecture.md).
- The permission column is the REST permission.
- Each `qrdb_vector_<verb>` tool also has the name `quicbaas_vector_<verb>`.
  The SDK calls the second name.

## Gaps in the SDK

| SDK transport | Methods that fail |
|---|---|
| REST, QUIC | `Export` and `Import`. The server routes exist; call them directly |
| MCP | `HybridSearch`, `SearchByMetadata`, `Compact`, `GetCompactionProgress`, `Export` and `Import`: the SDK asks for tool names that the server does not have |

## Rules for requests

- `POST /namespaces` needs `namespace`, `dimensions` and `distance_metric`.
  The server does not pass `distance_metric` or `index_type` on: a namespace
  made over REST uses L2 distance. Use gRPC or MCP for another metric.
- An ID that is not a number is hashed to a 64-bit number. The original ID is
  kept in the metadata key `__original_id`.
- Export and import over gRPC use one JSON object per batch
  (`service.VectorExportBatch`), with optional gzip and a CRC32 checksum. Over
  REST they use one JSON object per vector and line, without compression. The
  two formats are not interchangeable.
- Keep `batch_size` of a REST export at 1000 or less. With more, the export
  stops after the first 1000 vectors. An export over gRPC returns every vector
  once at any batch size; a batch holds at most 1000 vectors.
- An export over gRPC of a shard that the vector service does not read is
  refused.

## The go-qrdb client

`QRDBClient.Vector()` returns go-qrdb's own `VectorClient`, re-exported as
`quicbaas.QRDBVectorClient` (`sdk/go/qrdb_vector.go`) with the types that a
call needs, so that a caller does not import go-qrdb. It speaks to the go-qrdb
API, not to the routes above.
