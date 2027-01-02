# Certificate Authority — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/certificate-authority/`.

The CA, ACME and trust services belong to go-xkms and are documented there:
[Certificate Authority — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/certificate-authority/api.md),
[ACME Issuance — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/acme-issuance/api.md),
[Trust Bootstrap — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/api.md).
This page lists how a QuicBaaS client reaches them on each transport. The
mounted go-xkms routes under `/api/v1/xkms/ca/*` are in
[Composition — API](../composition/api.md).

> **To be removed.** `/api/v1/certificate` and `/api/v1/acme/*` below are
> QuicBaaS's own certificate service and ACME verbs, a parallel implementation
> that the go-xkms re-export replaces ([SPEC](../SPEC.md) rows
> `certificate-authority` and `acme`). Do not build new clients on them.

In the tables:

- **REST and QUIC** share one column: QUIC is the REST API over HTTP/3.
- **gRPC and Unix** share one column: the Unix socket carries gRPC.
- `MISSING` means that the transport does not serve the capability.
- The permission is in brackets where the transports differ.

## Certificates

SDK: `Security().Certificate()`; `Chain`, `CrossSign` and
`IssueDeviceIdentity` are on `Security().CertificateExt()`. REST paths start
with `/api/v1/certificate`. gRPC service: `CertificateService`. MCP tools start
with `quicbaas_certificate_`.

| Capability (SDK and embedded) | REST and QUIC | gRPC and Unix | MCP | Permission |
|---|---|---|---|---|
| `IssueCertificate` | `POST /issue` | `IssueCertificate` | `issue` | `certs:generate` |
| `SignCSR` | `POST /sign-csr` | `SignCSR` | `sign_csr` | `certs:generate` |
| `Chain` | `POST /chain` | `Chain` | `chain` | `certs:generate` |
| `IssueDeviceIdentity` | `POST /device-identity` | `IssueDeviceIdentity` | `issue_device_identity` | `certs:generate` |
| `CrossSign` | `POST /cross-sign` | `CrossSign` | `cross_sign` | `ca:create` |
| `RevokeCertificate` | `POST /revoke` [`certs:generate`] | `RevokeCertificate` [`certs:revoke`] | `revoke` [`certs:revoke`] | differs |
| `VerifyCertificate` | `POST /verify` [`certs:generate`] | `VerifyCertificate` [`certs:read`] | `verify` [`certs:read`] | differs |
| `GetTLSConfig` | `POST /tls-config` [`certs:generate`] | `GetTLSConfig` [`certs:read`] | `get_tls_config` [`certs:read`] | differs |
| `GetCACertificate` | `GET /ca` | `GetCACertificate` | `get_ca` | `certs:read` |
| `GetCABundle` | `GET /ca/bundle` | `MISSING` | `MISSING` | `certs:read` |
| `CAInfo` | `GET /ca/info` | `MISSING` | `MISSING` | `certs:read` |
| `ListCertificates` | `GET /ca/list` | `MISSING` | `MISSING` | `certs:read` |
| `GenerateCRL` | `POST /api/v1/xkms/ca/crl` | `MISSING` | `MISSING` | `certs:revoke` |
| `IsInitialized` | `GET /ca` | `MISSING` | `MISSING` | `certs:read` |
| `IsRevoked` | `MISSING` | `MISSING` | `MISSING` | embedded only |

For a CRL or a revocation check over the network, use the go-xkms routes
`POST /api/v1/xkms/ca/crl` and `GET /api/v1/xkms/ca/revoked/{serial}`.

`IssueCertificate` returns the certificate and its private key. The server does
not keep the key. It uses the common name, the organization, the DNS and IP
names, the validity, the usage and the key algorithm of the request; the key
size and the other subject fields have no effect. A tenant lists and revokes only the certificates that were
issued for it.

`GetTLSConfig` returns a TLS 1.3 configuration only, so neither the request nor
the response names a version. A request that names `min_version` is refused:
400 on REST, `InvalidArgument` on gRPC, an unknown-argument error on MCP.

## ACME

### ACME protocol (RFC 8555)

When a CA and the REST listener are configured, the node serves go-xkms's
RFC 8555 handlers under `/acme/*` on the REST listener (HTTPS and HTTP/3):
`directory`, `new-nonce`, `new-account`, `account/{id}`, `new-order`,
`order/{id}`, `order/{id}/finalize`, `orders/{id}`, `authz/{id}`,
`challenge/{id}`, `cert/{id}`, `revoke-cert`, `key-change` and `ca-bundle`.
Requests are authenticated by the ACME account key, not by a QuicBaaS
permission. The routes answer 503 when ACME is not configured. RFC 8555 is an
HTTP protocol, so gRPC, MCP and the Unix socket do not carry it.

### ACME control verbs

SDK: `Security().ACME()`; `Server()` for the first two, `Client()` for the
rest. Permission: `acme:write`.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded |
|---|---|---|---|---|
| Enable a challenge type | `POST /api/v1/acme/register-challenge` | `MISSING` | `MISSING` | `RegisterChallenge` |
| Issue from a CSR | `POST /api/v1/acme/issue` | `MISSING` | `MISSING` | `Issue` |
| Create an order | `POST /api/v1/acme/new-order` | `MISSING` | `MISSING` | `NewOrder` |
| Finalize an order | `POST /api/v1/acme/finalize` | `MISSING` | `MISSING` | `FinalizeOrder` |
| Renew | `POST /api/v1/acme/renew` | `MISSING` | `MISSING` | `Renew` |

A client on gRPC, QUIC, MCP or the Unix socket opens a separate REST connection
to the same address for these verbs.

The server starts with `http-01` enabled. `register-challenge` also enables
`dns-01`, `endorse-01` or `enroll-01`, until the server restarts. `renew`
always fails: a new CSR is needed, so create and finalize a new order instead.

`http-01` and `enroll-01` validation refuses reserved and private addresses
unless `server.acme.allow_private_challenge_targets` is `true` (default
`false`).

## Trust

SDK: `Security().Trust()`. REST paths start with `/api/v1/trust`. gRPC service:
`TrustService`.

| Capability | REST and QUIC | gRPC and Unix | MCP tool | Embedded |
|---|---|---|---|---|
| Read the cross-signed roots | `GET /cross-signed-roots` [`trust:read`] | `CrossSignedRootPool` [`certs:read`] | `quicbaas_trust_cross_signed_root_pool` [`certs:read`] | `CrossSignedRootPool`, `CrossSignedRoots` |
| Import CAs named by AIA | `POST /auto-import-aia` [`trust:write`] | `AutoImportAIA` [`trust:write`] | `quicbaas_trust_auto_import_aia` [`certs:generate`] | `AutoImportAIA` |
| Publish DANE records | `POST /publish-dane` [`trust:write`] | `PublishDANE` [`trust:write`] | `quicbaas_trust_publish_dane` [`certs:generate`] | `PublishDANE` |

- An MCP client calls the three tools directly. The SDK and the CLI do not read
  the roots or import a chain over their MCP transport: they do not use the
  tools' argument and result formats.
- `PublishDANE` needs a DANE publisher, which the embedding application
  registers. Without one it returns `ErrTrustNoDANEPublisher`.

## go-xkms ACME for Go clients — `sdk/go/xkms/acme`

Every name in `sdk/go/xkms/acme` and its sub-packages is an alias of the
go-xkms name. Behaviour, routes and permissions are go-xkms's:
[ACME Issuance — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/acme-issuance/api.md).

| Package | What it re-exports |
|---|---|
| `sdk/go/xkms/acme` | The RFC 8555 model, the client and its options, the problem types, external account binding, the CAA validator, the pre-issuance and order-finalize hook registries, the challenge verifiers and the ACME admin clients |
| `sdk/go/xkms/acme/client` | The RFC 8555 client, renewal information (RFC 9773) and the cross-signing client |
| `sdk/go/xkms/acme/deviceattest01` | The device-attest-01 verifier and the device-side setup |
| `sdk/go/xkms/acme/dns01`, `sdk/go/xkms/acme/http01` | The DNS-01 solver and the client-side HTTP-01 responder |
| `sdk/go/xkms/acme/transport` | The client transport types, address and TLS helpers |
| `sdk/go/xkms/acme/workflow` | The register, request-certificate and revoke workflow |

`TransportType` selects the client's transport: `TransportREST`,
`TransportGRPC`, `TransportQUIC`, `TransportMCP`, `TransportUnix` or
`TransportEmbedded`. `WithEmbedded` gives the embedded transport its in-process
service. The transports must be served by a go-xkms ACME service. A QuicBaaS
node serves only the `/acme/*` routes above, not go-xkms's ACME admin server.

## Certificate profiles

Profiles, including `ipsec-vtep` and `x509-svid`, are go-xkms's.
`sdk/go/xkms/ca` re-exports their `ProfileName*` constants. See
[Certificate types](https://github.com/automate-the-things/go-xkms/blob/main/docs/ca/certificate-types.md).

### Service-kind SPIFFE identities

When a SPIFFE trust domain is configured, `POST /api/v1/xkms/ca/issue`,
`POST /api/v1/xkms/ca/sign` and the MCP tools `xkms.ca.issueCert` and
`xkms.ca.signCSR` refuse a tenant's request whose profile would stamp a
service-kind (`svc`) SPIFFE ID, such as `server`, with 403 (MCP: forbidden).
Client certificates still issue.
