### Fixed

- Clearing the embedding cache is refused as not supported. It removed nothing and reported the size of the cache as removed entries (#1671).
- The `cache_hit` of an embedding tells whether that very call was answered from the cache, also when calls run at the same time (#1671).
- Each embedding cache entry belongs to one tenant: one tenant's entry never answers another tenant, the system tenant included, and the provider is sent the caller's own text (#1671).
- `quicbaas_embeddings_cache_hits_total` and `quicbaas_embeddings_cache_misses_total` count only calls that asked the cache, so they agree with the cache statistics. A call that bypasses the cache, names a provider, runs with the cache switched off, or whose cache status is unknown counts in neither (#1671).
- `cache_bypass` is honoured: the request goes to the provider and the cache is neither read nor written. A request that bypasses the cache or names a provider is checked for its tenant like any other (#1671).
- An embedding request that fails with an error that has a code, such as an invalid tenant ID, is answered with that code on every transport and no longer as an internal error (#1671).
