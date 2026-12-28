### Fixed

- Verbs that do no work no longer answer success; each one still checks its
  input and then answers "not implemented", names itself and returns no job
  or operation id (#4267). This covers `MigrateData`,
  `GetMigrationProgress`, `ReplaceNode`, `UpgradeNode` and
  `GetUpgradeStatus` of the service (gRPC `Unimplemented`, MCP its
  unimplemented tool error), and the REST handlers for cluster migration and
  upgrade (501). The `quicbaas upgrade` commands exit non-zero on the refusal.
