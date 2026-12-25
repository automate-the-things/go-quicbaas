### Fixed

- **A vector export holds every vector of the namespace (go-quicbaas#4213).**
  Over gRPC and in the embedded client, a batch size above 1000 ended the
  export after 1000 vectors without an error, and pages could repeat or miss
  vectors. The export now reads the namespace once and sends at most 1000
  vectors in a batch.
