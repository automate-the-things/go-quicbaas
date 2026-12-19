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
