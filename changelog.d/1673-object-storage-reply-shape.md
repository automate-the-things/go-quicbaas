### Fixed

- Object-storage statistics asked for without options answer
  `backend_stats` and `tenant_stats` as empty arrays instead of `null`, as
  the TypeScript SDK declares them (#1673).
- The Go SDK's REST client reads the snake_case names of the object-storage
  admin replies itself, and keeps an empty statistics array empty instead
  of `nil`. It no longer depends on the JSON tags of the
  go-quicbaas version a program resolves, with which the operation ID of a
  garbage collection run could come back empty (#1673).
