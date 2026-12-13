### Security

- The response-cache flush on REST (`POST /api/v1/cache/clear`), gRPC (`ClearCache`) and MCP (`quicbaas_cache_clear`) moves from `admin:capabilities` to the new `shared_state:manage` grant, which only the Security Officer role holds, because the response cache is one store every tenant shares and its flush reaches every tenant. Reading the cache stats and config, and updating the config, keep their grants. A principal that flushed the cache with a tenant Admin role now gets 403 and needs a system-tenant identity bound to the Security Officer role (#1656).
