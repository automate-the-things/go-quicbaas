### Fixed

- Every server configuration under `configs/` passes the configuration validator. The Raft samples set `server.mode: cluster` with `storage.backend: pebble` in place of the refused `storage.backend: raft`, and `memory.yaml` and `pebble-local.yaml` no longer list the `tofu` trust strategy, which needs a pin store that no key supplies (#1649).
