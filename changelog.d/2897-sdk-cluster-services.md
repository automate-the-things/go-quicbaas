### Added

- Go SDK: `ClusterMgmt().QRDBCluster()` returns go-qrdb's cluster membership and rebalance clients through the new `qrdbcluster` package, with the caller's bearer attached over gRPC and Unix; with credentials set, REST, QUIC and MCP return Unimplemented (#2897).
