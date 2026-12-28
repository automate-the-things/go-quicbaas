# Vector — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

## Code map

| Part | Place |
|---|---|
| Service | `pkg/service/vector.go`, `pkg/service/vector_tenant.go`, `pkg/service/vector_export.go`, `pkg/service/vector_export_scan.go` |
| Start of the service | `pkg/server/lifecycle_vector.go` |
| Index construction | `pkg/server/index_factory.go`, over go-qrdb's index code |
| Configuration | `pkg/config/vector_config.go` |
| Command | `cmd/quicbaas/vector.go` |
| SDK client | `sdk/go/client/vector` |

The build tag `vector` compiles the feature. `make build` sets it unless
`WITH_VECTOR=0`. `make build-gpu` adds the tag `gpu`, but the server never asks
for a GPU index.

## Rules

- Do not write an index algorithm here. Use go-qrdb's.
- The dimension is fixed when the namespace is created. A vector of another
  dimension is refused with both numbers; it is never changed to fit. The usual
  cause is a change of [embedding model](../embeddings/architecture.md).
- A namespace cannot be changed in place. `UpdateNamespace` is refused on every
  transport, because deleting and creating it again would destroy its vectors.
- Deleting a namespace deletes all its vectors and cannot be undone.
- `UpdateMetadata` never changes the vector.

## Jobs

Rebuild and compaction can run in the background. The start call then returns
an ID, not a result; ask for the progress with that ID. The job list is in the
memory of the node that started the job, so ask the same node. A restart loses
the list.

## Errors

| Case | Code |
|---|---|
| Empty namespace or vector, dimension 0, ID 0, `k` below 1, wrong dimension | `ErrInvalidInput` |
| Unknown namespace on a write, rebuild or statistics call | `ErrNotFound` |
| Namespace already exists | `ErrAlreadyExists` |

## Configuration

Block `vector` of the server configuration:

| Key | Default | Effect |
|---|---|---|
| `enabled` | on in the default server configuration; environment variable `QUICBAAS_VECTOR_ENABLED` | Starts the service |
| `shard_id` | `200` when zero | The shard for all writes |

The block also accepts `storage_path`, `default_index_type`, `hnsw`, `flat`,
`ivf`, `gpu`, `quantization`, `cache_enabled`, `cache_ttl`, `cache_max_size`,
`filter_cache_size` and `scalar_indexes`. No code outside the configuration
package reads them, so they have no effect. RAG has its own settings; see
[the RAG page](../rag/engineering.md).

## Metrics

| Metric | Labels |
|---|---|
| `quicbaas_vector_namespaces_created_total`, `quicbaas_vector_namespaces_deleted_total` | none |
| `quicbaas_vector_vectors_upserted_total`, `quicbaas_vector_vectors_deleted_total` | none |
| `quicbaas_vector_searches_total` | none |
| `quicbaas_vector_operation_duration_seconds` | `operation` |
| `quicbaas_vector_operation_errors_total` | `operation`, `error_type` |
| `quicbaas_vector_index_size_bytes`, `quicbaas_vector_vector_count` | `namespace` |

`GetStats` returns zeros for all search times; the service does not measure
them there.

## Tests

| Target | What it runs |
|---|---|
| `make integration-test-vector` | `test/integration/vector`, with tenant isolation and permissions over gRPC in `grpcauthz` |
| `make test-vector-filter` | The filter expression package |
| `make test-vector-autoindex` | The index recommender |
| `make test-vector-distributed` | The distributed search code |
| `make test-vector-compaction` | The compaction jobs |
| `make coverage-vector` | Coverage of all vector packages |

The HNSW, scalar index, quantization and bloom filter tests are in go-qrdb. The
targets with those names here only say so.
