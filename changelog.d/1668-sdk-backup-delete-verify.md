### Added

- The Go SDK's backup client now deletes and verifies a backup:
  `backup.Client` has `Delete` and `Verify`, carried on gRPC, REST, MCP and
  embedded. Over gRPC both verbs answered `Unimplemented` before, and over
  MCP they returned the tool's raw result instead of the service's
  `DeleteBackupResponse` and `VerifyBackupResponse`. An invalid backup is an
  answer with `Valid` false, not an error (#1668).
