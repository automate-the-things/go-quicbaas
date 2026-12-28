# Bootstrap — API

> **Status: NORMATIVE** · Last verified: 2026-12-23

## Ceremony

| Capability | REST | gRPC | QUIC | MCP | Unix socket | Embedded SDK | Permission |
|---|---|---|---|---|---|---|---|
| Status | `GET /api/v1/init/status` | `CeremonyStatus` | MISSING | `qrdb_ceremony_status` | gRPC over the socket | `Security().Ceremony()` | `ceremony:status` |
| List officers | `GET /api/v1/init/officers` | `CeremonyListOfficers` | MISSING | `quicbaas_ceremony_list_officers` | gRPC over the socket | `Security().Ceremony()` | `ceremony:status` |
| Initialize | `POST /api/v1/init/initialize` | `CeremonyInitialize` | MISSING | `qrdb_ceremony_initialize` | gRPC over the socket | `Security().Ceremony()` | `ceremony:initialize` |
| Claim a certificate | `POST /api/v1/init/claim-cert/begin`, `/complete` | `CeremonyClaimCertBegin`, `CeremonyClaimCertComplete` | MISSING | `qrdb_ceremony_claim_cert_begin`, `_complete` | gRPC over the socket | `Security().Ceremony()` | `ceremony:claim_cert` |
| Begin a share claim | `POST /api/v1/init/officer-share/begin` | `CeremonyBeginClaimShare` | MISSING | `qrdb_ceremony_begin_claim_share` | gRPC over the socket | `Security().Ceremony()` | `ceremony:claim_share_begin` |
| Complete a share claim | `POST /api/v1/init/officer-share/complete` | `CeremonyCompleteClaimShare` | MISSING | `qrdb_ceremony_complete_claim_share` | gRPC over the socket | `Security().Ceremony()` | `ceremony:claim_share_complete` |
| Sign a CSR | `POST /api/v1/init/sign-csr` | `CeremonySignCSR` | MISSING | `qrdb_ceremony_sign_csr` | gRPC over the socket | `Security().Ceremony()` | `ceremony:sign_csr` |
| Enroll an external officer | `POST /api/v1/init/enroll-external-officer` | `CeremonyEnrollExternalOfficer` | MISSING | `qrdb_ceremony_enroll_external_officer` | gRPC over the socket | `Security().Ceremony()` | `ceremony:enroll_custodian` |

The gRPC operations are on `quicbaas.ceremony.v1.Ceremony`. All except
`CeremonyListOfficers` are also on go-qrdb's `qrdb.v1.QRDBService`. go-qrdb's
REST paths under `/v1/ceremony/` serve the same operations; external enrolment is
at `/v1/init/enroll-external-officer`.

A claim has two calls because the officer signs a challenge in between. The
server returns a share once and then destroys its copy. Request and response
fields are in the [go-qrdb ceremony API](https://github.com/automate-the-things/go-qrdb/blob/main/docs/ceremony/api.md).

Officer registration is a barrier operation; see
[the barrier API](../barrier/api.md).

## Trust bootstrap

| Capability | REST | gRPC | QUIC | MCP | Unix socket | Embedded SDK | Permission |
|---|---|---|---|---|---|---|---|
| Try each method in order | `POST /api/v1/bootstrap/auto` | MISSING | MISSING | MISSING | MISSING | `Security().Trust().Bootstrap()` | `trust:write` |
| DANE | `POST /api/v1/bootstrap/dane` | MISSING | MISSING | MISSING | MISSING | `Security().Trust().Bootstrap()` | `trust:write` |
| Noise | `POST /api/v1/bootstrap/noise` | MISSING | MISSING | MISSING | MISSING | `Security().Trust().Bootstrap()` | `trust:write` |
| SPKI pin | `POST /api/v1/bootstrap/spki` | MISSING | MISSING | MISSING | MISSING | `Security().Trust().Bootstrap()` | `trust:write` |

The REST routes make the **daemon** fetch a CA bundle from `server_url` for the
caller. Each method has 10 seconds. The SDK call and `quicbaas bootstrap` fetch
from the caller's own machine instead.

| Request field | Used by | Meaning |
|---|---|---|
| `server_url` | all | Server to fetch from |
| `hostname`, `dns_server` | DANE | TLSA zone and resolver |
| `noise_addr` | Noise | Bootstrap `host:port` |
| `noise_static_key` | Noise | Curve25519 public key, hex, for Noise_NK |
| `noise_p256_static_key` | Noise | Uncompressed P-256 public point, 130 hex characters |
| `noise_suite` | Noise | `noise_nk` or `p256_aesgcm`; empty selects by policy |
| `spki_pin` | SPKI | SHA-256 pin of the server's public key |
| `store_type`, `algorithm` | — | Accepted; no effect |

The response has `method`, `bundle_pem`, `certificates`, `content_type` and
`metadata`. An unknown suite, or a missing or malformed Noise key, answers
`400`. A server without the trust service answers `503`.

## The sealed window

These operations answer while the barrier is sealed:

- health and `/status`;
- barrier status, initialize, unseal and the Shamir operations;
- recovery with recovery shares, and the root token;
- officer registration, officer claims and claim status;
- ceremony status, officer list, certificate claim and share claim;
- `/api/v1/bootstrap/` and `/api/v1/cluster/secret`.

Officer registration, certificate claim and share claim need no login only until
the ceremony is finished.

**Ceremony `initialize`, `sign-csr` and `enroll-external-officer` are not in the
window.** While the server is sealed they are refused on every transport (`503`
on REST). After unseal they need a caller with the permission in the table.

The sealed listeners bind to `server.sealed_bind_host`
(`QUICBAAS_SERVER_SEALED_BIND_HOST`), default `127.0.0.1`. Set a routable address
only when remote officers must reach the server before it is unsealed.

## See also

- [Barrier API](../barrier/api.md)
- [Certificate authority API](../certificate-authority/api.md)
- [go-xkms trust bootstrap API](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/api.md)
