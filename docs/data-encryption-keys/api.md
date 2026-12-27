# Data Encryption Keys — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/data-encryption-keys/`.

Two DEK surfaces are in the SDK. The tenant keyring is go-qrdb's and is
served on every transport. The path-addressed DEK client is retired: no
transport serves it.

## Tenant keyring — `Security().TenantDEK()`

go-qrdb owns the keyring, its routes, its MCP tools and its permissions; see
[go-qrdb's tenant DEK pages](https://github.com/automate-the-things/go-qrdb/blob/main/docs/tenant-dek/api.md).
go-quicbaas serves them on its node and reaches them from the SDK:

- **REST**: the SDK's REST transport sends the call to the node.
- **QUIC**: the same REST call over the QUIC transport's HTTP/3 client.
- **gRPC** and **Unix**: go-qrdb's gRPC client, `qrdb.v1.QRDBService`, with
  the platform bearer as authorization metadata.
- **MCP**: the SDK's MCP transport calls go-qrdb's `qrdb_dek_*` tool.
- **Embedded**: the node's own keyring servicer, wired in as
  `QRDBEmbeddedServicers.DEK`, bound to the caller's tenant.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| Status | `GET /v1/dek/status` | `TenantDEKStatus` | `qrdb_dek_status` | `TenantDEKStatus` | `dek:status` |
| Rotate | `POST /v1/dek/rotate` | `TenantDEKRotate` | `qrdb_dek_rotate` | `TenantDEKRotate` | `dek:rotate` |
| Retire | `POST /v1/dek/retire` | `TenantDEKRetire` | `qrdb_dek_retire` | `TenantDEKRetire` | `dek:retire` |
| Encrypt | `POST /v1/dek/encrypt` | `TenantDEKEncrypt` | `qrdb_dek_encrypt` | `TenantDEKEncrypt` | `dek:encrypt` |
| Decrypt | `POST /v1/dek/decrypt` | `TenantDEKDecrypt` | `qrdb_dek_decrypt` | `TenantDEKDecrypt` | `dek:decrypt` |
| Rewrap | `POST /v1/dek/rewrap` | `TenantDEKRewrap` | `qrdb_dek_rewrap` | `TenantDEKRewrap` | `dek:rewrap` |

Every call acts on the caller's own tenant. A client built with
`NewClientWithTransport` and no address has no tenant keyring client on
gRPC or Unix: the call is refused as unimplemented.

## Path-addressed DEKs — `Security().DEK()`, service `quicbaas.DEK`

The SDK package `sdk/go/client/dek` sends eleven methods to the service
`quicbaas.DEK`. No transport serves them (row #1653). The server registers no
`/api/v1/kms/deks` route, no `quicbaas.kms.v1.DEKManagement` gRPC service and no
`quicbaas_dek_*` MCP tool, so the SDK's REST, QUIC and MCP requests are not
served, and its gRPC and Unix transports answer unimplemented. The embedded
transport registers none of the eleven methods under `quicbaas.DEK` or
`quicbaas.KMS`, and each answers its `*embedded.UnknownMethodError`. No
transport advertises the `dek` family in its capabilities report. The SDK
package and `Security().DEK()` are retired next; the tenant keyring replaces
them.

`TestDEKPathAddressedSurfaceRetired` (`test/integration/cli`) proves this on
REST, QUIC and MCP, and `TestDEKPathAddressedSurfaceRetired_Embedded`
(`test/integration/transport`) on the embedded transport.

| SDK method | REST request the SDK sends (not served) | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| `CreateDEK` | `POST /api/v1/kms/deks` | MISSING | MISSING | MISSING | — |
| `GetDEK` | `GET /api/v1/kms/deks/{path}` | MISSING | MISSING | MISSING | — |
| `ListDEKs` | `GET /api/v1/kms/deks` | MISSING | MISSING | MISSING | — |
| `RotateDEK` | `POST /api/v1/kms/deks/{path}/rotate` | MISSING | MISSING | MISSING | — |
| `DeleteDEK` | `DELETE /api/v1/kms/deks/{path}` | MISSING | MISSING | MISSING | — |
| `GetDEKStatus` | `GET /api/v1/kms/deks/{path}/status` | MISSING | MISSING | MISSING | — |
| `SetDefaultDEK` | `POST /api/v1/kms/deks/{path}/set-default` | MISSING | MISSING | MISSING | — |
| `SetDEKSafety` | `PUT /api/v1/kms/deks/{path}/safety` | MISSING | MISSING | MISSING | — |
| `ClearDEKSafety` | `DELETE /api/v1/kms/deks/{path}/safety` | MISSING | MISSING | MISSING | — |
| `StartReencryption` | `POST /api/v1/kms/deks/{path}/reencrypt` | MISSING | MISSING | MISSING | — |
| `GetReencryptionProgress` | `GET /api/v1/kms/deks/{path}/reencrypt` | MISSING | MISSING | MISSING | — |

No CLI verb drives these methods.
