# Certificate Authority — API

> **Status: NORMATIVE** · Last verified: 2026-12-13
> The capability on every transport, with permissions. Feature folder: `docs/certificate-authority/`.

The CA, ACME and trust APIs are go-xkms's and are documented there:
[Certificate Authority — API](../../../go-xkms/docs/certificate-authority/api.md),
[ACME Issuance — API](../../../go-xkms/docs/acme-issuance/api.md),
[Trust Bootstrap — API](../../../go-xkms/docs/trust-bootstrap/api.md). This
page records only how QuicBaaS's `sdk/go` reaches them on each transport.

> **Being removed.** `quicbaas.Certificate` (`/api/v1/certificate`) and
> `quicbaas.ACME` (`/api/v1/acme/*`) below are QuicBaaS's own certificate
> service and ACME handling, a parallel implementation removed on the owner's
> word ([SPEC](../SPEC.md) rows `certificate-authority` and `acme`). The
> matrix records the code as it stands until the go-xkms re-export replaces it.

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

### `quicbaas.Certificate` — SDK package `sdk/go/client/certificate`

Dedicated transport handlers: rest=yes, grpc=yes, mcp=yes; embedded routes registered: 15; MCP tools registered server-side: 6.

MCP tools: `quicbaas_certificate_get_ca`, `quicbaas_certificate_get_tls_config`, `quicbaas_certificate_issue`, `quicbaas_certificate_revoke`, `quicbaas_certificate_sign_csr`, `quicbaas_certificate_verify`

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `CAInfo` | `GET /api/v1/certificate/ca/info` | yes | yes | yes | yes | `certs:read` |
| `GenerateCRL` | `POST /api/v1/certificate/generatecrl` *(default branch)* | **no** | yes | yes | yes | — |
| `GetCABundle` | `GET /api/v1/certificate/ca/bundle` | yes | yes | yes | yes | `certs:read` |
| `GetCACertificate` | `GET /api/v1/certificate/ca` | yes | yes | yes | yes | `certs:read` |
| `GetTLSConfig` | `POST /api/v1/certificate/tls-config` | yes | yes | yes | yes | `certs:generate` |
| `IsInitialized` | `POST /api/v1/certificate/isinitialized` *(default branch)* | **no** | yes | yes | yes | — |
| `IsRevoked` | `POST /api/v1/certificate/isrevoked` *(default branch)* | **no** | yes | yes | yes | — |
| `IssueCertificate` | `POST /api/v1/certificate/issue` | yes | yes | yes | yes | `certs:generate` |
| `ListCertificates` | `GET /api/v1/certificate/ca/list` | yes | yes | yes | yes | `certs:read` |
| `RevokeCertificate` | `POST /api/v1/certificate/revoke` | yes | yes | yes | yes | `certs:generate` |
| `SignCSR` | `POST /api/v1/certificate/sign-csr` | yes | yes | yes | yes | `certs:generate` |
| `VerifyCertificate` | `POST /api/v1/certificate/verify` | yes | yes | yes | yes | `certs:generate` |

### `quicbaas.ACME` — SDK package `sdk/go/client/acme`

Dedicated transport handlers: rest=no, grpc=no, mcp=no; embedded routes registered: 5; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|

### `quicbaas.Trust` — SDK package `sdk/go/client/trust`

Dedicated transport handlers: rest=yes, grpc=yes, mcp=yes; embedded routes registered: 3; MCP tools registered server-side: 3.

MCP tools: `quicbaas_trust_auto_import_aia`, `quicbaas_trust_cross_signed_root_pool`, `quicbaas_trust_publish_dane`

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `AutoImportAIA` | `POST /api/v1/trust/auto-import-aia` | yes | yes | yes | yes | `trust:write` |
| `CrossSignedRootPool` | `GET /api/v1/trust/cross-signed-roots` | yes | yes | yes | yes | `certs:read` |
| `PublishDANE` | `POST /api/v1/trust/publish-dane` | yes | yes | yes | yes | `trust:write` |

### `quicbaas.Attestation` — SDK package `sdk/go/client/attestation`

The attestation service — statement and chain verification, the container
attestation seam, and the RFC 9334 Verifier (endorsements, signed reference
values, quote appraisal) — has its own feature folder:
[docs/attestation/api.md](../attestation/api.md). Dedicated transport handlers:
rest=yes, grpc=yes, mcp=yes; embedded routes registered: 11; MCP tools
registered server-side: 11.




## go-xkms ACME — SDK package `sdk/go/xkms/acme`

This is the replacement for `quicbaas.ACME` (SPEC row `acme`). Every name in
`sdk/go/xkms/acme` and its sub-packages is a Go alias of go-xkms's own
(`github.com/jeremyhahn/go-xkms/sdk/go/acme` and `pkg/acme/*`), so
go-trusted-platform reaches the go-xkms ACME service through `sdk/go` without
importing go-xkms. go-quicbaas adds no ACME code. Behaviour, routes and
permissions are go-xkms's:
[ACME Issuance — API](../../../go-xkms/docs/acme-issuance/api.md).

| Package | What it re-exports |
|---|---|
| `sdk/go/xkms/acme` | The RFC 8555 model (`Account`, `Order`, `Authorization`, `Challenge`, `Directory`, `Certificate`, statuses, revocation reasons), the client and its options, the problem types (`ErrBadNonce`, `ErrBadCSR`, …), EAB, the CAA validator, the pre-issuance and order-finalize hook registries and the permanent-identifier URI SAN hook, the DNS-01, HTTP-01, endorse-01 and enroll-01 verifiers and `ACMEAttestationVerifiers`, and the ACME admin clients |
| `sdk/go/xkms/acme/client` | The RFC 8555 client, ACME Renewal Information (ARI, RFC 9773) and the cross-signing client |
| `sdk/go/xkms/acme/deviceattest01` | The device-attest-01 verifier (`tpm` and `dice` formats) and the device-side setup (#1940 part 1) |
| `sdk/go/xkms/acme/dns01`, `http01` | The DNS-01 solver and the client-side HTTP-01 responder |
| `sdk/go/xkms/acme/transport` | The client transport types and address and TLS helpers |
| `sdk/go/xkms/acme/workflow` | The register, request-certificate and revoke workflow |

The client reaches a go-xkms ACME service on each of the six transports.
`TransportType` selects one of them: `TransportREST`, `TransportGRPC`,
`TransportQUIC`, `TransportMCP`, `TransportUnix` or `TransportEmbedded`.
`WithEmbedded` gives the embedded transport its in-process service. The other
client options (`WithTLSConfig`, `WithInsecure`, `WithKeepalive`, `WithRetry`,
`WithConnectionPool`, `WithLogger`, …) are re-exported unchanged.

The tests in `sdk/go/xkms/acme/*_reexport_test.go` assert that each alias is
go-xkms's own type or value.

Still open on the row:

- The node serves go-xkms's RFC 8555 handlers (`NewACMERestService`) at
  `/acme/*` on its REST listener (`pkg/server/acme.go`,
  `pkg/api/rest/routes_iam.go`). That is the only transport the ACME protocol
  has: go-xkms serves RFC 8555 over HTTP only and carries its ACME admin
  operations on the other transports. The node does not serve go-xkms's ACME
  admin server (`pkg/acme/api/server`). `Security().ACME()` still goes to
  `quicbaas.ACME` above. Switching it is part of the removal that needs the
  owner's word.
- go-xkms v0.49.1-alpha has no enrolment admission hook, endorsement-approval
  hook or post-issuance enrolment event, and its challenge verifier does not
  receive the POST payload (#1940 part 2). These wait on the go-xkms pin bump.

## Certificate profiles

Profiles, including `ipsec-vtep` and `x509-svid` and the name-constrained
subordinate CA they are issued under, are go-xkms's. `sdk/go/xkms/ca`
re-exports their `ProfileName*` constants unchanged. See
[Certificate Authority — API](../../../go-xkms/docs/certificate-authority/api.md)
and [Certificate types](../../../go-xkms/docs/ca/certificate-types.md).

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
