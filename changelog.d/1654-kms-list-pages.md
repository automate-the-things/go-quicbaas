### Fixed

- Key listings over REST, MCP, gRPC and the Go SDK return a cursor when more
  keys follow, and following it returns each key once, in key ID order.
  Before, the cursor was always empty, so a caller never got past the first
  page (#1654).
- A storage failure during a key lookup is no longer reported as a missing
  key: the key rotation, metadata, policy, status and version operations
  return the failure's own error code, and "not found" only for a key that
  does not exist (#1654).
