### Added

- **`Security().QRDBDEK()`: go-qrdb's DEK service through `sdk/go`** (#1653).
  The SDK re-exports go-qrdb's tenant DEK keyring client as
  `quicbaas.QRDBDEKClient`, with its request and response types, and returns
  it from `Security().QRDBDEK()`, taken from the client's one go-qrdb SDK
  client. Over gRPC and Unix the `WithAuthToken` bearer rides every call. On
  the embedded transport the new `QRDBEmbeddedServicers.DEK` serves it, with
  the tenant named by `transport.ContextWithTenant` bound as go-qrdb's
  tenant. Over REST, QUIC and MCP a client with a credential gets
  `Unimplemented`, as with `QRDBData()`, because go-qrdb's SDK transports
  there take no credential. Every call acts on the caller's own tenant, and
  go-qrdb refuses a request that names another tenant. QuicBaaS's own DEK
  store (`Security().DEK()`) is unchanged.
