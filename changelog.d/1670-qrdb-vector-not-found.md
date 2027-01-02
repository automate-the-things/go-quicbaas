### Added

- **`quicbaas.QRDBKeyNotFoundError` names go-qrdb's not-found error
  (go-quicbaas#1670).** `Search().QRDBVector()` answers with it over gRPC and
  the Unix socket for a namespace or a vector that does not exist, so a
  consumer matches the error without importing go-qrdb. The vector user guide
  shows how to use the client and which error each transport returns.
