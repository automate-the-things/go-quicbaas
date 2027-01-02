# Composition — API

> **Status: NORMATIVE** · Last verified: 2026-12-23

Composition has no API of its own. It decides which project answers a call on
the shared server. This page says who serves what, and lists the key and
certificate calls QuicBaaS serves under `/api/v1/xkms/`. The Go calls for a
program that embeds the server are in [user.md](user.md).

## Who serves what

| Capability | Served by | Reference |
|---|---|---|
| KMS service | QuicBaaS | [KMS](../kms/api.md) |
| Certificate authority, ACME | QuicBaaS and go-xkms | [Certificate authority](../certificate-authority/api.md) |
| Barrier: status, initialize, unseal, seal, rekey | go-qrdb's service on this server. The REST routes under `/api/v1/barrier/` are QuicBaaS's and pass each call to it | [Barrier](../barrier/api.md) |
| Ceremonies and first boot | go-qrdb's service. QuicBaaS serves its own `/api/v1/init/` routes only on the listener that runs while the barrier is sealed | [Bootstrap](../bootstrap/api.md) |
| Named credentials | go-qrdb | [Credentials](../credentials/api.md) |
| Attestation | QuicBaaS | [Attestation](../attestation/api.md) |
| Login, WebAuthn, FIDO2 | QuicBaaS, go-xkms for WebAuthn | [IAM](../iam/api.md) |
| SSH keys and signing | QuicBaaS | [SSH](../ssh/api.md) |
| Keys, PIV, PIN and FIDO2 over gRPC and MCP | go-xkms's module | [Key Management — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/api.md) |

## Calls under `/api/v1/xkms/`

QuicBaaS serves these REST routes itself. Only the CA calls also have an MCP
tool from QuicBaaS. For gRPC, the Unix socket and the other MCP tools, use
go-xkms's own services in the link above. On the Unix socket QuicBaaS also
serves its own certificate, trust and PIV gRPC services; a TCP caller gets
`Unimplemented` for them. QUIC here means REST over HTTP/3 on the REST port, so
it has the same routes.

### Keys and backends

| Call | Route | Permission |
|---|---|---|
| List backends | `GET /api/v1/xkms/backends` | `backends:list` |
| Get a backend | `GET /api/v1/xkms/backends/{id}` | `backends:read` |
| Health | `GET /api/v1/xkms/health` | `admin:health` |
| List or create keys | `GET`, `POST /api/v1/xkms/keys` | `keys:list`, `keys:create` |
| Get or delete a key | `GET`, `DELETE /api/v1/xkms/keys/{id}` | `keys:get`, `keys:delete` |
| Rotate | `POST /api/v1/xkms/keys/{id}/rotate` | `keys:rotate` |
| Sign, verify | `POST /api/v1/xkms/keys/{id}/sign`, `POST /api/v1/xkms/keys/{id}/verify` | `keys:sign`, `keys:verify` |
| Encrypt, decrypt | `POST /api/v1/xkms/keys/{id}/encrypt`, `POST /api/v1/xkms/keys/{id}/decrypt` | `keys:encrypt`, `keys:decrypt` |
| List versions | `GET /api/v1/xkms/keys/{id}/versions` | `keys:list` |
| Turn a version on or off | `POST /api/v1/xkms/keys/{id}/versions/{version}/enable`, or `/disable` | `keys:rotate` |
| Turn all versions on or off | `POST /api/v1/xkms/keys/{id}/versions/enable-all`, or `/disable-all` | `keys:rotate` |
| Seal data | `POST /api/v1/xkms/seal` | `keys:encrypt` |
| Unseal data | `POST /api/v1/xkms/unseal` | `keys:decrypt` |
| Can the backend seal | `GET /api/v1/xkms/seal/capability` | `keys:list` |

### Certificate store

| Call | Route | Permission |
|---|---|---|
| List or store certificates | `GET`, `POST /api/v1/xkms/certs` | `certs:list`, `certs:generate` |
| Get a certificate, or check that it exists | `GET`, `HEAD /api/v1/xkms/certs/{id}` | `certs:read` |
| Delete a certificate | `DELETE /api/v1/xkms/certs/{id}` | `certs:revoke` |

### Certificate authority

`none` means that the call has no MCP tool; use the REST route.

| Call | Route | MCP tool | Permission |
|---|---|---|---|
| CA chain | `GET /api/v1/xkms/ca/bundle` | `xkms_ca_getBundle` | `ca:read` |
| CA certificate | `GET /api/v1/xkms/ca/cert` | `xkms_ca_getCert` | `ca:read` |
| Trust for node links | `GET /api/v1/xkms/ca/node-link-trust` | none | `ca:read` |
| Issue a certificate | `POST /api/v1/xkms/ca/issue` | `xkms_ca_issueCert` | `certs:generate` |
| Sign a CSR | `POST /api/v1/xkms/ca/sign` | `xkms_ca_signCSR` | `certs:generate` |
| Revoke | `POST /api/v1/xkms/ca/revoke` | `xkms_ca_revokeCert` | `certs:revoke` |
| Create a CRL | `POST /api/v1/xkms/ca/crl` | `xkms_ca_generateCRL` | `certs:revoke` |
| Is a serial revoked | `GET /api/v1/xkms/ca/revoked/{serial}` | `xkms_ca_isRevoked` | `certs:read` |

### PIN

| Call | Route | Permission |
|---|---|---|
| Set the officer or user PIN | `POST /api/v1/xkms/pin/so/set`, `POST /api/v1/xkms/pin/user/set` | `pin:write` |
| Change it | `POST /api/v1/xkms/pin/so/change`, `POST /api/v1/xkms/pin/user/change` | `pin:write` |
| Verify it | `POST /api/v1/xkms/pin/so/verify`, `POST /api/v1/xkms/pin/user/verify` | `pin:read` |
| Lockout state | `GET /api/v1/xkms/pin/lockout` | `pin:read` |
| Reset the lockout | `POST /api/v1/xkms/pin/lockout/reset` | `pin:write` |

### PIV

| Call | Route | Permission |
|---|---|---|
| List slots | `GET /api/v1/xkms/piv/slots` | `piv:read` |
| Get, store or delete a certificate | `GET`, `PUT`, `DELETE /api/v1/xkms/piv/slots/{slot}/cert` | `piv:read`, `piv:write`, `piv:delete` |
| Create a CSR | `POST /api/v1/xkms/piv/slots/{slot}/csr` | `piv:use` |
| Generate a key | `POST /api/v1/xkms/piv/slots/{slot}/key` | `piv:write` |

### FIDO2

| Call | Route | Permission |
|---|---|---|
| Register a device | `POST /api/v1/xkms/fido2/register/begin`, `POST /api/v1/xkms/fido2/register/finish` | `user_authfactors:add` |
| Start adding a credential | `POST /api/v1/xkms/fido2/credentials/begin` | `user_authfactors:add` |
| Authenticate | `POST /api/v1/xkms/fido2/authenticate/begin`, `POST /api/v1/xkms/fido2/authenticate/finish` | `user_authfactors:get` |

### SSH

The routes under `/api/v1/xkms/v1/ssh/` are the same calls as those under
`/api/v1/ssh/`, with the same permissions, for go-xkms's REST client. The calls
are described in [SSH](../ssh/api.md).

## Trust packages in the SDK

A client uses these packages to trust a server before it has the server's CA.
They re-export go-xkms.

| Package | Content |
|---|---|
| `sdk/go/xkms/trust/resolver` | Tries a list of strategies in order: `dane`, `noise`, `spki`, `embedded`, `ca-file`, `provider-ca`, `tofu` |
| `sdk/go/xkms/trust/bootstrap` | Fetches the CA bundle; `ModeTOFU` with `TOFUConfig` and a `PinStore` pins the first key seen |
| `sdk/go/xkms/trust/dane` | DANE records |
| `sdk/go/xkms/trust/fetcher` | Bundle fetcher |

The server config also accepts a `trust:` block and checks it. Nothing reads it
after that, so it has no effect. See
[Trust Bootstrap](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/architecture.md)
in go-xkms for the strategies.
