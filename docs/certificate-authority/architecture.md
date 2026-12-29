# Certificate Authority — Architecture

> **Status: NORMATIVE** · Last verified: 2026-10-14
> How QuicBaaS reaches the go-xkms CA, ACME and trust services. Feature folder:
> `docs/certificate-authority/`.

## Owner

The CA (`TrustedCA`, `CAService`, `TCGCAService`), the ACME server and client
(RFC 8555, ARI, cross-sign, TPM enrollment), DANE, cross-signed roots and AIA
import all belong to go-xkms. Their design is documented there:

- [Certificate Authority — Architecture](../../../go-xkms/docs/certificate-authority/architecture.md)
- [ACME Issuance — Architecture](../../../go-xkms/docs/acme-issuance/architecture.md)
- [Trust Bootstrap — Architecture](../../../go-xkms/docs/trust-bootstrap/architecture.md)
  and [DANE](../../../go-xkms/docs/ca/dane.md)

QuicBaaS implements none of it. It re-exports these services through `sdk/go`
on every transport, for go-trusted-platform ([SPEC](../SPEC.md) rows
`certificate-authority` and `acme`).

## What lives in this repository

| Surface | SDK accessor | Route family | CLI group |
|---|---|---|---|
| Certificate | `Security().Certificate()` | `/api/v1/certificate` | `ca` |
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

Issuance (Certificate, ACME) and acceptance (Trust) stay separate surfaces: a
deployment can issue for its own nodes while accepting a different set of
anchors for outbound connections.

**Being removed.** `Security().Certificate()` and `Security().ACME()` are
served today by QuicBaaS's own certificate service, its CA adapters and its own
`/api/v1/certificate` and `/api/v1/acme/*` verbs. That is a parallel
implementation, removed on the owner's word (SPEC rows `certificate-authority`
and `acme`). The replacement re-exports the go-xkms `CAService`,
`TCGCAService` and ACME service under go-xkms's own names and types.

## Component boundaries

- **go-xkms** — the CA, ACME, the signing keys and every hardware or cloud
  backend they can live in. Consumed through `go-xkms/sdk/go` via the
  composition seam ([`../composition/`](../composition/architecture.md)).
- **This repository** — the `Security()` accessors, the route families and the
  CLI groups above, and the one requester-key generator
  ([key-custody.md](key-custody.md)).
- **The barrier** — the CA signing key rests under it, so a sealed server
  cannot issue ([`../barrier/`](../barrier/architecture.md)).
- **Trust bootstrap** — a node with no anchor at all goes through
  [`../bootstrap/`](../bootstrap/architecture.md) first.

## Trust boundaries

- **`certs:read` and `certs:generate` are separate.** A service that needs the
  CA bundle to verify peers does not need the ability to mint identities.
- **Writing trust state takes `trust:write`, not `certs:generate`.** The
  certificate `Chain` walk imports the issuers it fetches over AIA, so it is
  gated like AIA auto-import and DANE publish: `trust:write` on gRPC, REST
  (`POST /api/v1/certificate/chain`) and MCP (`quicbaas_certificate_chain`,
  `quicbaas_trust_auto_import_aia`, `quicbaas_trust_publish_dane`) (#2070).
- **Issuance fails closed when the barrier is sealed.** It does not fall back
  to a software key and does not queue.

## Known defect: three methods do not reach the server over REST

`GenerateCRL`, `IsInitialized` and `IsRevoked` are not in
`mapCertificateMethod`'s route table, so the REST transport falls to its
default branch and issues `POST /api/v1/certificate/generatecrl`,
`.../isinitialized` and `.../isrevoked`, none of which the server registers.
They work over gRPC, Unix, MCP and embedded, and fail over REST and QUIC. The
defect is in the certificate service being removed; see [api.md](api.md).
