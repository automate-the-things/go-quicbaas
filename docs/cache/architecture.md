# Cache — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Design and boundaries of the server cache. Feature folder: `docs/cache/`.

## What it is

Each `quicbaasd` node keeps one in-memory cache of key-value records. It is an LRU list with a time to live per entry. It lets a read that accepts a stale answer return without a storage read.

## Components

| Component | Role | Used by the server |
|---|---|---|
| `LRUCache` | Bounded list and map; evicts the least recently used entry | Yes |
| `CacheManager` | Adds TTL, counters, a background cleanup and an optional second tier | Yes, first tier only |
| `CacheRegistry` | One `CacheManager` per entity type, each with its own TTL and size | No; only the `quicbaas cache` commands build one |
| `CacheWarmer` | Copies keys with a given prefix from storage into a `CacheManager` | No; only `quicbaas cache warm` |
| Redis second tier | `L2Cache` over Redis, compiled in with the `l2_redis` build tag | No; nothing connects it to the server |

## Data flow

The key-value service is the only user of the server cache.

```
Get ── eventual consistency and no version asked? ── yes ─> cache ── hit ─> return
        │ no                                                 │ miss
        └──────────────────────> storage <───────────────────┘
                                    │
                                    └─> store value in cache ─> return

Put ────> storage ─> store value in cache
Delete ─> storage ─> remove key from cache
BatchExecute ─> storage ─> remove each key from cache
BatchPut, BatchDelete, transactions ─> storage (cache unchanged)
```

- A read with any stronger consistency level goes to storage, and refreshes the cache.
- A read that asks for the stored version goes to storage, because an entry holds no version. A cache hit reports version 1.
- A batch read goes to storage and leaves the cache as it is.
- After a batch put, a batch delete or a transaction, an eventual read on the same node can return the old value, or a deleted record, until the entry expires.
- An empty value is never served from the cache.
- The cache key is the shard number and the full storage key, so entries of different shards and tenants stay apart.

## Eviction and expiry

- A write to a full cache evicts the least recently used entry.
- An entry older than its TTL counts as a miss and is removed when read.
- A background task removes expired entries at every cleanup interval. Each pass also counts as a use of every entry, in no fixed order, so the next eviction may not take the entry that clients left unused the longest.
- After the TTL or the cleanup interval is changed at run time, the background task no longer runs. An expired entry then stays until it is read or evicted.
- A lower capacity set at run time evicts entries until the cache fits.

## Boundaries

- **Trust.** The cache sits behind the service layer. The REST key-value routes require `kv:get` or `kv:put` before a request reaches it.
- **Memory only.** Values are held in process memory as the service returned them. A restart empties the cache.
- **One node.** Nodes do not share entries or send invalidations. After a write through one node, an eventual read on another can return the old value until the entry expires there.
- **Operations.** Statistics, clear and configuration calls act on the node that answers them.

## What it does not do

- It does not cache vectors, queries, time series or identity records.
- It does not apply the `entities`, `write_through` or `l2_*` configuration keys; see [engineering.md](engineering.md#configuration).
- `cache.enabled: false` does not switch it off.
- It has no warm-up at startup.

## Planned

One cache per tenant (#4717, [plan](../plans/4717.md)), by the project owner's decision (company ruling 2386):

- Each tenant, the system tenant included, has a cache of its own. It is dropped when the tenant seals.
- The second tier holds a tenant's values only encrypted under a key of that tenant.
- A tenant's administrator reads, sets and clears its own cache. No clear acts on every tenant.

## Design choices

- **Stale reads are opt-in.** Serving every read from the cache would break linearizable reads, so only the eventual level may use it.
- **Storage first.** The service writes storage before the cache. A failed write leaves no new value in the cache.
- **Bounded by entries, not bytes.** Capacity counts entries, which keeps eviction constant-time. Large values therefore need a smaller capacity.
