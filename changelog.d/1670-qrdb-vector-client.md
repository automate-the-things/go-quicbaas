### Added

- **`Search().QRDBVector()` returns go-qrdb's vector client on all six
  transports (go-quicbaas#1670).** Namespaces, vectors, the four searches,
  rebuild and compaction go to go-qrdb's own service with the platform
  credentials and the caller's tenant. Over gRPC and the Unix socket a call
  carries only the client's own bearer, even when the caller's context already
  holds another one. An embedded call acts for the tenant its context names or
  its authenticated user's tenant, else for the client's `WithTenant` tenant;
  a context naming two different tenants, and an authenticated user without a
  tenant on a call that names none, are refused as forbidden, and a call with
  no tenant as invalid input. After `Close()` every embedded call reports the
  closed client.
  While the server is sealed every embedded call is refused, also on a client
  taken before the seal, and works again after unseal. A client built with
  `NewClientWithTransport` gets a vector client only from a REST, QUIC or MCP
  transport. Over MCP, an option go-qrdb's tool does not take, and a vector ID
  above 2^53, are refused before the call instead of dropped or rounded, and
  `GetVector` returns the vector and the metadata only when the request asks
  for them.
