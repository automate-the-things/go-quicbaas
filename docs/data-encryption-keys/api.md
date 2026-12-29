# Data Encryption Keys — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/data-encryption-keys/`.

One DEK surface is served: go-qrdb's tenant keyring, on every transport. The
path-addressed DEKs are retired.

## Tenant keyring — `Security().TenantDEK()`

`TenantDEK()` returns go-qrdb's `transport.DEKClient`, named
`quicbaas.DEKClient`; its methods are in
[the Go SDK page](../go-sdk/api.md#dekclient), and the CLI is
[`quicbaas dek tenant`](cli.md).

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
`NewClientWithTransport` has a tenant keyring client only over a REST, QUIC or
MCP transport; over any other, `TenantDEK()` returns an unimplemented error.

## Path-addressed DEKs — retired

No transport serves the path-addressed DEKs (row #1653). The server registers
no `/api/v1/kms/deks` route, no `quicbaas.kms.v1.DEKManagement` gRPC service
and no `quicbaas_dek_*` MCP tool. The embedded transport registers none of the
eleven methods under `quicbaas.DEK` or `quicbaas.KMS`, and each answers its
`*embedded.UnknownMethodError`. No transport advertises the `dek` family in its
capabilities report, and no CLI verb drives the methods.

The Go SDK has no client for them: `Security().DEK()`,
`quicbaas.NewDEKClient` and the package `sdk/go/client/dek` are gone. The
TypeScript SDK's `dek` client still sends the REST requests, which no route
answers; it is retired next.

`TestDEKPathAddressedSurfaceRetired` (`test/integration/cli`) proves this on
REST, QUIC and MCP, `TestDEKPathAddressedSurfaceRetired_Embedded`
(`test/integration/transport`) on the embedded transport, and
`TestSecurityServiceHoldsNoPathAddressedDEKAccessor` (`sdk/go`) for the Go SDK
accessor.
