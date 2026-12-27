### Added

- The `agent-images` workflow builds, scans and publishes the `claude-code`,
  `codex` and `opencode` agent images to `ghcr.io` under an immutable tag, and
  moves `current` to it (#1680).

### Changed

- The agent images install pinned versions of their agent CLI, gopls and
  Serena, never the latest (#1680).
- The agent containers reach the QuicBaaS MCP listener over TLS only, on port
  11443 of the `QUICBAAS_ADDRESS` host or at `QUICBAAS_MCP_ADDRESS`. They send
  the bearer token in `QUICBAAS_MCP_TOKEN`, trust the CA bundle that
  `QUICBAAS_CA_CERT` names, and exit when the listener does not answer (#1680).
- An agent container registers its fleet node again when the registry no longer
  knows it, and deregisters it when the agent exits (#1680).
