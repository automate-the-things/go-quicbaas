### Changed

- **`quicbaas node add`, `node remove` and `node list` use the server's
  membership (go-quicbaas#4325).** They kept a list of nodes in the command's
  own process, so they changed nothing on the server. They now call the server
  on every transport. The node ID is the node's number and the address is its
  Raft address: `quicbaas node add 4 10.0.0.4:63000`. `node add` and
  `node remove` change one shard at a time and name the shards they changed.
- **Four flags of `node add` and `node remove` stay, and the server does not use
  them yet (go-quicbaas#4325).** They are `--health-check-interval` and
  `--health-check-timeout` of `node add`, and `--evacuation-timeout` and
  `--verify-data` of `node remove`. The help says so, and a command given one
  writes a line to standard error that names it.
- **The Go SDK's `cluster.RemoveNodeRequest` has a `ShardID` (go-quicbaas#4325).**
  The SDK sent shard 0, which the server refuses, so `RemoveNode` failed on
  every transport. Callers set the shard the node leaves.
- **`GET /api/v1/cluster/status` names the members of all shards
  (go-quicbaas#4325).** `members` held the members of the first shard only, so
  it could differ from `quicbaas node list`.
