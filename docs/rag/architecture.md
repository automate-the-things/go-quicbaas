# RAG — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

How a question becomes context for a language model. QuicBaaS returns the context;
it does not call the model that writes the answer.

## Data flow of a query

1. A transport checks `rag:query` and calls `pkg/rag/ragservice`, the one
   implementation behind every transport.
2. The [Ollama service](../ollama/architecture.md) embeds the question.
3. The [vector service](../vector/architecture.md) returns the nearest vectors of the
   namespace.
4. Each distance becomes a similarity, and hits below `min_score` are dropped.
5. The builder in `pkg/rag/context` formats the hits with a template and cuts them
   to the token limit.

There is no keyword search and no reranking in this path. `BuildContext` runs only
step 5, on results that the caller sends.

## Boundaries

| Part | Role |
|---|---|
| `pkg/rag/ragservice` | Query and context, for every transport |
| `pkg/rag/context` | Templates, citations, token limit |
| `pkg/api/mcp` | The tools that index files on the server |
| `pkg/rag` (`System`) | A pipeline with BM25, rank fusion, a query cache and a circuit breaker, for Go programs that import the package |
| `pkg/rag/indexing`, `watcher`, `chunking` | A library that watches a folder and indexes it; the server does not start it |
| go-qrdb | Vector storage, and a second RAG service that stores whole documents |

The server creates a `System` when `rag.enabled` is set, but no transport calls it.
Its settings therefore do not change a query.

## Two embedding paths

A query is embedded by Ollama. The index tools and the reindex route use the
default provider of the [embedding service](../embeddings/architecture.md). Both must
use the same model, or the distances mean nothing.

## Trust boundaries

- Queries see only the vectors of the caller's tenant, as the vector service gives
  them.
- The index tools read files with the rights of the server. `rag.ingest_root`
  confines them, symbolic links included; without it they are refused.
- Stored text goes into the context unchanged. Treat it as data from its author,
  not as instructions.
- Question and text go to the embedding provider.

## go-qrdb's RAG service on this server

The server builds it over its own embedding service. Each document lives in the
database of the caller's tenant. A lease per document keeps two writers apart. A
cluster refuses writes, because go-qrdb cannot yet check that lease in the same
step as the write.
