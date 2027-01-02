# Certificate Authority — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How QuicBaaS reaches the go-xkms CA, ACME and trust services, and who creates
> a private key. Feature folder: `docs/certificate-authority/`.

## Owner

The CA, the ACME server and client, DANE, cross-signed roots and AIA import
belong to go-xkms. Their design is documented there:

- [Certificate Authority — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/certificate-authority/architecture.md)
- [ACME Issuance — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/acme-issuance/architecture.md)
- [Trust Bootstrap — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/architecture.md)
  and [DANE](https://github.com/automate-the-things/go-xkms/blob/main/docs/ca/dane.md)

## What lives in this repository

| Surface | SDK accessor | Route family | CLI group |
|---|---|---|---|
| Certificate | `Security().Certificate()`, `Security().CertificateExt()` | `/api/v1/certificate` | `ca` |
| ACME | `Security().ACME()` | `/api/v1/acme` | `acme` |
| Trust | `Security().Trust()` | `/api/v1/trust` | `trust` |
| go-xkms CA (`CAService`) | `Security().TrustedCA()` | `/api/v1/xkms/ca` | — |

`Security().TrustedCA()` is the go-xkms `CAService` under go-xkms's own names
and types (#1330). It is served on REST (`/api/v1/xkms/ca/*`), MCP
(`xkms.ca.*`), the embedded transport, and gRPC on the Unix socket
(`quicbaas.trustedca.v1.TrustedCAService`). One go-xkms CA adapter backs all of
them. The node's TCP gRPC listener carries the same CA verbs on go-xkms's
canonical `xkms.v1.KeystoreService`. There, issuance is bound to the caller's
tenant and stamped with the configured SPIFFE trust domain, and TCG
certificates are issued for the system tenant only, as on every other
transport. Every gRPC, Unix and embedded path refuses service-kind identities
and bare-key EK and AK requests as REST and MCP do
([api.md](api.md#service-kind-spiffe-identities)). When the node adopts another
CA, an adapter already handed out serves the adopted one. QUIC carries it as REST over HTTP/3: the
SDK QUIC transport is the REST client, and the node's unified REST/HTTP3
listener serves the same `/api/v1/xkms/ca/*` routes.

Issuance (Certificate, ACME) and acceptance (Trust) are separate surfaces: a
deployment can issue for its own nodes and accept a different set of anchors
for outbound connections.

**To be removed.** The Certificate and ACME surfaces run on QuicBaaS's own
certificate service and its own verbs. That is a parallel implementation, and
the re-export of the go-xkms services replaces it ([SPEC](../SPEC.md) rows
`certificate-authority` and `acme`).

## Component boundaries

- **go-xkms** holds the CA, ACME, the signing keys and every backend the keys
  can live in. It is reached through `go-xkms/sdk/go` and the
  [composition seam](../composition/architecture.md).
- **This repository** holds the `Security()` accessors, the route families, the
  CLI groups and the one
  [requester-key generator](#key-custody--who-creates-a-private-key-and-where).
- **Trust bootstrap**: a node with no trust anchor starts with
  [`../bootstrap/`](../bootstrap/architecture.md).

## Trust boundaries

- **`certs:read` and `certs:generate` are separate.** A service that reads the
  CA bundle to verify its peers cannot mint identities.
- **Writing trust state takes `trust:write`, not `certs:generate`.** The
  certificate `Chain` walk imports the issuers it fetches over AIA, so it is
  gated like AIA auto-import and DANE publish: `trust:write` on gRPC, REST
  (`POST /api/v1/certificate/chain`) and MCP (`quicbaas_certificate_chain`,
  `quicbaas_trust_auto_import_aia`, `quicbaas_trust_publish_dane`) (#2070).
- **A sealed server does not issue.** The certificate routes are not among
  those a sealed server answers ([`../barrier/`](../barrier/architecture.md)).
- **A tenant sees its own certificates only.** The CA records the caller's
  tenant at issuance; list and revoke are bound to it.
- **Certificate login fails closed.** The server checks revocation against its
  CA and refuses the login when it cannot.

## Transports

The transports do not serve the same set of certificate methods.
`GenerateCRL`, `IsInitialized`, `CAInfo`, `GetCABundle` and `ListCertificates`
work over REST, QUIC and embedded. `IsRevoked` works in embedded mode only,
because the server does not register the REST route that the SDK calls. gRPC, the
Unix socket and MCP serve none of these six. The matrix is in
[api.md](api.md#certificates).

## Key Custody — who creates a private key, and where

This is the ownership rule for asymmetric keys. The build enforces it with
`make check-local-keygen` (#910).

### The rule

go-xkms owns keys and certificates for the whole stack. QuicBaaS **composes**
it and creates no asymmetric key of its own. The one exception is a credential
that the requester will hold, and one file creates it.

| What is needed | Who creates the key | Where it lives | Reached through |
|---|---|---|---|
| Platform key material (CA keys, server TLS, seal and DEK keys) | go-xkms keystore | The configured backend: software, TPM 2.0 or PKCS#11 | `Security().KMS()`, `TrustedCA` |
| A signature over a keystore-resident key | go-xkms | The key never leaves the backend | `xkmssdk.NewXKMSSigner`, `Security().Crypto()` |
| A certificate | go-xkms CA | — | `TrustedCA.SignCSR` |
| A credential the **requester** will hold | `pkg/xkms.GenerateRequesterKey` | The requester's custody; the CA sees only the CSR | `Security().Certificate().IssueCertificate`, `/api/v1/xkms/ca/sign` |

### Why the last row exists

go-xkms does not hand back a private key, on any backend
([Key Management — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/architecture.md)).
`TrustedCA.IssueCertificate` therefore always returns
`IssuedCertificate.PrivateKeyPEM` as `nil`.

A credential whose private key belongs to somebody else is created at the point
of custody and certified through a CSR. Examples are the platform
administrator's certificate, a fleet node's mTLS identity and the key pair of a
`ca issue` caller. If the platform keystore created it, the platform would hold
a copy of a credential it must not have, and the requester would hold a
certificate they cannot use.

### The one generator

`pkg/xkms/keygen.go` is the only place that creates a requester credential.
Every issuer uses the same three steps: generate, CSR, sign. No such issuer
calls a CA's `IssueCertificate`, because on that route the key stays in the
keystore.

```go
signer, keyAlgorithm, err := xkms.GenerateRequesterKey("ecdsa-p256")
```

It accepts `ecdsa-p256` (the default for an empty name), `ecdsa-p384`,
`rsa-2048`, `rsa-3072`, `rsa-4096` and `ed25519`, in any letter case, and the
short aliases such as `p256`, `ecdsa` and `rsa`. It returns a `crypto.Signer`
and the `x509.PublicKeyAlgorithm`. Any other name gives
`*api.UnsupportedKeyAlgorithmError`, which matches
`xkms.ErrUnsupportedKeyAlgorithm`. The rest is go-xkms:
`xkmssdk.CreateCSRWithKey` builds the CSR, `TrustedCA.SignCSR` signs it and
`xkmssdk.EncodePrivateKeyPEM` encodes the key for delivery.

#### About the entropy source

The generator passes the go-xkms random source (`xkms.Reader()`). Go ignores
the reader for ECDSA and RSA and uses its own FIPS 140-3 random generator. Only
Ed25519 reads from the source it is given, and in FIPS 140 mode that is
`crypto/rand.Reader`. The value of the single generator is not the entropy: it
is one audited site and a build gate that keeps it so.

### The build gate

```
make check-local-keygen
```

`scripts/localkeygen` parses `pkg/`, `cmd/`, `internal/`, `sdk/` and `test/`
and fails on any `ecdsa.GenerateKey`, `rsa.GenerateKey`, `ed25519.GenerateKey`,
`x509.CreateCertificate` or `x509.CreateCertificateRequest` in non-test code.
It is a prerequisite of `make test`, `test-minimal`, `test-standard`,
`test-lean` and `test-desktop`.

The check reads syntax only, so it needs no build tags and runs on a tree that
does not compile. Test files are out of scope; `-include-tests` reports them
for an audit.

A site that has no alternative waives itself in place, with a reason:

```go
// local-keygen-ok: <why nothing else can work here>
```

An empty reason is not a waiver, and a waiver covers its own vicinity, not the
whole function.

#### Current waivers

| Site | Reason |
|---|---|
| `pkg/xkms/keygen.go` | The generator itself. |
| `pkg/signal/service.go` | Signal-protocol identity and signed-prekey material, not PKI. No CA certifies it and no TLS handshake presents it. |
| `pkg/service/attestationtest/fixtures.go` | Test fixtures that stand in for external parties, such as a TPM vendor. |

### Where each requester credential comes from

| Credential | Path | Key created by | Signed by |
|---|---|---|---|
| Platform admin (`<data-dir>/admin/`) | First boot, no CSR configured | go-xkms `CAAdapter.GenerateAdminCert` | go-xkms CA |
| Platform admin, operator's CSR | First boot with `auth.bootstrap_admin_csr_path` | The operator, off-host | go-xkms CA |
| Platform admin, presented certificate | First boot, certificate adopted after validation | Nothing is created | Already issued elsewhere |
| Fleet node daemon and per-session agent identity | `service.XKMSFleetNodeCertIssuer` | `xkms.GenerateRequesterKey` | Embedded go-xkms CA |
| Agent identity over an SDK transport | `service.SDKFleetNodeCertIssuer` | `xkms.GenerateRequesterKey` | Remote go-xkms CA |
| `quicbaas fleet deploy` | `sdkFleetNodeCertIssuer` in `cmd/quicbaas` | `xkms.GenerateRequesterKey`, on the operator's host | Remote CA, `/api/v1/xkms/ca/sign` |
| Control plane's client certificate for the node link | `nodeLinkClientCredential` in `pkg/server`, kept in memory | `xkms.GenerateRequesterKey` | Embedded go-xkms CA |
| Service-plane identity and TLS certificate grants | `pkg/serviceplane/grants`, stored in the secret store | `xkms.GenerateRequesterKey` | The CA given to the grant; a TLS certificate through its ACME order flow |
| `quicbaas ca issue` | `caServiceAdapter.IssueCertificate` (to be removed, SPEC row `certificate-authority`) | `xkms.GenerateRequesterKey`, on the server | Embedded go-xkms CA |
| `/api/v1/xkms/ca/issue` | go-xkms keystore | go-xkms, not exportable | go-xkms CA. **Returns no private key**: use `/api/v1/xkms/ca/sign`. |

The three fleet issuers hold the encoded key in locked memory
(`secure.Buffer`) that is zeroed when it is destroyed. The admin bundle is
written with mode `0600` in a directory with mode `0700`.
