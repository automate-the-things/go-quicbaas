### Fixed

- **The Go SDK types a writer-class refusal over gRPC and Unix (go-quicbaas#3525).**
  Over gRPC and Unix the Go SDK's services client now answers a write that
  another writer class refuses as `*errors.WriterClassRefusedError` with
  `CodeConflict`, as over the other transports. Before, it was a plain error
  with `CodeAlreadyExists`.
