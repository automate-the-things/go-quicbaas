# Backup & Restore — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/backup-restore/`.

## Transport matrix

One row per capability. The columns give the server-side form on each
transport and the permission it checks.

- **REST** — the route in `pkg/api/rest/routes.go`; the permission is the one
  in `pkg/api/rest/routes_permissions_generated.go`.
- **gRPC** — the `quicbaas.v1.QuicBaaS` method; the permission is the one in
  `pkg/api/grpc/authz_mapping.go`.
- **QUIC** — the REST route carried over HTTP/3: `sdk/go/transport/quic`
  embeds the REST transport and swaps only its HTTP client.
- **MCP** — the tool in `pkg/api/mcp/tools.go`; the permission is the one in
  `pkg/api/mcp/authz_qrdb.go`.
- **Unix** — the gRPC method over the Unix socket: `sdk/go/transport/unix`
  delegates every request to the gRPC transport.
- **Embedded SDK** — the `service/method` key in
  `sdk/go/transport/embedded/transport.go`.

| Capability | REST | gRPC | QUIC | MCP | Unix | Embedded SDK | Permission |
|---|---|---|---|---|---|---|---|
| Create a backup | `POST /api/v1/backups` | `CreateBackup` | `POST /api/v1/backups` | `quicbaas_backup_create` | `CreateBackup` | `quicbaas.Backup/Create` | `backup:create` |
| List backups | `GET /api/v1/backups` | `ListBackups` | `GET /api/v1/backups` | `quicbaas_backup_list` | `ListBackups` | `quicbaas.Backup/List` | `backup:list` |
| Restore a backup | `POST /api/v1/backups/{id}/restore` | `RestoreBackup` | `POST /api/v1/backups/{id}/restore` | `quicbaas_backup_restore` | `RestoreBackup` | `quicbaas.Backup/Restore` | REST and QUIC: `backup:create`; gRPC, Unix and MCP: `backup:restore` |
| Delete a backup | `DELETE /api/v1/backups/{id}` | `DeleteBackup` | `DELETE /api/v1/backups/{id}` | `quicbaas_backup_delete` | `DeleteBackup` | `quicbaas.Backup/Delete` | `backup:delete` |
| Verify a backup | `POST /api/v1/backups/{id}/verify` | `VerifyBackup` | `POST /api/v1/backups/{id}/verify` | `quicbaas_backup_verify` | `VerifyBackup` | `quicbaas.Backup/Verify` | REST and QUIC: `backup:create`; gRPC, Unix and MCP: `backup:verify` |
| Backup status | `GET /api/v1/backups/{id}/status` | MISSING | `GET /api/v1/backups/{id}/status` | MISSING | MISSING | MISSING | `backup:read` |

## Go SDK — `sdk/go/client/backup`

`backup.NewClient(transport)` returns a `Client` with five methods. Each sends
service `quicbaas.Backup` and the method name below.

| Method | Request | Response | Sent as |
|---|---|---|---|
| `Create` | `*BackupRequest` | `*BackupResponse` | `Create` |
| `List` | — | `*ListBackupsResponse` | `List` |
| `Restore` | `*RestoreRequest` | `*RestoreResponse` | `Restore` |
| `Delete` | `*DeleteRequest` | `*DeleteResponse` | `Delete` |
| `Verify` | `*VerifyRequest` | `*VerifyResponse` | `Verify` |

The client's transports route these as follows:

- **REST and QUIC** route `Create`, `List`, `Restore`, `Delete`, `Verify` and
  `Status` to the routes in the matrix.
- **gRPC and Unix** route `Create`, `List`, `Restore`, `Delete` and `Verify`;
  any other method returns `Unimplemented`.
- **MCP** calls the tool `quicbaas_backup_<method>` (snake case) and decodes
  the results of `Create`, `List`, `Restore`, `Delete` and `Verify`.
- **Embedded** serves `Create`, `List`, `Restore`, `Delete` and `Verify`.

## go-qrdb's backup service — `Storage().QRDBBackup()`

go-qrdb owns this service; see the
[go-qrdb backup API](https://github.com/automate-the-things/go-qrdb/blob/main/docs/backup-restore/api.md).
QuicBaaS re-exports its client and adds these rules.

`sdk/go` re-exports go-qrdb's `BackupClient` as `quicbaas.QRDBBackupClient`,
with `QRDBBackupRequest`, `QRDBBackupInfo`, `QRDBRestoreRequest`,
`QRDBRestoreResult` and `QRDBVerifyResult`. `client.Storage().QRDBBackup()`
returns it over the client's QRDB transport (`sdk/go/qrdb.go`):
`CreateBackup`, `ListBackups`, `GetBackup`, `DeleteBackup`, `RestoreBackup` and
`VerifyBackup` go to the qrdb node's backup service.

- On the embedded transport, pass the service as
  `QRDBEmbeddedServicers.Backup`. A QRDB transport without the backup service
  returns an `Unimplemented` error, never a nil client.
- `CreateBackup` with an encryption type or key, and `RestoreBackup` with a
  decryption key, return `Unimplemented`: go-qrdb does not encrypt backup data.
- Over a network transport `CreateBackup` returns `Unimplemented`, because a
  QuicBaaS node's go-qrdb backup service keeps backups in memory only. Use
  `sdk/go/client/backup` for durable backups. The node's own gRPC servers
  refuse a direct `qrdb.v1` `BackupCreate` for the same reason
  (`pkg/server/qrdb_backup_servicer.go`).
- The `qrdb.v1.QRDBService` backup methods are open only to a system-tenant
  identity, whatever permissions a token carries.
- Over gRPC and Unix the `WithAuthToken` bearer is sent on every call. Over
  REST, QUIC and MCP a client with credentials gets `Unimplemented` from
  `QRDBBackup()`.
