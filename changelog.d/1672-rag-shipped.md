### Changed

- **The rag row of the SPEC stays in progress (go-quicbaas#1672).** go-qrdb's
  RAG service is re-exported through `sdk/go` (`QRDBRAGClient`) on every
  transport, and chunking, ranking and context assembly match docs/rag. On a
  clustered node document ingest and delete are refused with
  FailedPrecondition until go-qrdb offers writes that check the document
  lease atomically, so the row is not yet shipped.
