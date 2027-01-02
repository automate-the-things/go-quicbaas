### Fixed

- Embedded `QRDBData()` KV, batch, transaction, MVCC and index calls bound to a tenant are served from that tenant's keyspace instead of being refused; authenticated REST, QUIC and MCP `QRDBData()` still returns Unimplemented, with an error that names the missing go-qrdb transport credential option (#1652).
