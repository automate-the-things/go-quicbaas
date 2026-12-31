### Added

- **`Search().QRDBVector()` returns go-qrdb's vector client on all six
  transports (go-quicbaas#1670).** Namespaces, vectors, the four searches,
  rebuild and compaction go to go-qrdb's own service with the platform
  credentials and the caller's tenant. Over MCP, an option go-qrdb's tool does
  not take, and a vector ID above 2^53, are refused before the call instead of
  dropped or rounded.
