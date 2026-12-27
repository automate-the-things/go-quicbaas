### Fixed

- Clearing the embedding cache is refused as not supported. It removed nothing and reported the size of the cache as removed entries (#1671).
- The `cache_hit` of an embedding tells whether that very call was answered from the cache, also when calls run at the same time (#1671).
