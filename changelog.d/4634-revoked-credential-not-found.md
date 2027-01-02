### Fixed

- A direct read of a generated credential that is gone, because its lease was
  revoked or has expired or the credential was destroyed, now answers not
  found (404 over REST, `NotFound` over gRPC and the Unix socket, and the
  not-found status over QUIC and MCP), as for any credential the store does
  not hold, where it answered an internal error. A failed lease or storage read
  is still an internal error (#4634).
