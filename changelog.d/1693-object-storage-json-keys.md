### Fixed

- The REST object-storage backend and admin responses (list, health, create, update, delete, status, stats, garbage collection, repair and compaction) use snake_case JSON keys such as `total_bytes` and `last_check`, which the TypeScript SDK already reads. They were sent under the Go field names (`TotalBytes`, `LastCheck`); a client that decodes those names exactly must change (#1693).
