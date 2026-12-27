### Fixed

- A cluster node takes `raft.snapshot_entries`, `raft.compaction_overhead` and
  `raft.max_in_mem_log_size` from the configuration. They were accepted but
  never reached the node, which took no automatic snapshot (#1649).
