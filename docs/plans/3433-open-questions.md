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

### 7, evidence from the pinned source

How the lower layer now marks what a certificate names:

- Tenant: the subject's first OU, and only OU. Every go-xkms issuance path
  calls `StampTenant`, which replaces the request's OUs with the tenant
  (`github.com/jeremyhahn/go-xkms@v0.67.0-alpha/pkg/certsubject/subject.go:65`,
  replacement at `:71`; call sites `pkg/ca/ca.go:2234`, `pkg/ca/hybrid.go:151`,
  `pkg/ca/tcg.go:195`, `:275`, `:478`, `:511`). The CA then checks OU[0] is the
  tenant (`go-xkms@v0.67.0-alpha/pkg/ca/owner_ou.go:74`, `:81`); only the
  system CA, FIDO2 attestation and TCG LAK kinds are exempt (`owner_ou.go:42`).
- Principal kind: the SPIFFE URI SAN path, `spiffe://<tenant>/<kind>/<name>`,
  with kind `user` or `svc`
  (`go-xkms@v0.67.0-alpha/pkg/spiffe/spiffe.go:69`, `:72`). The CA builds it
  from `SPIFFEKind`, `user` by default, and the CN as the name
  (`go-xkms@v0.67.0-alpha/pkg/ca/ca.go:2026`-`2039`).
- go-qrdb reads the same two fields and nothing else:
  `TenantFromClientCert` requires OU[0] to equal the SPIFFE trust domain
  (`github.com/jeremyhahn/go-qrdb@v0.58.7-alpha/pkg/auth/mtls.go:276`,
  rule at `:286`-`:308`); kinds `user` and `svc`
  (`go-qrdb@v0.58.7-alpha/pkg/auth/spiffe/spiffe.go:102`, `:105`); issuers
  build the SAN with `TenantPrincipalURIs` (`pkg/auth/mtls.go:325`). A
  delegated service principal is matched on kind `svc` and the name
  (`go-qrdb@v0.58.7-alpha/pkg/auth/delegated.go:259`). A role is not in the
  certificate: the composing host looks the thumbprint up within the tenant
  (`pkg/auth/mtls.go:268`-`:272`).
- No certificate extension or OU marks a fleet node, an agent or any other
  role.

Every place in this repository that decides by an OU:

- `pkg/api/rest/handlers_fleet_enroll.go:445`-`446`: enrol requires an OU equal
  to `fleetRegistrarOU` (`agents`, `:109`).
- `pkg/api/rest/handlers_fleet_heartbeat_recover.go:216`-`217`: the same test
  on heartbeat recovery.
- OU[0] as the tenant, through go-qrdb's rule:
  `pkg/api/grpc/tenant_interceptor.go:27`, `pkg/apimodule/cert_login_tenant.go:160`,
  `sdk/go/services_security_cert_principal.go:48`.
- Requesting (not deciding) the `agents` OU, which the CA now replaces:
  `pkg/service/fleet_cert_issuer.go:209`, `:252`, `:476`,
  `pkg/server/embedded_fleet_node.go:226`, `pkg/server/mcp_preset_resolver.go:236`.
  The issuer already asks for kind `svc` (`pkg/service/fleet_cert_issuer.go:324`).

Options for the enrol and heartbeat-recover handlers:

- (a) Drop the OU test; accept a verified node certificate on its EKUs and
  go-qrdb's tenant rule. Changes: any tenant certificate with both EKUs could
  enrol a node; no public name changes.
- (b) Require the SPIFFE kind `svc` in place of the OU (the issuer already
  requests it, `fleet_cert_issuer.go:324`). Changes: a `user` certificate is
  refused as before an OU-less one was; a service certificate of the tenant
  that is not a fleet node could enrol; no public name changes.
- (c) Require kind `svc` and a fleet-node name form (for example a name
  prefix the issuer sets) or a lookup of the thumbprint in the fleet node
  registry. Changes: the issuer's name rule becomes a contract; a registry
  lookup adds a store read on enrol.
- (d) Keep the handlers (current, provisional): fleet enrolment and
  heartbeat recovery refuse every certificate the pinned CA issues. The
  tests that issue through the real CA path and expect acceptance fail and
  carry a `3433 open question 7` comment.

### 7, the issue-time path and where a node could be recorded

The remote node certificate is issued by the CLI, not by the control plane's
enrol handler:

1. `quicbaas fleet deploy` reaches `FleetDeployService`, which asks its
   certificate issuer (`pkg/service/fleet_deploy_service.go:551`); the CLI's
   issuer is `sdkFleetNodeCertIssuer.IssueFleetNodeCertificate`
   (`cmd/quicbaas/fleet_deploy_sdk_issuer.go:164`).
2. The CLI generates the node key locally and builds the CSR: CN, the `agents`
   OU, the node DNS names (`fleet_deploy_sdk_issuer.go:213`).
3. It POSTs `{csr_pem, profile: FleetNodeCertProfile, validity_days,
   tenant_id}` to `/api/v1/xkms/ca/sign` (`:225`-`:227`, request at `:297`).
4. The route needs `certs:issue`
   (`pkg/api/rest/routes_permissions_generated.go:655`) and is served by
   go-xkms's `CAHandlers.HandleSignCSR` (`pkg/api/rest/handlers_xkms.go:1425`)
   over this repository's adapter, `xkmsCAServicer.SignCSR`
   (`pkg/api/xkmsca/servicer.go:269`).
5. The adapter resolves the tenant against the caller's bound tenant
   (`:278`), applies the service-kind refusal option (`:282`), builds the sign
   options with the SPIFFE kind the profile maps to (`:285`,
   `SPIFFEKindForProfile`, `pkg/service/certificate_service.go:637`), and
   signs (`:287`).

What the server knows at `servicer.go:287`: the authenticated caller on the
request context (the principal the REST auth middleware put there, holder of
`certs:issue`); the tenant (`tenantctx.Target`, the caller's own or a refused
foreign one); the profile `FleetNodeCertProfile`, hence kind `svc`; the CSR,
so the requested CN and DNS names and the node's public key; the validity. It
does not know that a fleet node will use the certificate other than through
the profile name, which any `certs:issue` holder may send.

What exists for enrolment today: a node enrols on first contact with that
certificate (the `agents` OU test, `handlers_fleet_enroll.go:445`), or with the
legacy OAuth2 client credentials (`pkg/fleet/enrollment.go`, `/oauth2/token`
and `/oauth2/token-mtls`). There is no join token and no operator approval
step in the code.

Options for recording the node at issue time, and what an attacker holding a
tenant service certificate (kind `svc`, no `certs:issue`) can and cannot do
under each:

- (i) The server-side sign path writes the fleet registry record when the
  request carries `FleetNodeCertProfile` (in the adapter after `:287`, keyed
  by the issued certificate's thumbprint and tenant); enrol and heartbeat
  recovery then require a registry record for the presented thumbprint.
  Attacker: cannot enrol with their own certificate (no record for its
  thumbprint); cannot create a record without `certs:issue`. A caller that
  does hold `certs:issue` in the tenant can mint and record a node, as it can
  mint any certificate today.
- (ii) A separate pre-registration call by the operator (`RegisterFleetNode`,
  which the orchestrator SDK already has) before the node connects, matched
  on enrol by CN and tenant, or by thumbprint if the operator supplies it.
  Attacker: cannot enrol under a name nobody pre-registered; if matching is by
  CN only, a `svc` certificate whose CN equals a pre-registered node's name
  could enrol in its place, so the match has to include the thumbprint, which
  is only known after issue.
- (iii) First-contact enrolment authorized by something else the node holds:
  the code has nothing of the kind today (no join token, no approval step);
  adding one is a new route or config key this lane does not add. Attacker:
  depends on that secret; without it the attacker's certificate alone does
  not enrol.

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

## 10. Certificates the certificate service issues for the system tenant

`pkg/service/certificate_service.go` `prepareTenantContext` turns the system
tenant into an empty tenant id before it calls the CA. The pinned CA refuses
a request that names no tenant (`ErrTenantRequired`,
`go-xkms@v0.67.0-alpha/pkg/certsubject/subject.go:28`) and expects the system
tenant's own certificates to name the system tenant id. So
`CertificateService.IssueCertificate` (and the other CA calls through
`prepareTenantContext`) fail for a system-tenant caller.

Options:

- (a) Pass the system tenant id through to the CA for these calls. Changes:
  system-tenant certificates carry OU=system; every caller of
  `prepareTenantContext` is reviewed for what an empty id meant to it.
- (b) Keep the mapping (current): system-tenant issuance through this
  service is refused by the CA.

**Decided: (a), for the calls that name the tenant to the CA.** Every
caller of `prepareTenantContext` was read (lines at this commit):

- Changed, the CA issuance calls. They now read the tenant through
  `caRequestTenant` (`pkg/service/certificate_service.go:280`), which applies
  the same checks and keeps the system tenant's id where
  `prepareTenantContext` returns "":
  - `pkg/service/certificate_service.go:241` `IssueCertificate` and `:304`
    `SignCSR`: "" meant "no tenant on the CA request" (no issuing tenant
    recorded, no tenant SPIFFE SAN); the pinned CA refuses that. A
    system-tenant caller's request now names the system tenant, so the
    certificate is recorded for it and, with a trust domain, carries its
    SPIFFE SAN.
  - `pkg/service/certificate_extensions.go:397` `IssueDeviceIdentity`
    (system tenant only): same change; the device identity request names
    the system tenant.
- Unchanged, the empty id is not sent to the CA:
  - `pkg/service/certificate_service.go:339`, `:373`, `:443`, `:477`,
    `:532`, `:557`, `:580`, `:737` and `pkg/service/certificate_extensions.go:330`,
    `:360`: the result is discarded; the call only refuses a missing or
    invalid tenant.
  - `pkg/service/certificate_service.go:795` `ListCertificates`: "" means
    "no issuer filter", so a system caller lists every certificate. Passing
    the system id would hide every tenant's certificates from it.
  - `pkg/service/attestation_verifier.go:488` (record prefix: "" is the
    unscoped prefix the system tenant's records are stored under) and `:538`
    (check only).
  - `pkg/service/kms.go` (33 calls), `kms_authz.go:272`, `kms_helpers.go:53`,
    `:127`, `kms_options.go:133`, `:307`, `crypto.go:98`: "" is the unprefixed
    key namespace (`tenantScopedKeyID`, `enforceTenantAccess`).
  - `pkg/service/secrets.go` (11 calls), `secrets_tenant.go:127`,
    `parameter_store.go` (8 calls), `vector.go` (19 calls): "" is the
    unscoped path or collection the system tenant's records live under.
  - `pkg/service/objectstorage_admin.go` (9 calls): "" is the unprefixed
    bucket and policy namespace (`objectstorage_tenant.go` tests
    `tenantID == ""`).

  For these, "" is where the system tenant's existing data is stored;
  passing the system id would re-address that data, which this decision
  does not ask for. `prepareTenantContext` therefore keeps its mapping.

Tests: `pkg/service/certificate_spiffe_test.go`
(`TestSignCSR_SystemTenantNamedToCA`,
`TestIssueCertificate_SystemTenantNamedToCA`) and
`certificate_extensions_test.go` assert the system tenant reaches the CA. The
`pkg/server` CA adapter tests that sent no tenant send one; the no-tenant
cases (`TestCAServiceAdapter_SignCSRRecordsTenantWithoutTrustDomain`,
`TestCAServiceAdapter_SignCSRPEMRecordsCallerTenant`) assert the CA's
refusal; `xkms_ca_tenant_test.go` expects the system tenant recorded on a
system caller's certificate.

## 11. The WebAuthn login factor's credential form

The pinned go-xkms verifier binds a session login to the factor by the raw
credential id go-webauthn verified and by the factor's owner:
`go-xkms@v0.67.0-alpha/pkg/auth_factors/webauthn.go:146`-`153` compares
`credential.ID` (`pkg/webauthn/service.go:752`) with `factor.Credential` and
requires `factor.UserID` to be the owner. It also requires the challenge
nonce (`webauthn.go:154`). This repository writes the factor's credential as
the base64url string of the id (`pkg/iam/webauthn_factor_writethrough.go`
`webAuthnFactorCredential`), so a session login of an enrolled key is
refused with `challenge credential does not match persisted factor`
(`pkg/iam/webauthn_login_key_provenance_test.go`).

Options:

- (a) Write the raw credential id as the factor credential and migrate the
  factors already written. Changes the stored factor format.
- (b) Keep the base64url form (current): session WebAuthn login of an
  enrolled key is refused under the pinned go-xkms.

**Decided: (a), without a migration.** The factor's credential is the raw
credential id, the form go-xkms's verifier compares and go-xkms's own
persister stores (`go-xkms@v0.67.0-alpha` `cmd/xkmsd` `enrollmentToAuthFactor`
decodes the base64url `credential_id` to the raw id). There is no migration
and no dual read: a factor written in the earlier base64url form no longer
matches at login, revocation or the ownership check, and that key is enrolled
again.

Every reader and writer changed in the same commit:

- `pkg/iam/webauthn_factor_writethrough.go` `webAuthnFactorCredential`: the raw
  id. Enrollment (`enrollFactor`), the ownership check
  (`registrantHoldsFactor`) and revocation all derive it there.
- `pkg/server/admin_factor_persister.go` `adminFactorRecord`: decodes the
  enrollment's base64url `credential_id`; one that does not decode is refused
  before anything is stored.
- `sdk/go/services_security.go` `authFactorCredentialFor` (the SDK's
  `Factors().Add` and `Rotate`, and the SDK admin factor persister through
  them): decodes the base64url `credential_id`; refused if it does not.
- `cmd/quicbaas/canonical_auth_login.go` `proveCanonicalFIDO2`: the login
  lookup key is the raw id decoded from the assertion's `rawId`. The prover no
  longer sends `credential_id` in the method metadata: the verifier compares
  that value with the stored credential as a string, and the raw id cannot
  travel in a JSON string map. The verifier binds the factor by the
  credential go-webauthn verified, so nothing is lost.
- Tests: the WebAuthn write-through, module store, rename and provenance tests
  in `pkg/iam` (the provenance factor now names its owner, which the pinned
  verifier requires); the persister test in `pkg/server`; the CLI login tests;
  the SDK enrollment and lifecycle tests; and the FIDO2 integration login tests
  present the raw id. The `3433 open question 11` marks are removed.

### 7, a further option from the pinned source

go-xkms v0.67.0-alpha does carry a fleet agent marker after all: the private
extension tp-fleetAgent (`OIDFleetAgent`, 1.3.6.1.4.1.29377.101.25). The CA
stamps it only when the sign options ask for it (`SignOptions.FleetAgent`,
exported to this repository as `TrustedCASignOptions.FleetAgent`), refuses a
CSR or request that carries it itself (`ErrFleetAgentClaimRequested`,
`ErrFleetAgentClaimReserved`), and `VerifyFleetAgentClaim(cert, opts)` accepts
it only from a certificate that chains to the roots the caller passes
(`ErrFleetAgentClaimUntrusted` otherwise). The xkms SDK exports all of these.

- (e) The fleet node issuer asks for `FleetAgent` on the node certificate, and
  the enrol and heartbeat-recover handlers replace the OU test with
  `VerifyFleetAgentClaim` against the platform CA bundle. Changes: the node
  certificate gains the extension; a certificate the platform CA issued
  without it (any tenant user or service certificate) is refused as an OU-less
  one was; no public name is added in this repository.

#### (e), evidence from the pinned source

Pinned version: `go list -m github.com/jeremyhahn/go-qrdb` prints
`v0.58.7-alpha` in both the root module and `sdk/go`, so the `go-qrdb`
citations above are at the pinned version and stand. `go-xkms` is
`v0.67.0-alpha` in both modules.

- The extension. `go-xkms@v0.67.0-alpha/pkg/ca/fleet_agent.go:37`
  `var OIDFleetAgent = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 29377, 101, 25}`:
  a private, non-critical extension whose value is DER NULL
  (`fleet_agent.go:27`-`36`, "the claim is the extension's presence"). It
  carries nothing else: no tenant, no node id, no role.
- Who may ask for it. Only an in-process Go caller of `CA.SignCSR`
  (`pkg/ca/ca.go:1802`) that sets `SignOptions.FleetAgent`
  (`pkg/ca/types.go:606`-`611`). The claim is stamped in `issueSignedSpec`
  (`pkg/ca/ca.go:2179`, `:2217` `fleetAgent = opts.FleetAgent`, `:2221`
  `stampFleetAgentClaim`). A CSR that requests it is refused
  (`pkg/ca/ca.go:1848` `checkCSRFleetAgentClaim`, `fleet_agent.go:75`-`78`,
  `ErrFleetAgentClaimRequested`), and `SignOptions.ExtraExtensions` carrying it
  is refused (`fleet_agent.go:87`-`90`, `ErrFleetAgentClaimReserved`).
  `CertificateRequest` (the `IssueCertificate` path, `ca.go:2299`) has no such
  field. go-xkms's own REST, gRPC and MCP certificate handlers never set it;
  they only map `ErrFleetAgentClaimRequested` to a bad request
  (`pkg/api/rest/handlers_ca.go:97`, `pkg/api/grpc/service_ca.go:182`,
  `pkg/api/mcp/errors_cert.go:62`).
- What stops an ordinary tenant user or service. The authorization is the
  code path, not a policy check: no wire request can set the flag, so a
  certificate API caller cannot obtain it. In this repository no code sets
  `FleetAgent` today; every place that builds sign options names the fields
  it sets (`pkg/server/ca_service_adapter.go:284`, `:370`,
  `pkg/api/xkmsca/servicer.go:335`, `pkg/server/node_link_credential.go:151`,
  `pkg/service/fleet_cert_issuer.go:317`,
  `pkg/serviceplane/grants/grants.go:318`). Under (e) only the fleet node
  issuer (`fleet_cert_issuer.go:317`) would set it, and that issuer's own
  authorization (who may enrol a node) becomes the whole guard: any future
  code that copies caller input into `TrustedCASignOptions.FleetAgent` would
  hand the claim to that caller.
- What `VerifyFleetAgentClaim` checks (`fleet_agent.go:112`; the chain check at
  `:142`): a non-nil
  certificate; caller-supplied roots (`opts.Roots` required, so never the
  system trust store); the extension present, non-critical and exactly DER
  NULL; and the chain to those roots by `x509.Certificate.Verify` with any
  extended key usage by default. What it does not check: revocation
  (`x509.Verify` reads no CRL or OCSP); the tenant (the claim names none, and
  the function reads no OU or SPIFFE SAN); which node the certificate was
  issued to.
- Registry lookup. Still needed under (e) for revocation (a revoked or
  decommissioned node's certificate keeps the claim until it expires) and to
  bind the certificate to one node record (the claim says "a fleet agent",
  not which one).

Comparison of (c) and (e) on these points:

- Who can obtain the marker: (c) the registry record is written by the
  enrolment path; (e) the extension is stamped only by an in-process
  `SignOptions.FleetAgent`, which no wire request reaches. Both rest on the
  enrolment path's authorization.
- What the check proves: (c) the certificate's node is in the registry, which
  also answers revocation and node binding; (e) the certificate was issued by
  the platform CA as a fleet agent, with neither revocation nor node binding.
- Lookup: (c) needs one per handshake; (e) needs one anyway for revocation and
  node binding, so (e) adds a check in front of the lookup rather than
  replacing it.

### 7, implementing (c): where the issue-time record is written

The ruling is (c): kind `svc`, go-qrdb's tenant rule, and the certificate's
thumbprint found in the fleet node registry for that tenant, recorded by the
issuer when it issues. Reading the issuance paths shows the record has no
server-side writer to put it in yet:

- A remote fleet node's certificate is issued by the CLI, not the server:
  `cmd/quicbaas/fleet_deploy.go:146` and `bindings_fleet_deploy.go:119` build
  the deploy service, whose issuer (`pkg/service/fleet_cert_issuer.go:448`,
  `SDKFleetNodeCertIssuer`) generates the key locally and sends the server's
  CA a `SignCSR` with `Profile: "fleet-node"` and the tenant
  (`fleet_cert_issuer.go:510`-`514`). The server sees only that CA request.
  `cmd/quicbaas/fleet_deploy_embedded.go:163` issues from a CA opened in the
  CLI process itself, which writes nothing the server reads.
- The server issues node certificates itself only for the embedded node
  (`pkg/server/embedded_fleet_node.go:221`, in-process, never enrols over
  REST) and for MCP preset sessions (`pkg/server/mcp_preset_resolver.go:243`).

So "the issuer records the thumbprint" needs one of:

- (c1) The server's CA request path records the SPKI thumbprint in the
  tenant's fleet registry when it signs a CSR with profile `fleet-node`
  (a new `orch/agentcert/<tenant>/<thumbprint>` record next to the node
  records). Authority: whoever may call the CA's sign in that tenant with
  that profile may then enrol a node; the record is written before the node
  connects. Adds a registry method pair (record, look up) and an interface the
  REST handlers assert on the registrar; the CLI is unchanged.
- (c2) A dedicated server route the deploy service calls to have the node
  certificate issued and recorded together, authorized by a fleet-deploy
  permission. Adds a route and an SDK verb (both forbidden in this lane).
- (c3) The deploy service writes the record through the existing fleet
  registry API after issuance. Adds a registry verb on the wire.

**Provisional: no change in this lane.** (c1) is the only form that adds no
route or verb, but it makes the CA's sign permission the whole authority for
enrolling a node, which is the owner's call. The handlers keep the OU test,
`fleetRegistrarOU` stays, and the tests marked `3433 open question 7` still
fail as listed above.

### 7, option (c1) laid out

Evidence only; nothing here is implemented.

Records. One new record per signed fleet-node certificate, in the tenant's
orchestration store beside the node records (`orch/agent/`,
`pkg/orchestration/store_keys.go:58`). Key: `orch/agentcert/<tenant>/<spki
thumbprint>`, built with the registry's own `entityKey`/`tenantPrefix`
helpers (`pkg/orchestration/fleet_registry.go:135`-`150`), so a tenant or
thumbprint holding the separator is refused. Value: tenant, SPKI thumbprint
(`qrdbsdk.ComputeSPKIThumbprint`), subject CN, DNS names, not-after, issue
time, and the principal that called sign.

Registry method pair. On the fleet registry
(`pkg/orchestration/fleet_registry.go`, beside `RegisterFleetNode` at `:192`)
and its server adapter (`pkg/server/fleet_registrar_adapter.go`, beside
`ReserveFleetNodeNames` at `:107`):

- record: `(ctx, tenantID, record) error`, a create that refuses an existing
  key with different content;
- look up: `(ctx, tenantID, thumbprint) (record, found, error)`.

Both are new exported names. The REST handlers reach the lookup through a
small interface they assert on the registrar, as they already do for
`fleetNameReserver` (`pkg/api/rest/handlers_fleet_enroll.go:242`, `:549`).

Writer. `xkmsCAServicer.SignCSR` (`pkg/api/xkmsca/servicer.go:269`-`290`):
after `ca.SignCSR` at `:287`, when `req.Profile` is the fleet-node profile, it
calls the recorder with the resolved tenant (`:278`) and the issued leaf. If
the write fails, it returns an error and hands back no certificate. The
recorder is injected with a new `xkmsca.Option` (`New`,
`servicer.go:136`) where `pkg/server` builds the servicer
(`pkg/server/lifecycle_mcp.go:83`, and the REST CA handlers' construction).

Handler change. Two places:

- `extractFleetNodePeerCertificate`
  (`pkg/api/rest/handlers_fleet_enroll.go:442`-`453`);
- `validateRecoveryPeerCert`
  (`pkg/api/rest/handlers_fleet_heartbeat_recover.go:215`-`224`).

In each, the `agents` OU loop is replaced by three checks: go-qrdb's tenant
rule on the peer (`TenantFromClientCert`, which must equal the request's
tenant), SPIFFE kind `svc`, and a registry record for the peer's SPKI
thumbprint in that tenant. `fleetnodecert.Check` stays where it is.
`fleetRegistrarOU` (`handlers_fleet_enroll.go:109`) and the issuer's `OU=agents`
request go. A missing record answers with the existing refusals
(`errInvalidPeerOU`, `ErrHeartbeatRecoverInvalidPeerOU`).

Tests that would move from failing to passing. By their failure text, all 47
REST tests fail on the `agents` OU refusal (401 or `invalid_peer_ou`). They
pass once the handlers stop requiring it and their CA-signing fixture also
records the thumbprint in the test registrar: `TestAgentRegister_ReturnsMTLSClientID`, `TestHandleAgentRegister_AdvertisesEventIngestAddr`, `TestHandleAgentRegister_ConvergesTheGrantOnReEnrollment`, `TestHandleAgentRegister_DisabledAgentIsRefused`, `TestHandleAgentRegister_EnrollmentIsIdempotent`, `TestHandleAgentRegister_EnrollsOnlyTheCertificateItWasGiven`, `TestHandleAgentRegister_EnrollsTheCertificatePrincipal`, `TestHandleAgentRegister_FailsClosedWithoutAnIdentityStore`, `TestHandleAgentRegister_GrantIsNarrow`, `TestHandleAgentRegister_GrantsTheHeartbeatPermission`, `TestHandleAgentRegister_GrantsTheMTLSClientTheSameSet`, `TestHandleAgentRegister_InvalidJSON`, `TestHandleAgentRegister_IsIdempotentForTheSameIdentity`, `TestHandleAgentRegister_IssuesAnMTLSClientTheTokenEndpointResolves`, `TestHandleAgentRegister_IssuesCredentialsTheTokenEndpointAccepts`, `TestHandleAgentRegister_KeepsAgentsOfOtherTenantsOut`, `TestHandleAgentRegister_MissingTenant`, `TestHandleAgentRegister_OmitsEventIngestAddr`, `TestHandleAgentRegister_OperationalRegistrarFailureStaysNonFatal`, `TestHandleAgentRegister_PrincipalMismatchIsRefused`, `TestHandleAgentRegister_PublishesToRegistry`, `TestHandleAgentRegister_PublishesUnderAContextWithNoTenant`, `TestHandleAgentRegister_RefusesACertificateThatAuthenticatesElsewhere`, `TestHandleAgentRegister_RefusesNonFleetNodeCert`, `TestHandleAgentRegister_RepinsTheMTLSClientToTheCurrentCertificate`, `TestHandleAgentRegister_RewritesWildcardIngestAddr`, `TestHandleAgentRegister_TenantMismatch`, `TestHandleFleetEnroll_ClusterProbesARoutableAdvertise`, `TestHandleFleetEnroll_ClusterRefusesADerivedLoopbackAddress`, `TestHandleFleetEnroll_ClusterRefusesALoopbackAdvertise`, `TestHandleFleetEnroll_FailureAfterReservationReleasesNames`, `TestHandleFleetEnroll_InternalEnrollFailureIs500`, `TestHandleFleetEnroll_ReachableOnALaterResolvedAddress`, `TestHandleFleetEnroll_RecordsAReachableAdvertisedAddress`, `TestHandleFleetEnroll_RefusesAnUnreachableAdvertisedAddress`, `TestHandleFleetEnroll_RefusesWhenNoResolvedAddressAnswers`, `TestHandleFleetEnroll_SingleNodeAcceptsALoopbackAdvertise`, `TestHandleFleetEnroll_TakenNameWritesNothing`, `TestHandleFleetEnroll_UncheckedReservationWritesNothing`, `TestHandleFleetEnroll_UnprobedAddressIsUnverified`, `TestHandleFleetEnroll_UnusableCommonNameIs400`, `TestHeartbeatRecover_RefusesNonFleetNodeCert`, `TestHeartbeat_AutoRegisterRewritesWildcardBindAddr`, `TestHeartbeat_AutoRegisterUsesBindAddrFromBody`, `TestHeartbeat_AutoRegistersOnUnknownID`, `TestHeartbeat_RecoveredRecordReachesTheNodesOwnKey`, `TestHeartbeat_ValidBodyUnchanged`.

The four `pkg/service` issuer tests (`TestSDKAgentCertIssuer_AppliesDefaults`,
`TestSDKAgentCertIssuer_SignsACSRAndKeepsTheMatchingKey`,
`TestXKMSAgentCertIssuer_AppliesDefaults`,
`TestXKMSAgentCertIssuer_IssuesAVerifiableCertificate`) want OU `agents` and
get the tenant OU the CA stamps. They pass only if their expectation follows
(c1)'s removal of the `agents` request; (c1) does not change what the CA
stamps. `cmd/quicbaas`'s one Q7 test at the earlier count is now masked by
open question 13 in this run.

## 12. Email addresses and `@` names in certificate names

Evidence only; the sweep is partial (what was read is listed).

What the pinned CA does: the tenant SPIFFE URI SAN is
`spiffe://<tenant>/<kind>/<name>`, and when the sign options name no
`SPIFFEName` the name is the subject CN (`go-xkms@v0.67.0-alpha`, `CertificateRequest.SPIFFEName` and
`SignOptions.SPIFFEName` docs). The name must be one SPIFFE path segment,
letters, digits, `.`, `-` and `_` only (`pkg/spiffe` `ValidateName`), so a CN
holding `@` fails issuance with `ca: signing failed: tenant SPIFFE ID: spiffe:
path segments may hold only letters, digits, '.', '-' and '_'`. This happens
only when a trust domain and a tenant are both set (a SPIFFE SAN is asked for).
A CN with `@` and no SPIFFE request is issued as before.

Call sites read:

- `pkg/server/ca_service_adapter.go:224` (`IssueCertificate`) and the SignCSR
  path through `signOptionsWithSPIFFE` (`:280`): CN from the caller, no
  `SPIFFEName`, so the SPIFFE name is the CN. The tenant is on the request
  (`req.TenantID`); the account id is not.
- `pkg/service/certificate_service.go:236`-`249` (`IssueCertificate`): CN from
  the REST/gRPC/MCP caller (`pkg/api/rest/handlers_certificate.go:166`,
  `pkg/api/grpc/server_certificate.go:62`, `pkg/api/mcp/certificate_mcp.go:81`).
  A client-usage request maps to SPIFFE kind `user`
  (`certificate_service.go:613`-`622`). Caller email SANs are accepted on the
  wire (`handlers_certificate.go:46`, `server_certificate.go:69`,
  `certificate_mcp.go:110`) but `buildSANs` passes only DNS names and IPs to
  the CA, so no email SAN reaches a certificate on this path. No account id
  at this call site; the tenant comes from `prepareTenantContext`.
- `pkg/service/fleet_cert_issuer.go:325`: sets `SPIFFEName` to the node CN
  (kind `svc`), not an email.
- `pkg/iam/qrdbadapter/qrdbadapter.go` `CreateUser`: the first-boot and
  tenant admin's email is synthesized from the username and tenant
  (`syntheticEmail`); it is an account field, not a certificate name. The
  admin certificate's CN is chosen by qrdb's first boot.
- Test evidence: `pkg/server/ca_service_test.go:93`
  (`TestNewCAService_StampsTheTenantSPIFFESAN`) issues CN
  `admin@fixtures.test` and fails with the error above.

Read in this pass (the agent, PIV and invite certificate paths):

- Agent: `pkg/iam/agent_cert_identity.go` issues nothing; it reads an agent
  certificate's CN as the qrdb subject and accepts only
  `^[A-Za-z0-9][A-Za-z0-9._-]{2,63}$` (`:210`), which has no `@` and is a
  valid SPIFFE path segment. The agent certificate is issued by
  `pkg/service/fleet_cert_issuer.go:317`-`328` with `SPIFFEName` set to that
  CN (kind `svc`), so this path is not affected.
- PIV (the SDK admin factor persister): `sdk/go/auth_admin_factors.go:528`
  builds the slot CSR with CN = the enrolling subject (`p.subject`, the
  request's `Subject`, `:203`) and signs it through
  `Security().Certificate().SignCSR` with usage `client` (`:533`), which
  reaches `CertificateService.SignCSR` (SPIFFE kind `user`, no
  `SPIFFEName`). A subject holding `@` is refused at issuance when the server
  has a trust domain; a plain username is issued as before.
- Invite: `pkg/service/invite_activation_service.go` issues no certificate.
  The invited user's email (`inviteEmail`, `:383`) is the WebAuthn account
  key for the passkey ceremony, not a certificate name.

So the only certificate paths where an `@` name meets the SPIFFE rule are the
certificate service's caller-supplied CN (listed above) and the SDK PIV admin
persister's subject. No change was made.

## 13. A first boot that binds no admin certificate under the default posture

The pinned qrdb runs certificate login under `auth.MTLSBindingRequired` by
default (the zero value), and first boot checks, before it returns, that the
bootstrap admin could log in by certificate under it
(`go-qrdb@v0.58.7-alpha/pkg/firstboot` `verifyRequiredOutcome`,
`user.AdminLoginBlocker`). The check reads the account's method policy
before its bindings, so an admin whose policy excludes mtls is refused even
when no certificate path is configured. This repository creates the admin
with the webauthn default and adds mtls only when it binds a certificate
(`pkg/iam/qrdbadapter/qrdbadapter.go` `BindAdminCert`, and after first boot
in `pkg/server/iam_init.go` `enrollFirstBootAdminCert`). A first boot with no
CA (TLS disabled and no external CA) binds nothing, so the server refuses to
start: `first-boot created no administrator`.

- (a) Permit mtls on the bootstrap admin when first boot creates it, whatever
  the credential path. Changes: a CA-less admin's policy gains mtls; it can
  later log in by a PIV or ceremony certificate without a policy write.
- (b) Configure the node's posture as `enrolled`. Changes the security
  posture of every certificate login.
- (c) Keep the current wiring (provisional): a CA-less first boot refuses to
  start under the pinned qrdb; the `pkg/server` tests that boot without a CA
  fail.

### 13, two more tests on this cause

`TestFirstBootBootstrap_PIVBootstrapPath_SkipsBanner` and
`TestFirstBootBootstrap_PIVBootstrapPath_InvalidCertReturnsTypedError`
(`pkg/server/iam_init_branches_test.go:460`, `:502`) fail inside
`firstboot.Initialize`: "auth.mtls_binding_policy is \"required\" but the
bootstrap admin admin in tenant system could not log in under it: the admin
account's permitted authentication methods exclude mtls". The PIV
bootstrap path binds the configured PIV certificate after first boot returns,
so first boot's own check refuses before that binding runs; the second test
then sees the error's `Op` as `firstboot.Initialize` instead of `bind
bootstrap admin PIV cert`.
`TestFirstBootBootstrap_ReEntersAfterAPostGrantFailureCannotHappen`
(`pkg/server/iam_init_no_administrator_test.go:509`) fails the same way, on
the same `Op`. No change.

## 14. In-process calls through the embedded qrdb client carry no identity

Cause (one cause for the three groups). The pinned go-qrdb authorizes every
call through the node's embedded client like any network caller's: the
embedded transport's `authorize` runs `AuthMiddleware.AuthorizeTenant` on the
call's context (`go-qrdb/sdk/go@v0.58.7-alpha/transport/embedded`
`Transport.authorize`, `transport_authz_registry.go:494`), and a context with
no identity is refused with `auth.ErrUnauthenticated`
(`go-qrdb@v0.58.7-alpha/pkg/auth/errors.go:32`, "no valid credentials
provided"). The node's sanctioned way for the embedding host's own calls is a
service principal: `node.WithServicePrincipal(name)` plus
`sdk.RegisterPermissionRoleGrant(name, perms...)`, bound per call with
`Node.ServiceContext` or for every call with `node.WithContextBinder`
(`go-qrdb/sdk/go@v0.58.7-alpha/node/service_principal.go:65`, `:98`). This
repository's node (`pkg/server/qrdb_node.go:1125`, `:1367`) configures no
principal, so its own calls made with a bare context are refused:

- qrdb first boot registering the `so` role through the IAM adapters over the
  embedded client (`pkg/server/iam_init.go:1058`-`1081`): the server refuses
  to start ("first-boot created no administrator"). Tests:
  `TestInitializeIAMComponents_SecondBootDoesNotReBootstrap`,
  `TestFT2_InitializeIAMComponents_*`, `TestIAMInit_GDPRManagerAuditsOnTheNodeChain`,
  `TestWireIAMMTLSAuthenticators_FullWiring`,
  `TestServer_TT_NetworkGRPC_UnixSocketServesIAM` and every test that boots
  IAM.
- the workflow persistor (`pkg/server/orchestration_workflow_persistor.go:110`,
  `:151`): `TestKVWorkflowPersistor_*`.
- the SDK KV store over the embedded client: `TestSDKKVStore_*`.

The test helper `pkg/testutil/qrdbnode` already runs its node this way (a
test-only principal and a binder).

Options:

- (a) Name a service principal for this server's own in-process work, grant
  it exactly the permissions those call sites use, and bind
  `Node.ServiceContext` at each in-process call site (first boot, the
  workflow persistor, the stores the server opens at boot). Changes: those
  calls run as `qrdb-service:<name>` in the system tenant and are audited as
  such; their authority is the declared grants.
- (b) As (a), but bind the principal for every embedded call that carries no
  identity, through `node.WithContextBinder`. Changes: wider; any call path
  that forgot its caller's identity silently runs as the principal.
- (c) Keep the wiring (provisional): no behaviour or public name changes; the
  server refuses first boot under the pinned qrdb, and the tests above fail.

**Decided: (a), the lower layer's own mechanism.** The pinned go-xkms does
exactly this for its own persistence: it configures the node with its service
principal (`go-xkms@v0.67.0-alpha/pkg/embeddednode/node_standalone.go:42`,
`node_cluster.go:44`, the grant at
`pkg/embeddednode/serviceprincipal/serviceprincipal.go:57`-`91`) and binds
`Node.ServiceContext` per call on its storage backend
(`pkg/storage/qrdb/backend.go:57`-`75`, wired at `pkg/server/qrdb_storage.go:109`).
This server now does the same (`pkg/server/qrdb_service_principal.go`): the
unexported principal `quicbaas`, granted only `kv:get`, `kv:put`,
`kv:delete`, `kv:list`, `kv:range`, `kv:exists`, `batch:execute` and
`transaction:execute` (the verbs the call sites below make, per
`go-qrdb/sdk/go@v0.58.7-alpha/transport/embedded/transport_authz_registry.go:49`-`73`),
configured on both node constructors (`pkg/server/qrdb_node.go`). Call sites
bound to it, each through `Server.qrdbServiceContext`:

- the KV store `GetKVStore` returns (`pkg/server/kv_store.go`), every verb;
- the backup's live platform store (`backupLiveStore`);
- the home-realm directory's platform store (`buildHomeRealmDirectory`);
- the workflow persistor (`pkg/server/orchestration_workflow_persistor.go`).

No other call path is bound (no `WithContextBinder`): a request's call keeps
its caller's identity. First boot's role registration no longer fails on
identity at this base; the IAM boot tests now stop at the mTLS binding
policy (open question 13's class), not here. No public name added.

### 14, first boot's role registration with seal and auth on

`cmd/quicbaasd` init (`TestRunInlineInit_*`, `TestInit_RunInlineHappyPath`,
`TestCanonicalInitCmd_RunEHappyPath`, `TestRunInitEmbeddedServer_*`,
`TestRunDaemon_ServerStartErrorReleasesTheEmbeddedNode`) still refuses first
boot: `register role so failed: ... qrdb/auth: unauthenticated`. The roles
go through the embedded client (`pkg/server/role_client_resolver.go:46`).
Binding the service principal there was tried, with a first-boot-only grant of
`roles:create`, `roles:read`, `roles:list` (the form go-xkms uses for its init
ceremony, `pkg/embeddednode/serviceprincipal/serviceprincipal.go:94`-`123`),
and reverted: go-qrdb then refuses the role itself, "qrdb-service:quicbaas
cannot grant acme_accounts:disable in tenant system: a grantor may grant only
permissions it holds". A role's creator must hold every permission the role
grants, so no narrow grant can register the built-in roles through the client.
go-xkms runs first boot on the node's own servicers instead, not through the
authorizing client (`go-xkms@v0.67.0-alpha/pkg/server/firstboot.go:155`-`176`:
`node.Services()` Tenant, User and Role, then `node.FirstBoot`).

Options:

- (d) First boot takes `Roles` and `RoleResolver` from `node.Services().Role`,
  as go-xkms does. Changes: the system tenant's built-in roles are seeded by
  go-qrdb's servicer, not through this server's role adapter, which still seeds
  every later tenant's roles (`iam_init.go:358`); whether the two give the same
  identifiers is the point to check.
- (e) Keep the wiring (provisional): first boot is refused under `quicbaasd`
  init with auth on.

**Provisional: (e).**

### 14, the switch to go-xkms's way laid out

What go-xkms does at the pinned version (`go-xkms@v0.67.0-alpha`,
`pkg/server.BuildFirstBootDependencies`, called by `RunFirstBoot` and
`(*Server).runFirstBoot`):

```go
svcs := node.Services()
if svcs == nil || svcs.Tenant == nil || svcs.User == nil || svcs.Role == nil {
	return qrdbsdk.FirstBootDependencies{}, ErrFirstBootServicesUnavailable
}
deps := qrdbsdk.FirstBootDependencies{
	Tenants: svcs.Tenant,
	Users:   svcs.User,
	Roles:   svcs.Role,
	Logger:  p.Logger,
	Binder: userCertBinder{users: svcs.User},
	SeparationOfDuties: fips140.Enabled(),
}
if p.CA != nil {
	adapter := initialize.NewCAAdapter(p.CA, p.TrustDomain)
	deps.CA = adapter
	deps.Signer = adapter
}
```

and `RunFirstBoot` registers the role grants first
(`apimodule.RegisterRoleGrants()`, "the built-in roles must be seeded with the
definition `xkmsd run` seeds, which first boot then adopts on every later
start instead of refusing as conflicting").

Files that change here:

- `pkg/server/iam_init.go` `firstBootDependencies` (`:1372`): `Tenants`,
  `Users`, `Roles`, `RoleResolver` and `Binder` come from
  `s.getQRDBNode().Services()` (the node is already reached this way at
  `:298` for the tenant provisioner) instead of `qrdbadapter.WrapTenant`,
  `WrapUser` and `WrapRole` over the identity store; `CA`, `Signer`,
  `TrustDomain` and `SeparationOfDuties` stay as they are. The `Binder` is
  a thumbprint binder over `svcs.User`, as go-xkms's `userCertBinder`.
- `pkg/server/iam_init.go` `firstBootBootstrap` (`:989`, deps at `:1058`):
  the admin lookup after first boot (`:1085` on) reads the user the node's
  servicer created; `grantFirstBootSuperAdmin` (`:1224`) and
  `enrollFirstBootAdminCert` (`:1592`) keep their IAM-side work.
- `pkg/server/iam_bootstrap_system.go` (`:40`, `:78`-`:83`): unchanged code,
  it forwards whatever deps it gets.
- No change to `pkg/server/role_client_resolver.go`: later tenants still seed
  their roles through it.

Order of first boot after the switch:

1. `initializeCA` (unchanged).
2. The node is opened and, with seal on, unsealed by `runBootstrapSystem`'s
   barrier step (unchanged).
3. First boot runs on the node's own Tenant, User and Role servicers: system
   tenant, built-in roles, administrator, administrator certificate and its
   thumbprint binding.
4. This server's IAM layer adds the admin assignments and login factors over
   its own stores, as now.

Authority of each step:

- Steps 1 and 2: the process itself (CA keystore, seal strategy).
- Step 3: the node's servicers sit below the authorizing embedded transport,
  so no per-call authorization runs; the authority is the embedding host's
  hold on the node, the same as go-xkms's. go-qrdb's grantor rule (a role's
  creator must hold every permission it grants) is not applied, because no
  principal is the grantor.
- Step 4 and everything after first boot: unchanged; calls through the
  embedded client run as the caller, or as the `quicbaas` service principal
  at the bound call sites, with their declared grants.

What stays through the embedded client: every tenant after the system tenant
(`pkg/server/iam_tenant_provision.go:274`-`:281` and the role seeding at
`iam_init.go:358`), all request-path IAM calls, the KV, backup, home-realm
and workflow stores bound to the service principal. The point to check before
switching is the one option (d) names: the system tenant's built-in role
identifiers seeded by the node's servicer must equal the ones the role adapter
resolves later.

## 15. A system-tenant caller acting inside a tenant

Tenant-scoped reads and writes made from the system tenant are refused by the
pinned qrdb: "tenant: caller in tenant system is not permitted to read user by
email in tenant acme" (`go-qrdb@v0.58.7-alpha/pkg/tenant/errors.go:227`-`243`,
`CrossTenantDeniedError`). Its documentation states the rule is deliberate:
the routing layer refuses to act on a client-supplied tenant even when
transport RBAC would allow it, the system tenant included (the same rule the
device identity path already follows, `pkg/service/certificate_extensions.go`
`IssueDeviceIdentity`). Seen in the tenant provisioning passkey invite tests
(`pkg/server/iam_tenant_provision_fido2_test.go`,
`TestTenantProvisioner_InvitedAdminActivatesWithPasskey`,
`TestTenantProvisioner_PasskeyInvite*`).

Options:

- (a) Run each such step inside the target tenant: the provisioner acts with
  a context bound to the new tenant (a delegated or tenant-scoped principal),
  not as the system tenant. Changes: who the audit records as the actor for
  tenant provisioning steps.
- (b) Keep the current calls (provisional): no behaviour or public name
  changes; those provisioning steps are refused under the pinned qrdb.

**Provisional: (b).**

### 15, the tenant teardown test

`TestTenantTeardown_NextTenantProvisionsWithinBound`
(`pkg/server/iam_tenant_teardown_cluster_test.go`) is not a timing failure.
Five runs of the test binary each failed in under a second (0.66 s to 0.81 s
for all three cases), never near a bound: provisioning took 7 ms to 17 ms,
and the test then stopped at its set-up, seeding users from the system
tenant into the new tenant ("caller in tenant system is not permitted to
create user in tenant teardown-a-small-0"). The set-up now writes inside the
tenant. The test then reaches the step it bounds and fails there, in
production code: `iam.DeleteTenant` lists the tenant's users from the system
tenant ("storage: failed to list tenant users for deprovision:
iam.user.qrdb.list: internal: tenant: caller in tenant system is not
permitted to list users in tenant teardown-a-small-0"), after 15 µs to 40 µs.
So it is this question: tenant deprovisioning by a system-tenant caller is
refused under the pinned qrdb. No production change.

## 16. The operator trust domain no longer appears in a tenant certificate

The pinned CA names a principal as `spiffe://<tenant>/<kind>/<name>`: the
SPIFFE trust domain is the tenant (open question 7's evidence,
`go-xkms@v0.67.0-alpha/pkg/spiffe/spiffe.go:69`). go-qrdb's
`TenantFromCert(cert, clusterTrustDomain)` reads the tenant from that SAN
and applies the cluster trust domain only to a certificate that names no
tenant (open question 2). So `iam.spiffe_trust_domain` no longer appears in,
or pins, a tenant-scoped certificate. Tests that assert the old form fail:

- `TestFirstBootBootstrap_AdminCertCarriesSystemTenantSPIFFESAN`: the admin
  SAN is `spiffe://system/user/admin`, without the configured domain
  (resolution to the system tenant passes).
- `TestFirstBootBootstrap_AdminCertSANPinsTrustDomain`: a foreign configured
  domain now resolves the certificate; the pin it tests is gone.
- `TestXKMSCATenant_CanonicalSignCSRRecordsCallerTenantAndTenantRevokes`:
  expects a `spiffe://example.org/` SAN; the leaf carries `spiffe://acme/...`.

Options:

- (a) Follow the lower layer: the tests expect the pinned form, and the pin
  test is removed with the behaviour. Changes: a tenant certificate is no
  longer bound to the operator's domain.
- (b) Keep a local pin: refuse at login a tenant SAN whose certificate was not
  issued by this cluster's CA chain. Changes: a new check this lane does not
  add.
- (c) No change (provisional): the three tests fail.

**Provisional: (c).**

### 16, does certificate login verify the chain against this cluster's CA before the SAN is read

Evidence only, from this tree and the pinned go-xkms.

The handshake. go-qrdb's unified server serves REST, gRPC, QUIC, MCP (over
the REST surface) and the Unix socket ("unix gRPC server started ...
proto=unix+TLS") with one server-wide TLS option,
`unifiedServerTLSConfig` (`pkg/server/qrdb_node.go:548`-`560`, passed at
`:807`). Every handshake gets `s.tlsConfig`, plus every cluster member's
published platform CA in cluster mode (`pkg/server/cluster_client_cas.go:379`-`412`).
`s.tlsConfig` trusts:

- with the internal CA: the platform CA bundle, under
  `VerifyClientCertIfGiven` (or `RequireAndVerifyClientCert` with
  `security.tls_client_auth`) (`pkg/server/lifecycle.go:768`-`777`);
- with an operator server certificate: the operator's `security.tls_ca_file`
  and the platform CA (`pkg/server/lifecycle.go:679`-`706`).

The REST server object built in `buildRESTServer` also appends
`iam.mtls.tls_client_auth_ca_file` and `iam.piv_login.ca_file` to a clone of
that config (`pkg/server/lifecycle_rest.go:114`-`133`).

So on every transport the TLS layer verifies the presented chain before any
handler runs, against that pool. The pool holds this cluster's CA, and also
any operator or PIV CA that is configured. A certificate from a CA outside the
pool fails the handshake: the client is not asked for it, and one presented
anyway fails verification.

After the handshake, nothing checks that the chain ends at this cluster's own
CA rather than at another CA in the pool before the SAN is read:

- go-xkms's PIV login, as hosted: `pkg/apimodule/cert_login_tenant.go:142`-`170`
  takes `VerifiedChains[0][0]`, checks revocation, and reads the tenant with
  `TenantFromClientCert` only when `iam.spiffe_trust_domain` is set. Then
  go-xkms `handlePIVLogin` reads `PeerCertificates[0]`, applies the optional
  issuer-DN list, and reads the tenant with `TenantFromClientCert(cert,
  TrustDomain)` (`go-xkms@v0.67.0-alpha/pkg/api/rest/handlers_auth.go:393`-`446`).
  This server passes no `TrustDomain` (`pivLoginModuleOptions`,
  `pkg/server/qrdb_node.go:1566`-`1571`), and go-xkms documents an empty one as
  "for tests"; production hosts must set it.
- This server's `/api/v1/iam/login/piv`: `PeerCertificates[0]`
  (`pkg/api/rest/iam_login_piv.go:66`-`72`), the optional
  `trusted_issuers` DN list (`:91`-`108`), then the tenant from the SAN under
  the pinned domain (`:127` on).
- gRPC, MCP and the Unix socket authenticate certificates with go-qrdb's mTLS
  authenticator over the same handshake pool, and it reads the tenant from
  the certificate the same way.

A certificate from another CA carrying `spiffe://<tenant>/user/<name>`:

- if that CA is not in the pool, it is refused at the handshake;
- if it is in the pool (an operator or PIV CA), its tenant is read from the
  SAN, and login then requires that certificate's SPKI thumbprint to be bound
  to an enabled user in that tenant (go-xkms `handlers_auth.go:437`-`463`), so
  it is refused unless that exact key was bound there.

Tests: `TestOperatorTLS_UnknownCACertIsNotAccepted`
(`pkg/server/piv_login_tls_test.go:183`) proves the handshake refusal over
REST for a self-signed certificate with no SAN.
`TestModule_UnifiedGRPC_ForeignTrustDomainCertIsRefused`
(`pkg/apimodule/module_tenant_test.go:200`) uses the trusted CA with a foreign
SAN, not a foreign CA. No test presents a certificate from another CA that
carries a tenant SAN, on any transport.

## 17. `init officer status` is gone from the CLI while `BarrierOfficerClaimStatus` stays

`quicbaas init officer status` called `CeremonyClient.OfficerClaimStatus`,
which the pinned go-qrdb removed, and left the CLI with it. The sealed-window
rule keeps `BarrierOfficerClaimStatus` on the gRPC allowlist as a kept probe
(`pkg/api/sealedwindow/sealedwindow.go:336`). Two tests fail:
`TestCanonicalSurface_InitOfficer` and
`TestInitCommandTree_ExposesTheFullCeremonyFlow` (both want the `status`
verb under `init officer`).

What the lower layers offer at the pinned versions:

- go-qrdb `BarrierClient.OfficerList` "lists the unseal domain's holders and
  their claim state": each `OfficerStatus` carries `ClaimedAt` and
  `SharePending`. The go-qrdb CLI's officer group has `register`, `list`,
  `claim`, `claim-begin`, `claim-complete` and `revoke`; it has no `status`
  verb, and its `list` is where claim state is read.
- go-xkms `xkmsctl` has no officer verbs.
- This CLI's `init officer list` already calls `BarrierClient.OfficerList`
  and prints that claim state.

Options:

- (a) Restore `init officer status` as a second name for the claim state,
  over `BarrierClient.OfficerList`. Changes: two verbs print the same data.
- (b) Follow the lower layers: `init officer list` is the claim-state read;
  the two tests drop `status`. Changes: the verb stays removed.
- (c) No change (provisional): the two tests fail.

**Provisional: (c).**

## 18. go-qrdb refuses `barrier init` on the system barrier

The pinned go-qrdb refuses `BarrierService.BarrierInitialize` and
`BarrierInitializeShamir` on a barrier service built with a ceremony
(`NewBarrierServiceWithCeremony`, the system barrier's shape) with the typed
`*service.SystemBarrierInitRefusedError`: "`qrdb init` is the only system
bootstrap now, bringing the system barrier up itself as part of the ceremony,
in the sealed window, before anything is unsealed" (go-qrdb `pkg/service`,
`BarrierService.BarrierInitialize` doc, go-qrdb#548, #560 item 8). Tenant and
database barriers are unaffected. This server's data-plane barrier is built
that way (`buildDataPlaneBarrierService`), so `barrier init` and `barrier
init-shamir` against the system barrier, on every transport, now answer that
refusal (REST maps it to 500).

Tests that fail on it (6): `TestBuildDataPlaneBarrierService_PersistenceAcrossOpen`,
`TestBuildDataPlaneBarrierService_MarkerNoneRoundTrip`,
`TestServerSealedProbe_InitializedSealedDataPlaneBarrierReportsSealed`,
`TestSealedBoot_PinnedPortUnsealCompletesFullBoot`,
`TestSealedBoot_TeardownFailureAbortsBoot`,
`TestSealedBoot_SDKDrivesBarrierAgainstSealedDaemon` (each initializes the
system barrier with `barrier init` first).

Options:

- (a) Follow the lower layer: the system barrier is brought up only by the
  init ceremony (`quicbaasd init` / the sealed window's ceremony initialize);
  `barrier init` and `barrier init-shamir` for the system barrier leave every
  surface (CLI, REST, gRPC, MCP, SDK transports) like the other removed
  operations, and the tests bring the barrier up through the ceremony.
  Changes: public verbs and routes removed.
- (b) Keep the verbs and routes; they return the lower layer's typed refusal,
  mapped to a client error instead of 500; the tests bring the barrier up
  through the ceremony. Changes: an error mapping.
- (c) No change (provisional): the verbs answer 500 with the refusal, and the
  tests above fail.

**Provisional: (c).**

## 19. The tenant DEK keyring has no key directory

go-qrdb's tenant DEK keyring wraps each tenant's data keys with its built-in
"software" key-wrap provider unless the host supplies a provider or
registry. That provider needs a key directory, and this server sets none: no
`WithDEKKeyDir`, `WithKeyDir`, `WithKeyWrapRegistry`, `WithKeyWrapProvider` or
DEK provider is passed anywhere in `pkg/server`. So the DEK RPCs refuse
(`TestQRDBDEKOverQuicBaaSGRPC_ServesNodeKeyring` fails).

What the pinned hosts set:

- go-qrdb's `qrdbd`: a `--dek-key-dir` flag, empty by default
  (`go-qrdb@v0.58.7-alpha/cmd/qrdbd/start.go:325`-`332`, `:763`-`764`), carried
  into `lifecycle.Infra.DEKKeyDir` (`start.go:2090`). The library form is
  `server.WithDEKKeyDir` (`pkg/server/server.go:1358`-`1371`). Empty leaves the
  software provider unusable: `dek.ErrKeyDirNotConfigured` on the first
  Encrypt or Rotate, with the keyring service still up
  (`pkg/server/lifecycle/lifecycle.go:478`-`487`). The directory is distinct
  from `--backup-key-dir`, which qrdbd keeps outside `--data-dir` on purpose
  (`start.go:318`-`322`).
- go-xkms `v0.67.0-alpha`: none. No non-test source names `WithDEKKeyDir` or
  `DEKKeyDir`.

The software provider (`go-qrdb pkg/keywrap/software.go:66`-`106`, `:244`)
reads a 32-byte key file per key reference. The reference defaults to the
tenant ID. Files are confined to the directory through `os.Root`, wrapping is
AES-256-GCM, and the provider only reads key files, never creates them.
Someone has to place one 32-byte file, named after the tenant ID, for each
tenant before that tenant's DEK calls work.

Options:

- (a) A fixed path under the node data directory (for example
  `<storage.data_dir>/dek-keys`, mode 0700). On disk: a new directory of
  per-tenant 32-byte key files, in the clear, beside the data they protect.
  Config surface: unchanged. At rest the wrapped keys are protected only by
  file permissions on the same disk, so a copy of the data directory carries
  both the wrapped keys and the keys that unwrap them. The key files must
  still be created, by the operator or by new server code (a behaviour
  change).
- (b) A config key mirroring qrdbd's flag. On disk: whatever the operator
  chooses (another volume, a tmpfs filled at boot, a mounted secret). Config
  surface: one new key, which this lane may not add. At rest: as strong as
  the operator's choice. Empty keeps today's refusal.
- (c) The sealed store: pass a key-wrap provider (`WithKeyWrapProvider`)
  whose key material lives in the barrier-sealed store or a go-xkms key
  backend. On disk: no key files; the key material is sealed records.
  Config surface: unchanged. At rest the wrapped keys are protected by the
  barrier seal (and by TPM or PKCS#11 when the seal uses them). Costs: a
  provider implementation here, and the DEK calls are unusable while the
  barrier is sealed.
- (d) No change (provisional): the DEK RPCs keep refusing, and the test above
  fails.

**Provisional: (d).**

## 20. go-xkms's PIV login now checks `piv` and needs the certificate to name its tenant

The pinned go-xkms changed its `POST /api/v1/auth/login/piv` exchange in two
ways (`go-xkms@v0.67.0-alpha/pkg/api/rest/handlers_auth.go:446`-`491`;
CHANGELOG: "PIV login checks the account's `piv` permitted method, not
`mtls` ... Accounts that should keep PIV login need `piv` in their
`auth_methods`"):

1. It enforces the account's permitted-method policy for `piv`; it used to
   check `mtls`.
2. It reads the tenant with go-qrdb's `TenantFromClientCert`. That function
   names a tenant only when the first subject OU and the SPIFFE SAN's trust
   domain are both present and agree, and refuses a certificate that names
   no tenant ("spiffe: no workload spiffe id present").

This server permits certificate login by adding `mtls` to the account
(`pkg/iam/identity.go` `PermitCertificateLogin`; first boot's admin is
`[webauthn mtls]`), never `piv`. Operator PIV certificates from an outside CA
(`iam.piv_login.ca_file`) carry neither an OU nor a SPIFFE SAN. Five tests fail
on this:

- On the method check (the certificate names its tenant `acme`; the account
  does not permit `piv`): `TestPIVLogin_CertProvisionedTenantAdminLogsIn`,
  `TestPIVLogin_CertProvisionedTenantAdminTokenCarriesTenant`,
  `TestOperatorTLS_ProvisionedTenantAdminLogsInOverTLS`.
- On the tenant rule (the PIV certificate has no OU and no SAN):
  `TestPIVInvite_ActivatedCertLogsInThroughXKMS` (the activated account
  permits `[piv mtls]`, so only the tenant rule refuses it) and
  `TestFirstBoot_BootstrapAdminPIVCertLogsInThroughXKMS` (refused by both:
  no tenant on the certificate, and an admin policy of `[webauthn mtls]`).

Options:

- (a) Follow the lower layer for the method: where this server permits
  certificate login for an account that logs in by smart card (the PIV
  activation, the bootstrap admin's PIV certificate, cert-mode tenant
  admins), it records `piv` beside `mtls`. Changes: those accounts' stored
  policy. The xkms route still refuses a PIV certificate that names no tenant.
- (b) As (a), and the PIV certificate paths log in through this server's own
  `/api/v1/iam/login/piv` (which places the tenant by SAN, then home-realm
  discovery). The tests and the integration helpers move to that route.
  Changes: which route certificate-mode clients use.
- (c) No change (provisional): the five tests fail, and an account permitted
  only `mtls` cannot mint a session through the xkms PIV route.

**Provisional: (c).**

## 21. The tenant database manager has no catalog

The pinned go-qrdb `database.Manager` keeps each database's record in a
replicated catalog, not in a `meta.json` file, and refuses to create a
database without one: "database: create database needs the database catalog,
and none is attached". go-qrdb exports the catalog as
`database.NewKVCatalog(system kvstore.AtomicKVStore, homes CatalogHomes)`; a
nil `homes` means no tenant is isolated. `startDatabases`
(`pkg/server/lifecycle_databases.go:60`-`63`) builds the manager with no
catalog, so on this subsystem creating a tenant database fails, and
`OpenAll` finds nothing to recover.

The unit test that hit it, `TestServer_Shutdown_TenantDatabaseManager_IsReleased`,
is about Shutdown releasing the manager. It now attaches an in-memory catalog
for its set-up and passes.

Options:

- (a) Attach a `KVCatalog` over the embedded node's system store, with the
  node's tenant store resolver as `homes`. Records are replicated with the
  node, as qrdb's own manager does. Changes: where database records live (the
  system store, replicated), and databases this subsystem created before the
  bump are not found unless their `meta.json` records are imported.
- (b) Attach a `KVCatalog` over a node-local store. Changes: a node-local
  record set that other members do not see.
- (c) No change (provisional): creating a database through this subsystem
  fails under the pinned qrdb.

**Provisional: (c).**

## 22. No project surface carries go-qrdb's new ceremony initialize fields

With system barrier initialize removed (question 18), the system barrier comes
up only through the init ceremony. go-qrdb's ceremony initialize now takes a
barrier secret and an admin credential (an admin CSR, an admin certificate or
a generated admin key), and needs a ceremony CA or a server certificate. This
project's ceremony initialize request on REST, gRPC and the CLI carries none
of those fields, so no project surface can bring a passphrase system barrier
up by itself; the in-process `quicbaasd init` path is the only one left.

Options:

- (a) Add the secret and admin credential fields to the ceremony initialize
  request on every transport. Changes: new public request fields.
- (b) No change (provisional): the system barrier comes up only in process.

**Provisional: (b).** It adds no public name and changes no behaviour beyond
what question 18 decided.

## 23. The sealed-window table keeps the system barrier init verbs

go-qrdb's sealed-window table still lists `barrier-initialize` and
`shamir-initialize`, and its native REST, gRPC, QUIC and MCP surfaces still
serve them (its service refuses them for the system barrier). This project's
table mirrors go-qrdb's one-for-one.

Options:

- (a) Remove `VerbBarrierInitialize` and `VerbShamirInitialize` from this
  project's table. Changes: two exported names, and the table no longer
  matches go-qrdb's.
- (b) Keep both verbs and drop only the `/api/v1` mirror paths this project
  no longer serves (provisional).

**Provisional: (b).**
