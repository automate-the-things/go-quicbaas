### Changed

- **Breaking:** reading the cluster status or the node list needs
  `admin:topology`, and reading a shard's leader needs `admin:shard_state`, on
  gRPC, REST and MCP. These are the permissions go-qrdb asks for the same
  calls, and it grants them across tenants only. A tenant role that holds
  `admin:status` no longer opens these calls; the system administrator does. A
  refused call is answered as a permission refusal, no longer as a consensus
  failure. (#2833)
