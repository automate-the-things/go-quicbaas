### Fixed

- The object-storage admin replies (backend create, update, delete and
  status, storage stats, garbage collection and its progress, repair and
  compact), the backend list and the backend health reply, over REST and
  the Unix handler, now use the snake_case names the API document states
  (`created_at`, `total_bytes`, `backend_stats`, `last_check`), instead of
  the Go field names, which left every field `undefined` for the
  TypeScript SDK. A caller that reads the old names (`CreatedAt`,
  `TotalBytes`) must change to the new ones. The Go SDK's REST client reads
  these replies into the same structs, so upgrade client and server
  together (#1673).
