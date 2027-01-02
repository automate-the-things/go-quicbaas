### Fixed

- A change of the cache configuration can no longer hang the cache package: with the write-back policy, which the server never sets, a change of the L1 size and the eviction of an entry could wait for each other for ever (#1697).
- The cleanup of expired cache entries no longer removes a value that was stored again while the cleanup ran, and it no longer changes which entry the cache evicts next (#1697).
- Changes of the L1 time to live that come faster than the cleanup interval no longer put the cleanup of expired cache entries off for ever (#1697).
- A value read from the L2 cache no longer replaces a newer value that was stored in the L1 cache while the read ran (#1697).
