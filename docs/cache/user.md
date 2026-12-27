# Cache — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-27
> How to size, read and clear the server cache.

Every server node keeps recently used key-value records in memory. A read that asks for eventual consistency can be answered from there. All other reads go to storage.

## Prerequisites

- A running `quicbaasd` server.
- A token with `admin:status` to look at the cache and `admin:capabilities` to resize it. Only the system Security Officer can clear it; see [the permissions](api.md#transport-matrix).

## First run

The cache is always on. To choose its size and lifetime, set these keys in the server's configuration file and restart the server:

```yaml
cache:
  enabled: true
  max_size: 5000
  default_ttl: 10m
  cleanup_interval: 1m
```

With `enabled: false` the server ignores the other keys and uses a cache of 1000 entries for 5 minutes each.

Then look at it:

```bash
curl -H "Authorization: Bearer $TOKEN" https://kms.example.com:8443/api/v1/cache/stats
```

## Common tasks

**Clear the cache of a node:**

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" https://kms.example.com:8443/api/v1/cache/clear
```

**Resize it until the next restart:**

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"l1_size": 10000}' https://kms.example.com:8443/api/v1/cache/config
```

**Print the cache settings of a configuration file:**

```bash
quicbaas cache config --config quicbaas.yaml
```

In a cluster, repeat a clear or resize on each node.

## Troubleshooting

| What you see | Cause and answer |
|---|---|
| `quicbaas cache stats` is always empty | The command does not read the server's cache. Use the REST call above. |
| `quicbaas cache clear`, `enable` or `disable` has no effect | They do not reach the server. Use the REST calls above. |
| No hits at all | Only reads with eventual consistency use the cache. |
| An eventual read returns an old value | Another node took the write, or the write was a batch put, a batch delete or a transaction. Wait for the TTL, lower it, or use a stronger consistency level. |
| Many evictions and few hits | The cache is too small for the data in use. Raise `max_size`. |
| Redis settings have no effect | The server does not use a Redis cache. |
| 403 on a cache call | The token lacks `admin:status` or `admin:capabilities`, or a caller other than the system Security Officer tried to clear the cache. |

## See also

- [api.md](api.md) — every operation on every transport
- [cli.md](cli.md) — the `quicbaas cache` commands
- [engineering.md](engineering.md) — every configuration key
