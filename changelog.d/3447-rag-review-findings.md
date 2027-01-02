### Fixed

- The Go SDK's embedded `QRDBRAGClient` refuses a call whose authenticated
  identity carries no tenant, instead of running it as the client's default
  tenant (go-quicbaas#3447).
- The Go SDK refuses `QRDBRAG` on a transport supplied through
  `NewClientWithTransport` that has no RAG adapter, instead of dialling a
  sub-client that bypasses the supplied connection and its authentication
  (go-quicbaas#3447).
- gRPC RAG errors no longer carry backend text: a failure that describes the
  server, a deadline or an unclassified backend error returns a generic
  message with its status code kept (go-quicbaas#3447).
- An ingest stopped between a chunk's vector and its chunk key leaves no
  vector behind after a retry or a delete of the document (go-quicbaas#3447).
- A vector index pass whose coverage of the stored vectors cannot be verified
  returns an error and publishes nothing, instead of reporting success with
  vectors left out (go-quicbaas#3447).
- An MCP RAG query returns the full passage text. Entries indexed before this
  change return their stored preview until they are indexed again
  (go-quicbaas#3447).
- A token budget too small for any passage is an invalid-argument error
  naming `max_tokens`, not an internal failure (go-quicbaas#3447).
- The CLI's `rag query` sends `min_score` only when `--min-score` is given,
  including an explicit 0; otherwise the server's default applies
  (go-quicbaas#3447).
