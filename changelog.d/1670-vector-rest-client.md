### Fixed

- **Listing vectors with the Go SDK over REST follows its pages (go-quicbaas#4221).**
  The SDK now sends the page size and offset the server reads,
  `include_vectors` returns the vectors, and unfiltered pages are ordered by
  ID and end.
- **Vector search with the Go SDK over REST returns IDs, vectors and metadata (go-quicbaas#4222).**
  Metadata filters now reach the server; a filter operator other than
  equality, or a combination other than AND, is refused with an error.
- **A REST vector export holds every vector or fails (go-quicbaas#4213).**
  A batch size above 1000 no longer ends the export after 1000 vectors, and a
  failed read is reported as an error instead of a short file with status 200.
