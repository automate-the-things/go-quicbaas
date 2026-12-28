### Changed

- **Breaking:** the Go SDK's refusal of a redirect that carries a credential
  has one exported name, `transport.ErrInsecureRedirect` in
  `sdk/go/transport` (#4395). `rest.ErrInsecureRedirect` and
  `mcp.ErrInsecureRedirect` are gone. Every redirect refused before is still
  refused, with the same error. Migration: match
  `errors.Is(err, transport.ErrInsecureRedirect)` where code named the REST or
  MCP error.
