# #3433 first-party module bump: open questions

Each question below came up while moving the tree to the pinned go-qrdb and
go-xkms. Where a choice was needed to keep going, the option that adds no
public name and changes no behaviour was taken; it is marked **provisional**
and stays until the question is decided.

## 1. Fleet node certificates no longer carry the `agents` OU

The pinned go-xkms CA stamps the tenant as a leaf's only subject OU,
replacing the OU of the request. The fleet node certificate issuer
(`pkg/service/fleet_cert_issuer.go`) still asks for `OU=agents`, and the
control plane's fleet enrol and heartbeat-recover handlers
(`pkg/api/rest/handlers_fleet_enroll.go` `extractFleetNodePeerCertificate`,
`pkg/api/rest/handlers_fleet_heartbeat_recover.go`) still refuse a peer
certificate without it. A certificate the real CA issues today therefore
cannot enrol. go-qrdb at the same time requires the first OU to name the
tenant (`TenantFromClientCert`).

Options:

- (a) The handlers stop requiring the `agents` OU and rely on the fleet node
  certificate check (clientAuth and serverAuth, the CN as a verified name) and
  go-qrdb's tenant rule.
- (b) The handlers require another mark the CA does keep, for example the
  `svc` SPIFFE kind the issuer requests.
- (c) Keep the handlers as they are (fleet enrolment refused with the pinned
  CA).

**Provisional: (c).** No handler changed. The REST unit tests model a
certificate that carries both OUs as separate RDNs, tenant first, which the
handlers accept. The issuer's real-CA tests now expect the tenant OU and the
`spiffe://<tenant>/svc/<name>` form the CA issues.

## 2. go-xkms's attestation admin routes on a composed node

The pinned go-xkms module registers an attestation admin table under
`/api/v1/attestation/` (collection-level endorsements, reference values by
entry, signing keys, appraise). Two of its routes collide with quicbaas's
(`GET /api/v1/attestation/endorsements`, `GET /api/v1/attestation/reference-values`),
and the registrar panics on the duplicates at startup.

Options:

- (a) Exclude the whole `/api/v1/attestation/` subtree from the co-hosted
  xkms module, as the backups subtree was excluded before.
- (b) Exclude only the two colliding patterns, leaving xkms's other
  attestation routes mounted beside quicbaas's.
- (c) Retire quicbaas's attestation routes in favour of go-xkms's.

**Provisional: (a)** (`pkg/apimodule/route_precedence.go`
`XKMSRouteExclusions`). The composed node serves the attestation surface it
served before the bump, and no client lists through one module and writes
through the other.
