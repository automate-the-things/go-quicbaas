### Added

- **Operators can list the turn admissions a killed node left behind and clear
  a named one (go-quicbaas#3065).** Such a record refuses further turns on its
  pooled account until it is gone. `quicbaas account admission list` and
  `quicbaas account admission clear <accountID> <sessionID>` do it from the CLI;
  REST (`GET /api/v1/agent-accounts/admissions`,
  `DELETE /api/v1/agent-accounts/{id}/admissions/{sid}`), gRPC, MCP and the Go
  SDK carry the same two operations. The list answers the orphaned admissions
  of every account in the tenant, one page at a time. Both need `agent_accounts:delete`. A clear
  is refused while the holder is live or when it cannot be audited.
  A turn that loses its admission now stops: its work is cancelled when the
  record was cleared, or was not renewed before it expires, so the session does
  not run on two nodes. What the turn consumed is still recorded.
