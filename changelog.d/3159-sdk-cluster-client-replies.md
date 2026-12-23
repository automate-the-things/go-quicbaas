### Fixed

- `quicbaas cluster status` works on every transport (#3159). It reads a
  shard's members and leader through go-qrdb's cluster services
  (`ClusterMgmt().QRDBCluster()`), and on REST, QUIC and MCP the SDK decodes
  go-qrdb's replies itself. An empty, null or unreadable reply is an error,
  never an empty result. A membership change the node does not report as
  successful returns an error carrying the node's reply.
