### Changed

- The backup format changed: metadata.json now holds only descriptive fields (IDs, index, term, checksum, size), and shard data is stored only in the backup's data object. Restore and verify refuse a backup in the earlier backup format with an unsupported backup format error; take a new backup after upgrading (#2607).
