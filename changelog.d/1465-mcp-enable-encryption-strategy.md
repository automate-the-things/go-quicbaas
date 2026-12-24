### Changed — BREAKING: the MCP barrier enable-encryption tools take only `strategy`

- mcp: `qrdb_barrier_enable_encryption` and
  `qrdb_tenant_barrier_enable_encryption` take go-qrdb's `strategy` argument
  only. The `target_strategy` alias is gone from the schema and the executor,
  and a call that names only `target_strategy` is refused with "strategy is
  required". The TypeScript SDK now sends `strategy`, as the Go SDK already
  did (#1465).
