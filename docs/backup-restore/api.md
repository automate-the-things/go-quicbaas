# Backup & Restore — API

> **Status: NORMATIVE** · Last verified: 2026-12-01
> The capability on every transport, with permissions. Feature folder: `docs/backup-restore/`.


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

### `quicbaas.Backup` — SDK package `sdk/go/client/backup`

Dedicated transport handlers: rest=yes, grpc=no, mcp=no; embedded routes registered: 5; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `Create` | `POST /api/v1/backups` | yes | MISSING | MISSING | yes | `backup:create` |
| `List` | `GET /api/v1/backups` | yes | MISSING | MISSING | yes | `backup:list` |
| `Restore` | `POST /api/v1/backups/{id}/restore` | yes | MISSING | MISSING | yes | `backup:create` |

### go-qrdb's backup service — `Storage().QRDBBackup()`

`sdk/go` re-exports go-qrdb's `BackupClient` as `quicbaas.QRDBBackupClient`
(with `QRDBBackupRequest`, `QRDBBackupInfo`, `QRDBRestoreRequest`,
`QRDBRestoreResult` and `QRDBVerifyResult`). `client.Storage().QRDBBackup()`
returns it over the client's QRDB transport (`sdk/go/qrdb.go`): `CreateBackup`,
`ListBackups`, `GetBackup`, `DeleteBackup`, `RestoreBackup` and `VerifyBackup`
go to the qrdb node's backup service. On the embedded transport, pass the
service as `QRDBEmbeddedServicers.Backup`; a QRDB transport without the backup
service returns an `Unimplemented` error, never a nil client.
`CreateBackup` with an encryption type or key and `RestoreBackup` with a
decryption key return `Unimplemented`, since the pinned go-qrdb does not
encrypt backup data.
Over gRPC and Unix, `CreateBackup`, `RestoreBackup`, `ListBackups`,
`GetBackup`, `DeleteBackup` and `VerifyBackup` use the node's durable backup
storage when the node has a durable backup manager (`backup.enabled` on a
backend other than `mock`); those backups survive a node restart. Without a
durable manager, `CreateBackup` answers `Unimplemented` and the other five go
to the node's own qrdb backup service. The node's own gRPC, REST, QUIC, Unix
and MCP servers and quicbaas's Unix socket and sealed-window servers all serve
the same qrdb.v1 backup proxy. Each call needs its own permission as the
system tenant: `backup:create` for `CreateBackup`, `backup:list` for
`ListBackups`, `backup:read` for `GetBackup`, `backup:delete` for
`DeleteBackup`, `backup:restore` for `RestoreBackup` and `backup:verify` for
`VerifyBackup`.
With `backup.default_encryption: aes-256-gcm` and no `backup.encryption_key`,
scheduled backups are written in plaintext with a warning, and a network
`CreateBackup` is refused with `FailedPrecondition`.
A backup ID that is not a single path component answers `InvalidArgument`.
A requested compression other than the node's configured one answers
`InvalidArgument`.
A list in which some backups' metadata cannot be read answers `Unavailable`
instead of a partial list.
Over gRPC and Unix the `WithAuthToken` bearer is sent on every call; over
REST, QUIC and MCP a client with credentials gets `Unimplemented` from
`QRDBBackup()`.



