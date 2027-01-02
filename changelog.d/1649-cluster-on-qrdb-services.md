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
  MCP tool calls carry the `WithMCPAuthToken` token, or the `WithAuthToken`
  token when that is not set. `WithMCPCredentials` is not supported over MCP:
  a client with a password and no token is refused before anything is sent.
  Over MCP the time-series and credential clients also refuse a client with
  only a password before anything is sent. Before this, a client with credentials on these
  transports got Unimplemented. On these transports the members carry no API
  endpoints, so `LeaderEndpoint` returns an endpoint-unknown error.
- **Breaking:** node replacement is refused as not implemented:
  `PUT /api/v1/cluster/nodes/{nodeId}/replace` answers 501, gRPC `ReplaceNode`
  answers `Unimplemented`, and the MCP tool `quicbaas_replace_node` and the
  embedded Go SDK return an error. Add the new member and then remove the old
  one with the membership calls, on every shard the old node holds (#1649).
- gRPC `GetClusterStats` takes the node count from the members of the platform
  shard. The call fails when the members cannot be read, instead of reporting
  one node. A service that cannot list members, as a node without a go-qrdb
  client, reports one node (#1649).
- JavaScript and TypeScript SDK: `addNode`, `removeNode`, `addMember`,
  `removeMember` and the JavaScript `createShard` throw unless the reply's
  status is `ok`; the TypeScript error is a `QuicBaaSError`, not an
  `APIError` with status 200. Both cluster clients refuse an ID above
  2^53 - 1 before the request instead of sending it changed.

### Removed

- QuicBaaS's own cluster service and the Go SDK's own cluster client
  (`sdk/go/client/cluster`) are removed. So are the `quicbaas.Cluster` gRPC
  calls, the REST cluster status, shards, leader, nodes and rebalance routes,
  and the MCP cluster tools. go-qrdb's cluster, membership and rebalance
  services replace them.
- **Breaking:** the TypeScript SDK's `cluster` client loses `listNodes`,
  `leader`, `shardLeader`, `startRebalance`, `rebalanceStatus` and
  `rebalancePlan`. Use `peers()` for the members and leaders, `status()` and
  `topology()` for the node and its shards, and `addMember()` and
  `removeMember()` to change membership.
- **Breaking:** the JavaScript SDK's cluster client loses `getNodes`,
  `getShards`, `rebalanceCluster` and `getRebalanceProgress`. Use `getPeers()`
  for the members, and `clusterStatus()` and `getTopology()` for the shards.
- Neither SDK has a rebalance call any more. Use `quicbaas rebalance`, the Go
  SDK's `ClusterMgmt().QRDBCluster()` or go-qrdb's `/v1/rebalance` routes.
