### Security

- Embedding operations that change state shared by every tenant now require the administrator permission `admin:capabilities`, the same permission `PUT /api/v1/cache/config` requires (#3104). `embedding:embed` and `embedding:list_models` no longer allow them:
  - REST: `DELETE /api/v1/embedding/cache` (was `embedding:embed`), `PUT /api/v1/embedding/providers/default` and `PUT /api/v1/embedding/providers/{name}/status` (were `embedding:list_models`).
  - MCP: `quicbaas_embedding_cache_clear` (was `embedding:embed`) and `quicbaas_embedding_set_default` (was `embedding:list_models`).
  - gRPC: `EmbeddingService/EmbeddingClearCache` (was `embedding:embed`) and `EmbeddingService/EmbeddingSetDefaultProvider` (was `embedding:list_models`).
  - Generating embeddings and reading providers and cache statistics keep their `embedding:*` permissions.
