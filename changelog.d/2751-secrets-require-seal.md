### Changed

- **Secrets require a configured seal** (#2751). Secrets are refused unless
  a seal other than `none` is configured. The refusal holds on every
  transport, the Unix socket included. Every secret read and write (store,
  get, list, watch, version reads, rollback, rotate, ensure) answers HTTP 412
  on REST and QUIC, `FailedPrecondition` on gRPC and on the Unix socket, which
  serves gRPC, the MCP precondition-failed code, and the typed error on the
  embedded SDK, with a message naming `seal.enabled` and `seal.strategy`.
  Listing a secret's versions, delete and destroy still work. Under the
  `services/<name>/` prefix of a bound service they are refused too, until the
  node has a seal. There is no migration: a node without an at-rest barrier is
  redeployed on a fresh data directory with `seal.enabled: true` and a
  `seal.strategy` other than `none`.
  The shipped configurations and compose files now enable the seal with
  `strategy: auto`. A node without a TPM starts sealed: unseal it with
  `quicbaas barrier init` the first time and `quicbaas barrier unseal` after
  each restart.
