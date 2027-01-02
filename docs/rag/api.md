# RAG — API

> **Status: NORMATIVE** · Last verified: 2026-12-23

The calls that find stored texts for a question and turn them into context for a
language model.

## Transport matrix

`MISSING` means that the transport has no such operation.

| Capability | SDK method | REST | gRPC and Unix socket | MCP tool | Embedded key | Permission |
|---|---|---|---|---|---|---|
| Query a namespace | `Query` | `POST /api/v1/rag/query` | `Query` | `quicbaas_rag_v1_RAGService_Query` | `quicbaas.RAG/Query` | `rag:query` |
| Build context from given results | `BuildContext` | `POST /api/v1/rag/context` | `BuildContext` | `quicbaas_rag_v1_RAGService_BuildContext` | `quicbaas.RAG/BuildContext` | `rag:query` |
| List documents | `MISSING` | `GET /api/v1/rag/documents` | `MISSING` | `MISSING` | `MISSING` | `rag:list_documents` |
| Read one document | `MISSING` | `GET /api/v1/rag/documents/{id}` | `MISSING` | `MISSING` | `MISSING` | `rag:list_documents` |
| Delete one document | `MISSING` | `DELETE /api/v1/rag/documents/{id}` | `MISSING` | `MISSING` | `MISSING` | `rag:delete_document` |
| Embed one document again | `MISSING` | `POST /api/v1/rag/documents/{id}/reindex` | `MISSING` | `MISSING` | `MISSING` | `rag:ingest` |
| Index a file | `MISSING` | `MISSING` | `MISSING` | `quicbaas_rag_index_file` | `MISSING` | `rag:ingest` |
| Index a project folder | `MISSING` | `MISSING` | `MISSING` | `quicbaas_rag_index_project` | `MISSING` | `rag:ingest` |
| Read the size of an index | `MISSING` | `MISSING` | `MISSING` | `quicbaas_rag_index_status` | `MISSING` | `rag:query` |

- The gRPC service is `quicbaas.rag.v1.RAGService`. The Unix socket carries gRPC.
- QUIC is the REST row over HTTP/3, on the REST port; see
  [the multiprotocol page](../multiprotocol-api/architecture.md).

## Query

| Field | Default | Meaning |
|---|---|---|
| `query` | required | The question |
| `namespace` | required | The vector namespace to search |
| `top_k` | 10 | Number of hits to read |
| `max_tokens` | 4000 | Limit of the context, estimated as words times 1.3 |
| `min_score` | 0.7 | Lowest similarity, 0 to 1; 0 keeps every hit |
| `template` | `markdown` | `markdown`, `json`, `xml` or `plain`; another value gives `markdown` |
| `include_citations` | `false` | Add the list of sources |
| `model` | `ollama.default_embedding_model` | Model that embeds the question |

The similarity follows the metric of the namespace: `1 - distance` for cosine, the
negative distance for dot product, and `1 / (1 + distance)` for L2.

A hit takes its text from the metadata key `content` of the vector. It also reads
`file_path`, `file_name`, `language`, `start_line` and `end_line`.

## Build context

| Field | Default | Meaning |
|---|---|---|
| `results` | required | A list of objects with `content`, `score` and `metadata` (strings only, with the keys above) |
| `max_tokens`, `template`, `include_citations` | as for a query | |
| `truncation_strategy` | `smart` | See below; another value gives `smart` |

| Strategy | Effect |
|---|---|
| `smart` | Keeps whole results in order until the limit; cuts the first one if it is too long alone |
| `hard` | The same as `smart` |
| `none` | Ignores the limit |

A query always uses `smart`. The limit covers the whole context, headings and
metadata included; the call fails if not even one shortened result fits. A context
holds at most 20 results with every strategy.

## Answer

Both calls answer with `context`, `tokens`, `truncated`, `result_count` and, when
asked for, `citations` with `index`, `file_path`, `start_line`, `end_line` and
`score`.

```bash
curl -X POST https://kms.example.com/api/v1/rag/query \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"query": "How do I set up logging?", "namespace": "docs", "min_score": 0.4}'
```

## Documents

A document here is one vector of a namespace, and its ID is the vector ID, a
positive integer.

| Route | Input | Answer |
|---|---|---|
| List | `namespace` (`default`), `limit` (100, at most 1000), `cursor` | `documents`, `next_cursor`, `total` |
| Read | `namespace` | `id`, `namespace`, `content`, `metadata`, `timestamp` |
| Delete | `namespace` | `id`, `deleted` |
| Reindex | `namespace`; body `{"content": "..."}`, which may be left out if the vector has a `content` | `id`, `namespace`, `reindexed`, `version` |

## MCP tools

`quicbaas_rag_v1_RAGService_Query` and `quicbaas_rag_v1_RAGService_BuildContext` are derived from
the gRPC methods: they take the fields above in protobuf JSON form, so the names
are camelCase (`topK`, `minScore`, `includeCitations`). The index tools are
registered by name:

| Tool | Arguments | Answer |
|---|---|---|
| `quicbaas_rag_index_file` | `file_path`, `namespace` | `file_path`, `chunk_count`, `namespace`, `language`, `timestamp` |
| `quicbaas_rag_index_project` | `project_path`, `namespace`, `file_pattern` (`*.go`) | `project_path`, `file_count`, `total_chunk_count`, `namespace`, `file_pattern`, `timestamp` |
| `quicbaas_rag_index_status` | `namespace` | `namespace`, `vector_count`, `dimension`, `timestamp` |

- The two index tools read files on the server, only below `rag.ingest_root`, and
  are refused when that key is empty. The paths must be absolute.
- They accept `model` and ignore it: the default embedding provider is used.
- They keep the text of a chunk, at most 500 characters, under `chunk_text`. A query
  reads `content`, so its hits on these chunks name the file but have no text.
- `index_project` is not recursive. It takes the matching files in the folders one
  level below `project_path`; only if there are none does it take those in
  `project_path` itself. It skips files and chunks that fail and does not name them.

## Errors

| Case | REST answer |
|---|---|
| A required field is missing, `results` is empty, or `min_score` is out of range | `400` |
| A reindex has no text to embed | `400` |
| The Ollama, vector or embedding service is not configured | `503` |

## go-qrdb's RAG service

The server also carries go-qrdb's own RAG service, which stores, queries, lists
and deletes whole documents in the caller's own database. In the Go SDK, built
with the tag `qrdb_vector`, `quicbaas.QRDBRAG(client)` returns its client on every
transport. This project adds two limits:

- On a clustered node `RAGIngestDocument` and `RAGDeleteDocument` are refused
  with `FailedPrecondition` before any write. Queries and lists work.
- Over MCP an ingest with a nonzero `ChunkMinSize` is refused with
  `QRDBRAGUnsupportedFieldError` before any tool call. The other transports
  forward the field.

See [go-qrdb's API page](https://github.com/automate-the-things/go-qrdb/blob/main/docs/rag/api.md).
