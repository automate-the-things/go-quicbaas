# #3433 module bump: open questions

Each entry names the decision the bump needed that the brief did not
settle, the options, and the option taken. Every option taken is
**provisional**: it adds no public name and keeps the behaviour the code had,
as far as the pinned versions allow.

## 1. Tenant barrier quorum rounds on the node's tenant router

go-qrdb's `TenantServicer` gained `TenantBarrierQuorumBegin`,
`TenantBarrierQuorumSubmit`, `TenantBarrierRekeyStart` and
`TenantBarrierOfficerRevoke`. The router sends every tenant unseal through
the hooked per-tenant barrier facade, which has no quorum round.

- (a) Forward them to the node's servicer: a quorum unseal would bypass the
  facade's tenant binding and unseal observers.
- (b) Refuse them with go-qrdb's not-implemented error. **Taken
  (provisional).**
- (c) Add quorum rounds to the facade.

## 2. Cluster trust domain

go-qrdb's auth config dropped `SPIFFETrustDomain`; `ClusterTrustDomain` now
carries the mTLS pin (a certificate naming no tenant is under it) as well as
the cluster-peer node identities.

- (a) Set it from `iam.spiffe_trust_domain` when that is set. **Taken
  (provisional)**: it keeps the pin the node had.
- (b) Set it from `raft.raft_enrollment.trust_domain`, the domain the cluster
  node certificates are issued under.

## 3. Default volume pool

go-qrdb's `VolumePoolConfig` names one path and serves only a pool the
replicated catalog already holds. The node config keeps the default pool
with its one path; whether it must also be created in the catalog at first
boot is open.

## 4. Officer registration flags

`OfficerRegisterRequest` replaced the authenticator type and reference with
a designated factor and factor enrolments.

- (a) Map `--auth-factor` onto the designated factor and remove `--auth-ref`,
  which has no field. **Taken (provisional).**
- (b) Map `--auth-ref` into a factor enrolment's parameters (the parameter
  names are not documented upstream).

## 5. Existing SSH, host-key and key-version records

go-xkms keeps SSH keys, host-key pins and key-version records through DAO
stores now. Records written in the old layout stay where they are and are
not read by the new stores. go-xkms offers `MigrateLegacyStores` for the SSH
stores; it refuses a prefixed source, and the sealed SSH store is one.

- (a) Leave the old records in place (no data is deleted). **Taken
  (provisional).**
- (b) Migrate them at boot through an unprefixed view of the sealed store.

## 6. Recovery key count and Shamir master secret

`BarrierGenerateRecoveryKeysRequest` has no total and
`BarrierInitializeShamirRequest` no secret: the node generates the master
secret and seals one share per enrolled officer. The CLI's
`barrier recovery generate --total` and `barrier init-shamir --passphrase*`
flags are removed with them.

## 7. Fleet node certificates no longer carry the `agents` OU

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

## 8. go-xkms's attestation admin routes on a composed node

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

## 9. Local backups written by go-objstore

The pinned go-qrdb object store keeps a versioned on-disk layout
(a `qrdb-objstore-format` marker, encoded object names) and refuses a
non-empty local store that carries no marker: objects written by
go-objstore's local backend cannot be opened in place, and go-qrdb has no
migration. A backup directory written before the bump is therefore refused
when the backup manager opens it; nothing in it is changed.

- (a) Accept the refusal; an operator restores old backups with a build
  before the bump. **Taken (provisional)**:
  `pkg/backup/object_store_test.go`
  `TestQRDBObjectStore_RefusesObjectsWrittenByGoObjstore` pins that the
  refusal leaves the legacy objects untouched.
- (b) Add a one-time import from the go-objstore layout into a fresh store.
