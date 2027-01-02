### Fixed

- Every server configuration under `configs/` passes the configuration validator. The Raft samples set `server.mode: cluster` with `storage.backend: pebble` in place of the refused `storage.backend: raft`, and `memory.yaml` and `pebble-local.yaml` no longer list the `tofu` trust strategy, which needs a pin store that no key supplies (#1649).
- The files under `configs/` set only keys that the configuration has. The 3-node files name their members in `raft.join_addresses` and `raft.member_identities` with one `raft.deployment_id`, in place of the ignored `discovery.static`, `cluster` and `membership` blocks; the operator supplies the identities and the certificates (#1649).
