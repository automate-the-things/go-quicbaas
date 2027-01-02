### Security

- Changing the shared cache configuration and the embedding-provider state now requires `shared_state:manage`, the cross-tenant permission only the system-tenant Security Officer holds, as the cache flush already does (#3156). A tenant's Admin, which holds `admin:capabilities`, is refused, so it can no longer change state every other tenant shares, and so is a system Admin or Owner without the Security Officer role:
  - REST: `PUT /api/v1/cache/config`, `DELETE /api/v1/embedding/cache`, `PUT /api/v1/embedding/providers/default` and `PUT /api/v1/embedding/providers/{name}/status` (were `admin:capabilities`).
  - gRPC: `QuicBaaS/UpdateCacheConfig`, `EmbeddingService/EmbeddingClearCache` and `EmbeddingService/EmbeddingSetDefaultProvider`.
  - MCP: `quicbaas_cache_config_update`, `quicbaas_embedding_cache_clear` and `quicbaas_embedding_set_default`.
  - Reading cache statistics and configuration and listing providers keep `admin:status` and `embedding:list_models`.
