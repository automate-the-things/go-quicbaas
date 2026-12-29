# Vector — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

## Ownership

go-qrdb owns vector storage, replication and the index algorithms. This
project adds the tenant scope, the permissions, the transports, the
`quicbaas vector` command and the service that keeps one search index per
namespace in memory. See
[go-qrdb's documentation](https://github.com/automate-the-things/go-qrdb/blob/main/docs/README.md)
for the engine.

The Go SDK also hands out go-qrdb's own vector client,
`Search().QRDBVector()`, which bypasses this service: go-qrdb serves its calls
and holds their index. Its tenant, refusals and transports are on
[the API page](api.md). The rest of this page describes this project's service.

## Data flow

| Operation | Path |
|---|---|
| Write | Permission check, tenant scope, go-qrdb SDK on the shard `vector.shard_id`, Raft, then the index of this node |
| Read, list, metadata search | Permission check, tenant scope, vector storage of this node |
| Similarity search | Permission check, tenant scope, in-memory index of this node, then storage when the request asks for vectors or metadata |

A similarity or hybrid search on a node that does not have the namespace yet
returns no results. It is not an error, because replication may still be
running. A search by vector ID reads that vector first, and answers not found
when the node does not have it.

## The index

- Each node builds its own index of a namespace from storage. The system
  tenant's namespaces are built at the start, those of other tenants when they
  are first needed.
- A node applies to its index only the writes and deletes that it serves itself.
  One that another node served reaches the storage of every node, but not an
  index that is already built: a new vector is not found there, and a deleted
  one can still be returned, without its values and metadata. A rebuild on the
  node, or a restart, corrects the index.
- The index is HNSW with M 16, 200 candidates during construction and 50
  during search. It uses the metric stored with the namespace: cosine, dot
  product, manhattan, or L2 for every other value.
- A rebuild accepts `m`, `ef_construction` and `ef_search`. They hold until
  the index is built again, for example after a restart.
- The index type of a create request is stored by go-qrdb. It does not change
  the index of this service.

## Search

- `score` and `distance` are the same number: the distance. Smaller is closer.
- A `min_score` above zero is an upper limit: results with a larger distance
  are dropped.
- The per-request `ef_search` has no effect.
- A metadata filter matches when every key exists and its value is equal as
  text. The `OR` operator has no effect.
- A similarity search applies `metadata_filters` after it has chosen the `k`
  nearest vectors, and only when the request asks for the metadata.
- Hybrid search takes twice `k` nearest vectors, then drops those that do not
  match the filter. It can return fewer than `k` results although more exist.
  It does not rerank, whatever `reranking_algorithm` says.

## Tenant isolation

| Caller | Namespace name passed to go-qrdb |
|---|---|
| System tenant | `{namespace}` |
| Any other tenant | `tenant/{tenantID}/{namespace}` |

The tenant of this service always comes from the authenticated call. go-qrdb scopes the name by
that tenant once more in its own storage. Lists return only the
caller's namespaces, without the prefix. Rebuild and compaction jobs belong to
the tenant that started them.

## Library code that no server path uses

These packages exist, but no route, command or tool reaches them: the filter
expression language (`pkg/vector/filter`), the index recommender
(`pkg/vector/autoindex`), and, in `pkg/service`, the distributed search
coordinator, the shard router and the compaction state machine
(`vector_compaction.go`). Compaction jobs run in `vector.go`.
