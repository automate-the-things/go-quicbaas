### Fixed

- The Go SDK's `Cache().ClearCache` over MCP calls the `quicbaas_cache_clear` tool and returns the cleared count, where it used to fail with "tool not found". A request with an EntityType is refused as unimplemented, as on gRPC (#1656).
