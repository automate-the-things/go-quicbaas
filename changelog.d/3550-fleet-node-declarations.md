### Added

- **A tenant declares its fleet nodes (go-quicbaas#3550).** Declarations are
  served over REST, QUIC, MCP and the embedded transport, in `sdk/go` and by
  `quicbaas fleet declared-node`. A node's names are reserved when it is
  declared, and a declaration's id is never reused.
