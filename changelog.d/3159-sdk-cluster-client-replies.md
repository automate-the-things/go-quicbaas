### Fixed

- The Go SDK cluster client no longer rejects the daemon's reply as "invalid
  response type" on the REST, QUIC and MCP transports (#3159). `Status`,
  `Nodes`, `AddNode` and `RemoveNode` now return the same SDK types they
  return on gRPC, so `quicbaas cluster status` works on every transport. On
  REST and QUIC, `Nodes` now reads `GET /api/v1/cluster/nodes/` (it posted to
  the add-node route) and `RemoveNode` calls the node's delete route. On MCP,
  `Nodes` is served from the cluster status tool, and `AddNode` and
  `RemoveNode` call `quicbaas_add_node` and `quicbaas_remove_node`. A node add
  or removal the daemon does not report as successful returns an error with
  the daemon's message.
