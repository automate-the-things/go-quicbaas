### Changed

- **The rag row of the SPEC is shipped (go-quicbaas#1672).** go-qrdb's RAG
  service is re-exported through `sdk/go` (`QRDBRAGClient`) on every
  transport, and chunking, ranking and context assembly match docs/rag.
