### Fixed

- **The Go SDK's MCP transport reports a server's 400 "Missing session ID"
  as a terminated session.** It already did so for a 404. A caller such as
  the stdio bridge can now recognise either answer and initialize again
  (#1692).
