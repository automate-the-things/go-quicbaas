### Security

- Changing process-wide cache and embedding-provider state now requires the new permission `shared_state:write`, which is cross-tenant: only a system-tenant Security Officer holds it (#3156). A tenant's Admin, which holds `admin:capabilities`, is refused, so it can no longer change state every other tenant shares:
  - REST: `POST /api/v1/cache/clear`, `PUT /api/v1/cache/config`, `DELETE /api/v1/embedding/cache`, `PUT /api/v1/embedding/providers/default` and `PUT /api/v1/embedding/providers/{name}/status` (were `admin:capabilities`).
  - gRPC: `QuicBaaS/ClearCache`, `QuicBaaS/UpdateCacheConfig`, `EmbeddingService/EmbeddingClearCache` and `EmbeddingService/EmbeddingSetDefaultProvider`.
  - MCP: `quicbaas_cache_clear`, `quicbaas_cache_config_update`, `quicbaas_embedding_cache_clear` and `quicbaas_embedding_set_default`.
  - Reading cache statistics and configuration and listing providers keep `admin:status` and `embedding:list_models`.
