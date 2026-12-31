### Fixed

- The ten Secrets verbs of the Go SDK (Store, Ensure, Get, List, Delete,
  Rotate, Rollback, UpdateStatus, SetRotationPolicy and GetRotationPolicy)
  failed over MCP and now work. List honours its prefix and returns every
  page. SetRotationPolicy over MCP refuses a NextRotation, because the service
  schedules it. (#1689)
