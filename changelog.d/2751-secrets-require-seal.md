### Changed

- **Secrets require a configured seal** (#2751). Secrets are refused unless
  a seal other than `none` is configured. Every secret read and write (store,
  get, list, version reads, rollback, rotate, ensure) answers HTTP 412 on REST
  and QUIC, `FailedPrecondition` on gRPC and the Unix socket, the MCP
  precondition-failed code, and the typed error on the embedded SDK, with a
  message naming `seal.enabled` and `seal.strategy`. Delete, destroy and
  version listing still work. Migration: before upgrading a node that holds
  secrets, set `seal.enabled: true` with `seal.strategy: passphrase` (or
  another strategy) and supply `QUICBAAS_SEAL_PASSPHRASE` or unseal the node.
  The shipped configurations and compose files now enable the seal; the
  compose files require `QUICBAAS_SEAL_PASSPHRASE` to be set.
