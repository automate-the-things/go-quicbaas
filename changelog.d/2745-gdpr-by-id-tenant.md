### Fixed

- The GDPR export-status, deletion-status and deletion-cancel calls now find
  only records of the caller's tenant, on every transport: any other ID
  answers not found, as an unknown ID does (#2745).

### Added

- gRPC, the Unix socket and MCP now serve the GDPR export-status,
  deletion-status and deletion-cancel calls under `users:read` (export
  status asks `tenants:read` too), `users:read` and `users:delete` (#1656).
