# RAG — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

Configuration, packages, output formats and tests of RAG.

## Packages and build tags

RAG needs the build tag `rag`. In the Makefile it is on by default;
`WITH_RAG=1` requires `WITH_VECTOR=1`. Without the tag `pkg/rag` is a stub.

## Configuration

These keys change what a caller gets:

| Key | Variable or flag | Meaning |
|---|---|---|
| `rag.enabled` | | Use `rag.embedding` for the [embedding service](../embeddings/engineering.md) |
| `rag.embedding.*` | `QUICBAAS_RAG_EMBEDDING_API_URL`, `--rag-embedding-api-url` for `api_url` | Provider of the embedding service |
| `rag.ingest_root` | `QUICBAAS_RAG_INGEST_ROOT` | The folder that the MCP index tools may read. Empty refuses them. It works also when `rag.enabled` is false |
| `ollama.*` | | [The Ollama service](../ollama/engineering.md#configuration-options) that embeds questions |

An empty `rag.embedding.api_url` gives the provider's own address:

| Provider | Address |
|---|---|
| `ollama` | `http://localhost:11434` |
| `lmstudio` | `http://localhost:1234` |
| `openai` | `https://api.openai.com` |
| `voyage` | `https://api.voyageai.com/v1/embeddings` |

A provider with no address and no default fails with
`config.UpstreamEndpointMissingError`.

### Settings of the pipeline

The rest of the `rag` block configures `rag.System`. The server creates it when
`rag.enabled` is true, but no transport uses it. The server puts in no defaults: a
block that is not complete gives a warning in the log, and the server runs without
the pipeline. A complete block:

```yaml
rag:
  enabled: true
  index_path: ./data/rag_index
  embedding:
    provider: ollama          # ollama, lmstudio, openai or voyage
    model: all-minilm
    api_url: http://localhost:11434
    dimensions: 384
    timeout: 30               # seconds
  vector:
    num_centroids: 100
    dimensions: 384           # must equal embedding.dimensions
    nprobe: 10                # at most num_centroids
    metric: cosine
  query:
    cache_size: 1000
    cache_ttl: 1h
    cleanup_interval: 5m
    default_top_k: 10
    default_min_score: 0.7
    default_nprobe: 10
  ranking:
    strategy: hybrid          # bm25, fusion, hybrid or vector
    bm25_k1: 1.2
    bm25_b: 0.75
    rrf_k: 60
    enable_rerank: false
    rerank_top_k: 50
    vector_weight: 0.7
    keyword_weight: 0.3
  context:
    max_tokens: 4000
    default_template: markdown  # markdown, json, xml or plain
    include_citations: true
    truncation_strategy: smart
    max_results_per_chunk: 20
    token_multiplier: 1.3
  pipeline:
    timeout: 30s
    max_concurrent_queries: 100
    enable_circuit_breaker: true
    circuit_breaker_threshold: 5
    circuit_breaker_timeout: 60s
    enable_metrics: true
    enable_tracing: false
    metrics_namespace: quicbaas_rag
    default_top_k: 10
    default_max_tokens: 8000
    default_min_score: 0.7
    default_namespace: default
    enable_cache: true
    enable_hybrid: true
    enable_rerank: false
```

`openai` and `voyage` need `api_key`; `ollama` and `lmstudio` need `api_url`.

The pipeline does not use the `query` block, nor `circuit_breaker_threshold`,
`circuit_breaker_timeout`, `enable_tracing`, `metrics_namespace` and `enable_cache`
of the `pipeline` block. It has no cache, and the circuit breaker opens with fixed
settings: 5 failures, 60 seconds.

## Go package

A Go program can run the pipeline itself:

```go
system, err := rag.NewSystem(cfg) // cfg is a config.RAGConfig, filled as above
if err != nil {
    return err
}
defer system.Close()

if err := system.IndexContent(ctx, "doc1", "The text", nil); err != nil {
    return err
}
resp, err := system.Query(ctx, "the question", pipeline.QueryOptions{TopK: 10})
```

- The index is in memory, unless `WithVectorIndexFactory` gives another one. The
  server gives one that stores the vectors in go-qrdb.
- `npu` is refused with `UnsupportedProviderError`.
- `config.DefaultRAGConfig()` returns the values above.

`pkg/rag/indexing` watches a folder and indexes its files. No configuration key
turns it on in the server.

## Output formats

| Template | Form |
|---|---|
| `markdown` | A heading, then `## Result N (Score: 0.92)` with file, language and a code block for each result, and the total |
| `json` | `results` with `index`, `score`, `content` and `metadata`; `truncated` |
| `xml` | `<context truncated="...">` with a `<result index="..." score="...">` for each result |
| `plain` | A heading, then `Result N (Score: ...)` with the file and the text, and the total |

The token count is an estimate: words times 1.3.

## Rules

- `pkg/rag/ragservice` is the only implementation of `Query` and `BuildContext`.
  A transport only translates.
- Whoever stores a vector for RAG puts its text in the metadata key `content`.
- The index tools split text on blank lines into chunks of about 500 characters. The
  vector ID is a hash of the file path and the chunk number, so indexing a file
  again replaces its chunks. Chunks that a shorter file no longer has stay.

## Tests

| Target | Runs |
|---|---|
| `make test-rag` | Unit tests of `pkg/rag` and of the transports |
| `make test-rag-coverage` | `pkg/rag` with a coverage report |
| `make integration-test-rag` | The integration tests, with Ollama in a local container |
