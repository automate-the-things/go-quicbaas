### Fixed

- **The default KMS key survives a restart (go-quicbaas#1654).** The default
  was kept in the memory of one node. It is now in the replicated store, so
  every node has the same one, and any existing key, also an imported one,
  can be made the default after a restart.
