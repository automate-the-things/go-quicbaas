### Fixed

- A catalog write over an existing entry (`Storage.PutEntry`,
  `Storage.PutEntries`, and through them `CatalogManager.Put` and
  `CatalogManager.Update`) now deletes that entry's secondary index rows in
  the same batch, so listings and counts by tenant, status, tag, checksum,
  store and encryption key match the stored entry. In one `PutEntries` call,
  the last entry for a key wins and only its index rows remain (#1673).
- Catalog writes and deletes commit only if the entries they read are
  unchanged: a batch carries the stored bytes (or absence) it read as
  conditions, which the memory KV and go-qrdb (as transaction compares)
  check atomically with the commit; a standalone node without the
  transaction plane checks them in its batch fallback, which serializes
  catalog commits. A concurrent writer's commit in between
  makes the batch rebuild from a fresh read, so two writers replacing the
  same entry never leave the earlier writer's index rows behind (#3655).
