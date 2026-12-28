# Data Encryption Keys — API

> **Status: NORMATIVE** · Last verified: 2026-08-19
> The capability on every transport, with permissions. Feature folder: `docs/data-encryption-keys/`.


## Transport matrix

Every row below is derived from source, not from prose. The columns mean:

- **SDK method** — the method name `sdk/go/client/<pkg>` passes to
  `transport.Request(ctx, serviceName, "<method>", req)`.
- **REST route (transport)** — where `sdk/go/transport/rest` sends it.
- **Served?** — whether that exact method+path pair is registered in the
  server's route table (`pkg/api/rest/*.go`). A **no** is a live SDK-to-server
  mismatch, not a documentation gap.
- **gRPC** — whether `sdk/go/transport/grpc` routes the service through a typed
  handler. **Unix inherits this column exactly**: the Unix transport is gRPC
  over `AF_UNIX` and delegates every `Request` to it
  (`sdk/go/transport/unix/transport.go:114`).
- **QUIC** is likewise not a separate column: `sdk/go/transport/quic` embeds
  `*rest.Transport` and swaps only the `http.Client` for an `http3.Transport`
  (`sdk/go/transport/quic/transport.go:86`), so every QUIC row is its REST row
  carried over HTTP/3. See the caveat in
  [../multiprotocol-api/architecture.md](../multiprotocol-api/architecture.md):
  **no component in this repository serves HTTP/3 today.**
- **MCP** — whether the SDK routes the service to an MCP tool; the registered
  server-side tool names are listed above the table.
- **Embedded** — the `service/method` key registered in
  `sdk/go/transport/embedded/transport.go`.
- **Permission** — `resource:action` from
  `pkg/api/rest/routes_permissions_generated.go`.

### `quicbaas.DEK` — SDK package `sdk/go/client/dek`

The path-addressed DEK surface is retired (row #1653, R4, owner decision
2026-12-09): the server registers no `/api/v1/kms/deks` route and no
`quicbaas_dek_*` MCP tool, and the embedded transport registers none of
the eleven methods under `quicbaas.DEK` or `quicbaas.KMS`, so every row
below is **no**. `TestDEKPathAddressedSurfaceRetired` (`test/integration/cli`)
proves it on REST, QUIC and MCP, and
`TestDEKPathAddressedSurfaceRetired_Embedded` (`test/integration/transport`)
on the embedded transport, where each method answers the transport's
`*embedded.UnknownMethodError`. No transport advertises the `dek` family in
its capabilities report. The SDK package goes next, with the SDK's
`Security().DEK()`; the tenant keyring that replaces it is
`Security().TenantDEK()` (`quicbaas dek tenant`).

Dedicated transport handlers: rest=yes, grpc=no, mcp=no; embedded routes registered: 0; REST routes served: 0; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `ClearDEKSafety` | `DELETE /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `CreateDEK` | dedicated handler (path not statically recoverable) | **no** | MISSING | MISSING | no | — |
| `DeleteDEK` | `DELETE /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `GetDEK` | `GET /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `GetDEKStatus` | `GET /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `GetReencryptionProgress` | `GET /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `ListDEKs` | `GET /api/v1/kms/deks` | **no** | MISSING | MISSING | no | — |
| `RotateDEK` | `POST /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `SetDEKSafety` | `PUT /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `SetDefaultDEK` | `POST /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |
| `StartReencryption` | `POST /api/v1/kms/deks/` | **no** | MISSING | MISSING | no | — |



