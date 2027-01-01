# Cache — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Configuration and the `pkg/cache` package. Feature folder: `docs/cache/`.

## Configuration

The keys are under `cache` in the server's configuration file.

| Key | Type | Default | Used by the server |
|---|---|---|---|
| `enabled` | bool | `true` | When `false`, the three keys below are ignored and the built-in values apply. The cache stays on. |
| `max_size` | int | `10000` | Capacity in entries; 0 or less means the built-in 1000 |
| `default_ttl` | duration | `5m` | Entry lifetime; 0 or less means the built-in 5 minutes |
| `cleanup_interval` | duration | `1m` | Time between removals of expired entries; 0 or less means the built-in 1 minute |
| `entities.<name>.enabled` | bool | `false` | No |
| `entities.<name>.ttl` | duration | `0` | No |
| `entities.<name>.max_size` | int | `0` | No |
| `entities.<name>.write_through` | bool | unset | No |
| `write_through` | bool | `true` | No |
| `l2_enabled` | bool | `false` | No |
| `l2_ttl` | duration | `30m` | No |
| `l2_redis_addr` | string | empty | No |
| `l2_redis_password` | string | empty | No; deprecated |
| `l2_redis_db` | int | `0` | No |
| `l2_redis_use_secrets` | bool | `false` | No |
| `l2_redis_secret_path` | string | `cache/redis/password` | No |

The server accepts the keys marked "No", but no server code acts on them. The `quicbaas cache` commands read `entities`, except `warm`.

`cache.l2_redis_addr` can also be set with `QUICBAAS_CACHE_L2_REDIS_ADDR` or `quicbaasd --cache-l2-redis-addr`.

### Validation

The server does not check this block. The `quicbaas cache` commands `stats`, `clear`, `enable` and `disable` refuse a configuration in which:

- `max_size` is negative, or is 0 while `enabled` is true;
- `default_ttl` is negative, or `cleanup_interval` is not above 0;
- an entity name is empty, or an entity's `ttl` or `max_size` is negative;
- `l2_enabled` is true and `l2_redis_addr` is empty, `l2_ttl` or `l2_redis_db` is negative, or `l2_redis_use_secrets` is true with no `l2_redis_secret_path`.

`quicbaas cache warm` checks only that `max_size` is above 0 and `default_ttl` is not negative.

### Entity size

An entity with `max_size: 0` gets `max_size / (number of configured entities + 1)`. When no entity is configured, it gets the whole `max_size`.

## Package `pkg/cache`

| Type | Constructor | Purpose |
|---|---|---|
| `CacheManager` | `NewManager(config, logger)` | TTL cache with counters, cleanup and an optional second tier |
| `CacheRegistry` | `NewCacheRegistry(cfg, logger, l2Cache)` | One manager per entity type |
| `LRUCache` | `NewLRUCache(capacity)` | The bounded list |
| `CacheWarmer` | `NewCacheWarmer(cache, storage, config, logger)` | Reads keys by prefix into a manager |
| `L2Cache` | interface | `Get`, `Set`, `Delete`, `Ping`, `Close` |
| Redis cache | `NewRedisL2Cache` | `L2Cache` over Redis; needs the `l2_redis` build tag |

`Config` has `L1Size`, `L1TTL`, `CleanupInterval`, `L2Cache`, `L2TTL` and `WritePolicy` (`WriteThroughSync`, `WriteThroughAsync` or `WriteBack`). No configuration key selects a write policy.

### Invariants

- `L1Size` is above 0.
- An empty key or a nil value is refused.
- `Get` and `Set` do not copy the value. A caller must not change a slice after `Set` or one it got from `Get`.
- All methods are safe for concurrent use.
- `Clear` empties the first tier only.
- With a second tier set, its failures are logged and counted, and do not fail `Set` or `Delete`. A second tier that does not answer at start is logged as a warning and stays attached.

### Errors

| Condition | Error |
|---|---|
| Key missing or expired | A "not found" error; test with `errors.IsNotFound` |
| Empty key, nil value, or a bad `Config` | An "invalid input" error |
| Redis used without the build tag | `ErrNotImplemented`: `Redis L2 cache support not compiled in (build with -tags l2_redis)` |
| Redis password secret: no store, an empty path or an empty value | `ErrNilInternalSecretStore`, `ErrEmptySecretPath`, `ErrEmptySecretValue`, `ErrEmptySecret` |

## Observability

The counters live in the process and are read through `Stats()` and the [statistics operation](api.md#transport-matrix). The cache exports no Prometheus metric.

`Stats()` reports size, capacity, hits, misses, hit rate and evictions of the first tier, and hits, misses, hit rate, errors, sets and write-back results of the second.

## Build and tests

`make build WITH_L2_REDIS=1` compiles the Redis code in. This does not connect it to the server.

Unit tests are in `pkg/cache`. The Redis integration tests are in `test/integration/cache/`; `make integration-test-cache-redis` starts Redis in Docker and runs them on the host.
