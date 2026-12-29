### Fixed

- **A vector export holds every vector of the namespace (go-quicbaas#4213).**
  Over gRPC and in the embedded client, a batch size above 1000 ended the
  export after 1000 vectors without an error, and pages could repeat or miss
  vectors. On storage that can list a whole namespace, as the node's can, the
  export now lists the IDs once and reads the vectors one batch at a time, in
  the order of the IDs. On other storage it still reads by pages, which can
  miss vectors when the storage keeps no order; it no longer repeats a vector
  or runs without end. A batch holds at most 1000 vectors, and the last chunk
  is always marked final. An export of a shard the vector service does not
  read is now refused. The REST export is not changed.
