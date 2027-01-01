# Cache — API

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The cache capability on every transport, with permissions. Feature folder: `docs/cache/`.

## Transport matrix

These operations act on the cache of the server node that answers the request.

Unix is gRPC over a Unix socket, so its column equals gRPC. The gRPC service is `quicbaas.v1.QuicBaaS`. QUIC is the REST route over HTTP/3 on the REST port, served when TLS is configured; see [multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only). The embedded form is the Go SDK client `sdk/go/client/cache` over the embedded transport.

| Capability | REST | gRPC | QUIC | MCP | Unix | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| Read statistics | `GET /api/v1/cache/stats` | `GetCacheStats` | as REST | `quicbaas_cache_stats` | `GetCacheStats` | `GetCacheStats` | `admin:status` |
| Clear the cache | `POST /api/v1/cache/clear` | `ClearCache` | as REST | `quicbaas_cache_clear` | `ClearCache` | `ClearCache` | `shared_state:manage` |
| Read the configuration | `GET /api/v1/cache/config` | `GetCacheConfig` | as REST | `quicbaas_cache_config_get` | `GetCacheConfig` | `GetCacheConfig` | `admin:status` |
| Change size or TTL | `PUT /api/v1/cache/config` | `UpdateCacheConfig` | as REST | `quicbaas_cache_config_update` | `UpdateCacheConfig` | `UpdateCacheConfig` | `shared_state:manage` |
| Per-entity statistics, clear, enable, disable | `MISSING` | `MISSING` | `MISSING` | `MISSING` | `MISSING` | `MISSING` | — |
| Warm the cache | `MISSING` | `MISSING` | `MISSING` | `MISSING` | `MISSING` | `MISSING` | — |

Every tenant shares the one cache, so a clear and a configuration change cross tenants, and both take `shared_state:manage` over REST, gRPC and MCP. Only the Security Officer role holds that permission, and the authorization decision also requires the system Security Officer role itself. A tenant Admin gets 403 (#1656, #3156). So does the system Owner, although a first boot in the standard posture gives it every permission.

The MCP tools for statistics and clear accept `entityType`, and `quicbaas_cache_clear` accepts `all`. The server ignores both: statistics cover the whole cache and a clear removes every entry.

The embedding cache (`/api/v1/embedding/cache/...`, `quicbaas_embedding_cache_*`) is a different cache.

## REST

### `GET /api/v1/cache/stats`

```bash
curl -H "Authorization: Bearer $TOKEN" https://kms.example.com:8443/api/v1/cache/stats
```

```json
{
  "enabled": true,
  "l1_size": 12,
  "l1_capacity": 10000,
  "l1_hits": 30,
  "l1_misses": 10,
  "l1_hit_rate": 0.75,
  "l1_evictions": 0
}
```

`l1_hit_rate` is a fraction from 0 to 1.

### `POST /api/v1/cache/clear`

No request body. The response has `success` and `entries_cleared`.

### `GET /api/v1/cache/config`

The response has `enabled` (always `true`), `l1_size`, `l1_ttl_seconds` and `cleanup_interval_seconds`.

### `PUT /api/v1/cache/config`

| Field | Type | Effect |
|---|---|---|
| `l1_size` | integer | New capacity in entries; must be above 0 |
| `l1_ttl_seconds` | integer | New time to live in seconds, for entries stored after the change; 0 means they do not expire, and a negative value is refused |

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"l1_size": 5000, "l1_ttl_seconds": 600}' \
  https://kms.example.com:8443/api/v1/cache/config
```

The response has `success` and `message`. A body that is not valid JSON answers 400. A value the cache refuses answers 500. The change lives in memory on one node and is lost at restart; the lasting setting is in [engineering.md](engineering.md#configuration).

## gRPC

The messages mirror the REST fields. In `UpdateCacheConfigRequest`, an `l1_size` or `l1_ttl_seconds` of 0 or less means "no change", and the server ignores `enabled`.

## Go SDK client

`sdk/go/client/cache` has `GetCacheStats`, `ClearCache`, `GetCacheConfig` and `UpdateCacheConfig`.

| Client transport | State |
|---|---|
| Embedded | Works, with the cleanup interval in `UpdateCacheConfig` |
| gRPC and Unix | Works, with the limits below. The size must be from 1 to 2147483647 and the TTL above 0 |
| REST | Works, with the limits below. The size must fit 32 bits |
| MCP | `ClearCache` works; an entity type is refused with an "unimplemented" error. `GetCacheStats`, `GetCacheConfig` and `UpdateCacheConfig` are `MISSING`: the client calls tool names the server does not have |

Over gRPC, Unix and REST, an entity type, or a cleanup interval in an update, is refused with an "unimplemented" error. A size outside the range, or a TTL that is not a whole number of seconds, is refused as invalid input. The reply to an update holds no configuration, so `NewConfig` is nil.

On every transport `ClearCache` needs an entity type or `All`.

## TypeScript and JavaScript SDKs

The TypeScript SDK calls the REST routes above with the same field names.

The JavaScript SDK calls the same routes with other field names. `clearCache` clears the cache but reports 0 entries. `getCacheStats` and `getCacheConfig` return 0 for every number. `updateCacheConfig` changes nothing.

## See also

- [architecture.md](architecture.md) — which reads the cache serves
- [engineering.md](engineering.md) — configuration and the Go package
- [cli.md](cli.md) — the `quicbaas cache` commands
