### Fixed

- Verbs that do no work no longer answer success; each one still checks its
  input and then answers "not implemented", names itself and returns no job
  or operation id (#4267). This covers `MigrateData`,
  `GetMigrationProgress`, `ReplaceNode`, `UpgradeNode` and
  `GetUpgradeStatus` of the service (gRPC `Unimplemented`, MCP its
  unimplemented tool error), the REST handlers for cluster migration and
  upgrade (501), and `quicbaas backup` over gRPC, which names the transport
  that serves backups (`--transport rest`). The `quicbaas upgrade` and
  `quicbaas backup` commands exit non-zero on the refusal.
