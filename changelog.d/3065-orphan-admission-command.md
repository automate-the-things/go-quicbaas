### Added

- **Operators can list the turn admissions a killed node left behind and clear
  a named one (go-quicbaas#3065).** Such a record refuses further turns on its
  pooled account until it is gone. `quicbaas account admission list` and
  `quicbaas account admission clear <accountID> <sessionID>` do it from the CLI;
  REST (`GET /api/v1/agent-accounts/admissions`,
  `DELETE /api/v1/agent-accounts/{id}/admissions/{sid}`), gRPC, MCP and the Go
  SDK carry the same two operations. The list answers the orphaned admissions
  of every account in the tenant, one page at a time. Both need
  `agent_accounts:delete`. A clear is refused while the holder is live or when
  it cannot be audited. With `--transport embedded` the two commands run as the
  user of the stored session token, which the embedded node verifies first;
  without a valid token they are refused. An embedded caller's verified identity
  is enough for the two SDK calls, and a page, sort or filter parameter the
  service refuses is invalid input there, as it is over REST.

### Changed

- **A turn that loses its admission stops (go-quicbaas#3065).** Its work is
  cancelled when the record was cleared, or was not renewed shortly before it
  expires, and the turn fails with that reason. What the turn consumed is still
  recorded. An agent that runs as its own process per turn is ended with the
  turn; an agent in a persistent session is not told to stop, and can finish
  the prompt it was given.
