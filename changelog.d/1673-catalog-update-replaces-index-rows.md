### Fixed

- A catalog write over an existing entry (`Storage.PutEntry`,
  `Storage.PutEntries`, and through them `CatalogManager.Put` and
  `CatalogManager.Update`) now deletes that entry's secondary index rows in
  the same batch, so listings and counts by tenant, status, tag, checksum,
  store and encryption key match the stored entry. In one `PutEntries` call,
  the last entry for a key wins and only its index rows remain (#1673).
