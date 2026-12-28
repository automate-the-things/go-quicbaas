### Changed

- `quicbaas cluster status` reads the members and leader of one shard
  (`--shard`, default 1) and prints each replica's ID, address and role.
  On a node that runs without Raft (`quicbaasd start`) it exits 0, says that
  the system shard is absent, and no longer reports the node as healthy
  (#1649).
- `quicbaas rebalance plan`, `start` and `status` call go-qrdb's rebalance
  service. go-qrdb's rebalance has no operation ID or progress stream, so
  `--operation`, `--follow`, `--max-concurrent`, `--min-keys` and
  `--rate-limit` are removed, and `--max-moves` is added.
  `--target-imbalance` is still a fraction.
- Go SDK: `ClusterMgmt().QRDBCluster()` serves authenticated calls on REST,
  QUIC and MCP. REST and QUIC requests carry the `WithAuthToken` bearer, and
  MCP tool calls carry the `WithMCPAuthToken` token or log in with
  `WithMCPCredentials` first. Before this, a client with credentials on these
  transports got Unimplemented. On these transports the members carry no API
  endpoints, so `LeaderEndpoint` returns an endpoint-unknown error.

### Removed

- QuicBaaS's own cluster service and the Go SDK's own cluster client
  (`sdk/go/client/cluster`) are removed. So are the `quicbaas.Cluster` gRPC
  calls, the REST cluster status, shards, leader, nodes and rebalance routes,
  and the MCP cluster tools. go-qrdb's cluster, membership and rebalance
  services replace them.
- TypeScript SDK: `cluster` loses `listNodes`, `leader`, `shardLeader`,
  `startRebalance`, `rebalanceStatus` and `rebalancePlan`. JavaScript SDK:
  the cluster client loses `getNodes`, `getShards`, `rebalanceCluster` and
  `getRebalanceProgress`. Both read and change membership through go-qrdb's
  node routes (`/status`, `/peers`, `/admin/topology`, `/membership/add` and
  `/membership/remove`).
