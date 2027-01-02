### Fixed

- Parameter store: a batch set reports what became of each parameter. A write
  that ended without an answer from the store is reported as not confirmed
  instead of not stored. `created` comes from the store's decision at the
  write, and the encryption counter counts only the stored parameters that
  are marked as encrypted. When the first write fails, the error keeps its
  code but no longer names the store's key or the cause of the backend, which
  are logged (#3862).
