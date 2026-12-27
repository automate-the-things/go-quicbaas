### Changed

- **`quicbaas node add`, `node remove` and `node list` use the server's
  membership (go-quicbaas#4325).** They kept a list of nodes in the command's
  own process, so they changed nothing on the server. They now call the server
  on every transport. The node ID is the node's number and the address is its
  Raft address: `quicbaas node add 4 10.0.0.4:63000`. `node add` and
  `node remove` change one shard at a time and name the shards they changed.
- **The Go SDK's `cluster.RemoveNodeRequest` has a `ShardID` (go-quicbaas#4325).**
  The SDK sent shard 0, which the server refuses, so `RemoveNode` failed on
  every transport. Callers set the shard the node leaves.

### Removed

- **`quicbaas node replace` and the flags `--auto-replace`, `--verify-data`,
  `--evacuation-timeout`, `--health-check-interval` and
  `--health-check-timeout` (go-quicbaas#4325).** To replace a node, add the new
  one under a new number, with its identity through the API, check
  `quicbaas node list`, and run `quicbaas node remove` on the old number.
- **The failover manager and the partition detector of `pkg/ha`
  (go-quicbaas#4325).** Nothing called them: Raft elects the leader.
