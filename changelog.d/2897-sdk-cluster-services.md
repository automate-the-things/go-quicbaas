### Added

- Go SDK: `ClusterMgmt().QRDBCluster()` returns go-qrdb's cluster membership and rebalance clients through the new `qrdbcluster` package, with the caller's bearer attached over gRPC and Unix; on REST, QUIC and MCP the transport's own cluster client carries the client's credentials (#2897, #1649).
