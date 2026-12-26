### Fixed

- A cluster node with an unknown `discovery.type` now refuses to start, and the error names the accepted values. It used to run as `static` and find no peers (#4267).
- `HybridSearch` and `SearchByMetadata` of the vector service now work over gRPC. They used to answer `Unimplemented` (#4267).
