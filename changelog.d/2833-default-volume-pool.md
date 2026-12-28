### Fixed

- A node started on a new data directory makes its default volume pool, the
  directory `tenant-pools/default` with mode 0700, and records the pool in the
  replicated pool catalog, so a tenant barrier can be registered on it. A node
  that cannot make the directory or record the pool does not start. (#2833)
