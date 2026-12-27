### Fixed

- **The Go SDK's MCP transport keeps the server's refusal.** An HTTP 403 is
  reported as forbidden and a 401 at session setup as unauthorized, and a
  login that fails on a timeout, cancellation, connection failure or 403 no
  longer reads as wrong credentials (#1689)
