# Credentials — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/credentials/`.

Named credentials are go-qrdb's credential service. QuicBaaS adds no
credential route, method or tool of its own: it serves go-qrdb's surface on
its listeners and reaches it from `sdk/go` through `Security().Credentials()`.
The schemas and the service behaviour are documented by go-qrdb:
[go-qrdb credentials API](https://github.com/automate-the-things/go-qrdb/blob/main/docs/credentials/api.md).

Certificates are not part of this feature. Issuing, signing, revoking and
verifying certificates, and `GetTLSConfig` (TLS 1.3 only; a request that names
`min_version` is refused), are the certificate authority:
[certificate-authority/api.md](../certificate-authority/api.md).

## Capability matrix

| Capability | REST | gRPC (`qrdb.v1.QRDBService`) | QUIC | MCP tool | Unix socket | Embedded SDK (`CredentialClient`) | Permission |
|---|---|---|---|---|---|---|---|
| Store a value | `POST /v1/credentials/store` | `CredentialStore` | REST route over HTTP/3 | `qrdb_credential_store` ¹ | `CredentialStore` | `CredentialStore` | `credentials:store` |
| Submit a value | `POST /v1/credentials/submit` | `CredentialSubmit` | REST route over HTTP/3 | `qrdb_credential_submit` | `CredentialSubmit` | `CredentialSubmit` | `credentials:submit` |
| Retrieve the current value | `GET /v1/credentials/{name}/value` | `CredentialRetrieve` | REST route over HTTP/3 | `qrdb_credential_retrieve` ¹ | `CredentialRetrieve` | `CredentialRetrieve` | `credentials:retrieve` |
| Retrieve a version | `GET /v1/credentials/{name}/versions/{version}` | `CredentialRetrieveVersion` | REST route over HTTP/3 | `qrdb_credential_retrieve_version` | `CredentialRetrieveVersion` | `CredentialRetrieveVersion` | `credentials:retrieve_version` |
| List versions | `GET /v1/credentials/{name}/versions` | `CredentialListVersions` | REST route over HTTP/3 | `qrdb_credential_list_versions` | `CredentialListVersions` | `CredentialListVersions` | `credentials:list_versions` |
| Rotate | `POST /v1/credentials/{name}/rotate` | `CredentialRotate` | REST route over HTTP/3 | `qrdb_credential_rotate` | `CredentialRotate` | `CredentialRotate` | `credentials:rotate` |
| Reap expired versions | `POST /v1/credentials/{name}/gc` | `CredentialGCExpired` | REST route over HTTP/3 | `qrdb_credential_gc_expired` | `CredentialGCExpired` | `CredentialGCExpired` | `credentials:gc_expired` |
| Delete | `DELETE /v1/credentials/{name}` | `CredentialDelete` | REST route over HTTP/3 | `qrdb_credential_delete` | `CredentialDelete` | `CredentialDelete` | `credentials:delete` |
| List names | `GET /v1/credentials` | `CredentialList` | REST route over HTTP/3 | `qrdb_credential_list` | `CredentialList` | `CredentialList` | `credentials:list` |
| Active strategy | `GET /v1/credentials/strategy` | `CredentialStrategy` | REST route over HTTP/3 | `qrdb_credential_strategy` | `CredentialStrategy` | `CredentialStrategy` | `credentials:strategy` |

¹ Served by go-qrdb's own MCP tools on a node that mounts go-qrdb. The
QuicBaaS MCP server registers the other eight `qrdb_credential_*` tools and
not these two: on that server they are **MISSING**.

How each column is reached:

- **REST** — go-qrdb's REST server serves `/v1/credentials` on the QuicBaaS
  REST listener. QuicBaaS mounts no handler of its own for these paths.
- **gRPC** — `quicbaasd` registers go-qrdb's `qrdb.v1.QRDBService` on its
  gRPC server. The permission of each method is in the gRPC authorization
  table.
- **QUIC** — the SDK's QUIC transport sends the REST route over HTTP/3.
  HTTP/3 is served by go-qrdb's REST server; see
  [multiprotocol-api/architecture.md](../multiprotocol-api/architecture.md#quic-sdk-client-only).
- **Unix socket** — the same gRPC methods over the Unix socket
  (`server.unix.socket`).
- **MCP** — `qrdb_credential_*` tools, with the value carried as base64 in
  the JSON arguments.
- **Embedded** — `Security().Credentials()` on an SDK client built with
  `WithEmbeddedQRDB` calls the node's credential service in process.

## Values

A credential value is bytes (`[]byte` in Go). Over REST and MCP, JSON carries
it as base64; over gRPC, QUIC and the Unix socket it is a protobuf `bytes`
field.

Rotate takes `new_value` and `grace_period_seconds`. A grace of `0` wipes the
previous version at once; a negative grace is refused. The response carries
`name`, `previous_version`, `new_version` and, when grace is set,
`grace_until_unix`. A rotate of a name that does not exist yet stores
version 1.

A version of `0` means the current version. List and list-versions return
names and metadata only, never values.

Strategy answers `manual` or `barrier`.

## Errors

| Condition | REST | gRPC / Unix |
|---|---|---|
| Credential or version not found | 404 | `NOT_FOUND` |
| Version whose grace period has elapsed | 404 | `NOT_FOUND` |
| Barrier sealed under the `barrier` strategy | 503 | `UNAVAILABLE` |
| No credential service on the node | 501 | `UNIMPLEMENTED` |
| Strategy that cannot enumerate | 501 | `UNIMPLEMENTED` |
| Missing permission | 403 | `PERMISSION_DENIED` |

Under the `manual` strategy a retrieve of a name with no value waits until a
value is submitted or the request's deadline ends.

In `sdk/go` an expired version is `ErrVersionExpired` and a strategy that
cannot enumerate is `ErrEnumerationNotSupported`; both are re-exported from
go-qrdb.
