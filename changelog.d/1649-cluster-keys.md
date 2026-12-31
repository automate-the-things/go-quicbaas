### Changed

- A cluster node does not start when a `raft` or `discovery` key that has no
  effect is set to something other than its default; the error names the keys.
  They are listed in `docs/cluster/user.md` under "Keys without effect" (#1649).

### Fixed

- A cluster node takes `raft.snapshot_entries`, `raft.compaction_overhead` and
  `raft.max_in_mem_log_size` from the configuration. They were accepted but
  never reached the node, which took no automatic snapshot (#1649).
