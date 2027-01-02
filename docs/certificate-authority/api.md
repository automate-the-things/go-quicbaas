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
| `Chain` | `POST /chain` | `Chain` | `chain` | `trust:write` |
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
| Read the cross-signed roots | `GET /cross-signed-roots` | `CrossSignedRootPool` | `quicbaas_trust_cross_signed_root_pool` | `CrossSignedRootPool`, `CrossSignedRoots` |
| Import CAs named by AIA | `POST /auto-import-aia` | `AutoImportAIA` | `quicbaas_trust_auto_import_aia` | `AutoImportAIA` |
| Publish DANE records | `POST /publish-dane` | `PublishDANE` | `quicbaas_trust_publish_dane` | `PublishDANE` |

The SDK methods and the permission, which is the same on REST, QUIC, gRPC, the
Unix socket and MCP:

| SDK method | Permission |
|---|---|
| `AutoImportAIA` | `trust:write` |
| `CrossSignedRootPool` | `certs:read` |
| `PublishDANE` | `trust:write` |

- The SDK has a dedicated trust handler for REST, gRPC and MCP, and an embedded
  route for each of the three methods. QUIC uses the REST handler, and the Unix
  socket the gRPC handler.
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

Issuing and CSR signing need only `certs:generate`, which is no grant to mint a
workload identity. When a SPIFFE trust domain is configured, a request whose
profile would stamp a service-kind (`svc`) SPIFFE ID, such as `server` or an
empty profile, is refused before the CA is called. User-kind (`client`) leaves
still issue. Service identities are issued by the service plane's grant path
(go-quicbaas#3108). The refusal is the same on every path:

| Path | Refusal |
|---|---|
| REST and QUIC `POST /api/v1/xkms/ca/issue`, `/sign` | 403 |
| MCP `xkms.ca.issueCert`, `xkms.ca.signCSR` | forbidden |
| gRPC and Unix `TrustedCAService` `IssueCertificate`, `SignCSR` | `PermissionDenied` |
| gRPC `xkms.v1.KeystoreService` issuance, for a tenant caller | refused |
| Embedded `Security().TrustedCA()` | forbidden |

The `profile` argument of `xkms.ca.issueCert` is optional. Without a SPIFFE
trust domain an empty profile gets the CA's default.

### Naming a tenant

A request that names a tenant other than the caller's is refused, a revocation
included, and the CA is not called: `PermissionDenied` on gRPC, not found on
MCP.

## TPM identities

- **EK and AK certificates are unavailable** through `TCGCAService`
  (`/api/v1/xkms/ca/tcg/ek` and `/ak`, `xkms.ca.tcg.issueEKCert` and
  `issueAKCert`, `TrustedCAService`, embedded) and `KeystoreService`. The
  request carries only a public key, which is no evidence that a TPM holds it,
  so it is refused as unimplemented for every caller. Issuance with evidence is
  SPEC row `device-identity-evidence`.
- **Device enrollment and TCG-CSR signing** are available to the system tenant.
- **Refusals on REST and QUIC** (`/api/v1/xkms/ca/tcg/ek`, `/ak`, `/sign-csr`
  and `/enroll`) carry their text and their own status: an EK or AK request
  with a public key in the system tenant is `501 Not Implemented`; a request
  by a tenant other than the system tenant, for itself, is `403 Forbidden`.
  A request naming a tenant the caller may not act for, or made with no
  tenant bound, is `404 Not Found`, as on the other CA routes. A body that
  cannot be decoded, or that lacks the common name, the key or the CSR, is
  `400 Bad Request`, and a body over the configured limit is
  `413 Payload Too Large`. The CA is not called for any of them.
- **`TrustedCAService/IssueDeviceIdentity`** (gRPC, `certs:generate`) issues an
  `idevid` certificate for the system tenant and returns the IAK certificate
  with it. An `ek` or `ak` request is refused as unimplemented.
- **The certificate service's `IssueDeviceIdentity`** (the SDK's
  `Security().CertificateExt().IssueDeviceIdentity` on REST, MCP, Unix, QUIC
  and embedded) issues an `idevid` certificate for the system tenant. EK and
  AK issuance is unavailable there until the evidence flow of SPEC row
  `device-identity-evidence` exists: an `ek` or `ak` request is refused as
  unimplemented in the service layer, the system tenant included, with the
  error the routes above use, and the CA is not called. A caller outside the
  system tenant is refused with the tenant error.
- **`qualifying_data` is refused.** No certificate is bound to it, so an
  `idevid` request of the system tenant that carries a non-empty value gets an
  invalid-argument error naming the field, on gRPC, REST, MCP, Unix, QUIC and
  embedded, and the CA is not called.
- **SDK routing of an `idevid` request.** Over gRPC on TCP the SDK calls
  `TrustedCAService/IssueDeviceIdentity`. Over a Unix or abstract Unix socket
  it calls the certificate service's `IssueDeviceIdentity`, which every node
  serves. The route follows the address type; an error is returned as it is,
  with no retry on the other route.
- **Every EK and AK refusal is audited once.** On every route above (REST and
  QUIC, gRPC `TCGCAService` and `TrustedCAService`, MCP, the certificate
  service) a refused EK or AK request, for missing evidence or for a tenant
  other than the system tenant, writes one audit event
  (`certificate.device_identity.refused`, outcome `denied`) naming the
  principal, the device and the requested type.
- **EK trust anchors.** `ca.tcg.trust_anchor_paths` lists PEM files of TPM
  manufacturer roots. The node's CA takes them at start, standalone and in a
  cluster. With none configured, EK verification refuses every certificate.

## Retries

The SDK never retries a call that mints a certificate over gRPC or MCP: a lost
reply does not show that nothing was issued. An `IsRevoked` reply that carries
no `revoked` field is an error, never "not revoked".
