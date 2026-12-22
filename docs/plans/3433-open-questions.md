# #3433 open questions

Questions 1 to 24 are decided. This file holds question 25, which the
implementation of question 24 raised.

## Q24: the node in the production posture (`security.require_authz: true`)

**Status: decided, option (a), with three grants. Done.**

Main's login tests boot the node with `security.require_authz: true`, and
the pinned go-qrdb authorizes every call through the embedded client. Three
in-process flows reached it with no caller and were refused. The owner's
decision: these flows run on the node's own services, as first boot does,
and the node's service principal carries only what each needs.

1. Tenant provisioning's role writes. A new tenant's built-in roles (the
   tenant manager's seeder, `nodeTenantRoleSeeder`), the tenant-admin role
   (go-qrdb's `ProvisionTenant`, given the node's Role service) and the
   check of the admin's roles when the admin is created
   (`nodeRoleCheckStorage`, answering only inside the target tenant) run on
   the node's Role service, as first boot does. No grant: the principal is
   refused role writes. Without a node Role service the IAM adapters serve,
   as before.
2. The WebAuthn store. A ceremony no caller is behind (a passkey invite
   activation, a login) runs on a relying-party instance over the node's own
   stores: the User and user auth-factor services, and the data services
   resolved through the registry the qrdb.v1 data RPCs use, pinned to the
   ceremony's tenant's default database. A ceremony a caller drives runs on
   the embedded client as that caller. No grant. The login factor verifier
   runs the ceremony in the login tenant.
3. The go-xkms module's own host storage. It binds the service principal
   (`WithServiceModuleServiceContext`), which gains `databases:create`,
   `index:create`, `index:query` and `index:scan`: the module's databases
   and the indexes of its DAOs. Its KV calls use the grant the principal
   already held.

Tests: the principal is refused a user read and a role write; it may create
the module's database while an outside caller may not; an outside caller is
refused a role write and a credential record write; the provisioning role
check answers only inside its tenant; a ceremony with a caller never reaches
the node's stores.

## Q25: what remains under `require_authz` after Q24

**Status: cause 2 decided and done. Cause 1 decided, option (a), and not
reachable at the pinned versions: see Q26. The nine tests of cause 1 fail.**

Of the thirteen tests named under Q24, three pass. Ten still fail, for the
two causes below: one of the four `TestTenantProvisioner_*Passkey*` tests,
and the nine tests built on `newOperatorTLSIntegrationNode`.

1. The go-xkms module's PIV login (`/api/v1/auth/login/piv`). The module's
   host composition resolves the certificate's user through
   `auth.NewQRDBUserStore(hc.QRDBClient.Users())`
   (go-xkms `pkg/api/rest/host.go`), the host's embedded client, on a public
   route with no caller, so go-qrdb refuses the lookup and the login answers
   401. go-xkms's own daemon resolves the same lookup on the node's own User
   service (`auth.NewQRDBServiceUserStore`, `pkg/server/server.go`), but the
   module offers the host no option for it, and the service principal, a
   system-tenant identity, cannot read another tenant's users. Every test on
   `newOperatorTLSIntegrationNode` fails here, at the fixture's probe login:
   `TestPIVLogin_CertProvisionedTenantAdminLogsIn`,
   `TestPIVLogin_CertProvisionedTenantAdminTokenCarriesTenant`,
   `TestOperatorTLS_ProvisionedTenantAdminCertReachesLogin`,
   `TestOperatorTLS_ProvisionedTenantAdminLogsInOverTLS`,
   `TestOperatorTLS_UnknownCACertIsNotAccepted`,
   `TestInitializeCA_OperatorCert_ClientCAsTrustOperatorAndPlatform`,
   `TestTenantSAN_ForeignCACertNamingTenantIsRefused`,
   `TestTenantSAN_ForeignCACertNamingNoTenantPasses`,
   `TestTenantSAN_ClusterCACertNamingTenantPasses`.
2. The passkey login after an invite activation.
   `TestTenantProvisioner_InvitedAdminActivatesWithPasskey` activates the
   admin and begins the login; `POST /api/v1/auth/login/finish` answers 401
   because the node's login finish reports `factor not found` before the
   factor verifier is called. The fido2 factor is written at activation
   through the server's attestation recorder, in the tenant. Not traced
   further.

### Decided and done

- **Cause 2, the passkey login after an invite activation: fixed here.**
  Traced with probes on the node's own services, four steps failed in turn:
  1. Activation writes the fido2 factor through the WebAuthn write-through
     (`pkg/iam/webauthn_factor_writethrough.go`, `webAuthnFactorCredential`)
     with the raw credential ID as its credential, in the tenant (`acme`).
     go-qrdb's login finish resolves the factor on the login session's tenant
     by the request's lookup key (go-qrdb `sdk/go/transport/embedded/login.go`,
     `FinishLogin`). The REST login helper merged from main sent the base64url
     text of the ID, the encoding before the bump, so the lookup missed:
     `factor not found`. It now sends the raw ID, as the CLI does.
  2. The session issuer then resolved the account in the system tenant:
     go-qrdb hands it the login request's context, which names no tenant on
     the public route, and the User service places the read by the context's
     tenant. The issuer now binds the verified identity's tenant.
  3. The token's role names (`issuerRoleClient.GetRole`) and 4. its effective
     permissions (`issuerRBACClient.ListPermissions`) ran as the service
     principal, which go-qrdb confines to the system tenant (`self-scope
     permission: identity not in target tenant`). As Q24 decided for the other
     no-caller flows, a no-caller role read by id in a named tenant and a
     tenant subject's permission resolve run on the node's own Role service,
     answering only that tenant's roles. Reads with a caller are unchanged.

  `TestTenantProvisioner_InvitedAdminActivatesWithPasskey` passes.
- **Cause 1, the go-xkms module's PIV login: decided (a), not done.** go-xkms
  v0.69.0-alpha has `rest.HostConfig.CertUserService`, but this server
  composes the module through `NewServiceModule`, whose self-built REST
  surface (go-xkms `pkg/apimodule/module_host.go`, `restServer`) fills
  `HostConfig` from the module's options, and no option sets that field
  (`WithCeremonyUserService` sets `CeremonyUserService` only). Setting it
  would mean building the module's REST server here (`WithRESTServer`, not
  re-exported by the SDK) and copying the module's private host composition.
  The nine tests above still fail at the PIV login.

  **The option go-xkms needs** (checked at v0.69.0-alpha, with the pin taken):
  `func WithCertUserService(resolve func() auth.CertUserResolver) Option` in
  go-xkms `pkg/apimodule`, where `auth` is go-xkms `pkg/auth` and
  `CertUserResolver` is its interface
  `UserByCertThumbprint(ctx, thumbprint) (*qrdbsdk.User, error)`. It is read
  in `(*Module).restServer` (`pkg/apimodule/module_host.go`), which fills
  `rest.HostConfig`: beside `hc.CeremonyUserService = m.ceremonyUserService`,
  `hc.CertUserService = m.certUserService`. The SDK re-exports it beside
  `WithCeremonyUserService` (go-xkms `sdk/go`, the module option set this
  project composes through). This server then passes the embedded node's
  own user service (`Node.UserService`), read at each lookup, as go-xkms's
  daemon does with `auth.NewNodeServiceUserStore`. A go-xkms change follows
  separately; no other supported way sets the field.

### Options (as first written)

- **(a)** go-xkms gives the module host a seam for its certificate user
  store (or resolves it on the node's own User service, as its daemon does),
  and this server wires it. Item 2 is traced separately.
- **(b)** The host hands the module a qrdb client whose user reads with no
  caller run on the node's own User service. go-qrdb's client exposes no
  transport to wrap, so this needs a second embedded transport built here.
- **(c)** No further change until this is decided. The ten tests above fail.

Cause 2 was not an upstream defect; cause 1 is now Q26.

## Q26: go-xkms v0.69.0-alpha needs go-qrdb v0.59.1-alpha

**Status: decided, option (a). The pins are taken; see the table below.**

go-xkms v0.69.0-alpha (and its SDK) requires go-qrdb and its SDK at
v0.59.1-alpha; minimum version selection takes it. The API move was made in
two commits, kept in the history and reverted after them: the CA servicer
answers the two new offline-root methods with go-xkms's operation-not-supported
error; the SDK's prepared and bearer MVCC clients forward `MovePrefix`; the
tenant re-export test adds `QRDBTenantRegistration` and
`QRDBSetTenantRegistrationRequest`; the SDK's `ModuleMCPToolPermissions` alias
goes; the route wrappers stop requiring the MCP permission table. Both modules
then build and vet. What does not follow as an API move:

1. go-qrdb `pkg/api/rest/module_rpc_routes.go` (`registerModuleRPCRoutes`):
   the REST server derives a route from every unary method a module registers
   through `RegisterGRPC`, and panics at construction on one that has no
   `(qrdb.v1.permission)` option and is not in `PublicGRPCMethods()`. 47 unary
   methods in `api/proto` have neither, on purpose: `pkg/api/grpc/authz_mapping.go`
   keeps them refused until a grant is decided (the first is
   `/quicbaas.iam.v1.IAMService/CreateRole`). Every node boot panics, so all of
   `pkg/server` fails. The same derivation adds a REST route and an MCP tool for
   each method that does carry the option.
2. go-qrdb `pkg/api/mcp/auth.go` (`registerPublicTools`,
   `legacyMCPToolPermissioner`): a module's `MCPToolPermissions` table is
   ignored, and a tool registered by hand through `RegisterMCP` is denied
   unless `PublicMCPTools()` lists it; one the old table maps to a data
   permission cannot be listed. Every tool this project's module registers is
   hand-registered, so its MCP surface would answer permission denied.
3. go-xkms's module host has no option for `CertUserService` (Q25, cause 1).

### Options

- **(a)** Take the pin and follow go-qrdb: decide, per method, a permission
  option, a public declaration or no registration for the 47 methods; accept
  the derived REST routes and MCP tools; move the hand-registered MCP tools to
  derived ones (their names change, and the SDK's MCP transport and the CLI
  follow) or declare them public with the module checking each call (opens
  them at go-qrdb's gate). Large, and it changes the public surface.
- **(b)** A go-xkms release on go-qrdb v0.58 with `CertUserService` and a
  module option that sets it (with an SDK re-export), so cause 1 is wired here
  in one place.
- **(c)** Stay on go-xkms v0.67.0-alpha and go-qrdb v0.58.7-alpha until (a) or
  (b) is decided. The nine tests of Q25 cause 1 keep failing.

**Decided: (a).** The project takes go-xkms v0.69.0-alpha and go-qrdb
v0.59.1-alpha and adopts go-qrdb's module model; an unmapped method failing
closed is the intended posture. The earlier provisional (c) is withdrawn.

### Method permissions at the pinned versions

Counted against the services the module registers through `RegisterGRPC`
(`grpcRegistrations`), sixteen unary methods declared no permission and were
not public, all on `IAMService`. The other methods of `iam.proto` with no
option are not derived by go-qrdb and keep their posture: `PEPService/Subscribe`
is a server stream (no REST route or MCP tool is derived from a stream), and
`MFAService` and `FleetRuntime` are served on their own servers, not through
the module.

Rule applied, in order: (i) the grant the same operation takes on its REST
route; (ii) public, only where the REST route is public today; (iii) the
narrowest existing grant of the family. None of the sixteen is opened: each
was refused on every transport before the bump, and stays refused. The
declaration is what go-qrdb needs to build the node; the module refuses each
method after the declared grant passed (`RequestFieldPermissions`, read for
every derived gRPC, REST and MCP entry point), and the legacy gate keeps it
unmapped.

| Method (`quicbaas.iam.v1.IAMService/`) | Declares | Rule | Why it stays refused |
|---|---|---|---|
| CreateRole | tenants:create | (i) POST /api/v1/tenants/{tenant_id}/roles/ | a gRPC grant for role administration awaits an owner decision |
| GetRole | tenants:read | (i) GET /api/v1/tenants/{tenant_id}/roles/{role_id} | as CreateRole |
| UpdateRole | tenants:create | (i) PUT /api/v1/tenants/{tenant_id}/roles/{role_id} | as CreateRole |
| DeleteRole | tenants:delete | (i) DELETE /api/v1/tenants/{tenant_id}/roles/{role_id} | as CreateRole |
| ListRoles | tenants:read | (i) GET /api/v1/tenants/{tenant_id}/roles/ | as CreateRole |
| AssignRole | roles:assign | (i) POST /api/v1/tenants/{tenant_id}/users/{user_id}/roles | role assignment's gRPC grant awaits an owner decision |
| RevokeRole | roles:unassign | (i) DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/roles/{role} | as AssignRole |
| CheckAdminPermission | roles:read | (iii) admin-assignment family, no REST twin | the handler reads the assignment by ID with no tenant check |
| EndImpersonation | users:update | (i) POST /api/v1/admin/impersonation/{session_id}/end | no tenant check in the handler |
| GetActiveImpersonations | users:read | (i) GET /api/v1/admin/users/{user_id}/impersonations | no tenant check in the handler |
| RequestExport | tenants:create | (i) POST /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/export | starts export generation with no further check |
| GetExportStatus | tenants:read | (i) GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/export/{export_id} | no tenant check in the handler |
| GenerateExport | tenants:create | (iii) export family, no REST twin | export generation is refused on every transport |
| CancelDeletion | users:delete | (i) DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion/{deletion_id} | no tenant check in the handler |
| ProcessDeletion | users:delete | (iii) deletion family, no REST twin | erasure processing is refused on every transport |
| GetDeletionStatus | users:read | (i) GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion/{deletion_id} | no tenant check in the handler |

No method is undecided. The seven role methods have since been opened at
their REST twins' grants (see Role methods below); the other nine stay
refused.

### Derived REST routes and MCP tools

go-qrdb v0.59.1 derives, from every unary method of every service the module
registers, a REST route and an MCP tool, under the method's declared
permission (public for a method the module lists in `PublicGRPCMethods`, on
REST only). This project's protos carry no `google.api.http` rule, so each
route is go-qrdb's default, `POST /<package.Service>/<Method>`, and each tool
is named `<package>_<Service>_<Method>` with dots as underscores. go-qrdb
offers no option to suppress either (`registerModuleRPCRoutes` in its
`pkg/api/rest`, `moduleToolRegistrar.RegisterService` in its `pkg/api/mcp`):
a route the module registers itself on the same method and pattern takes
precedence, and no hand-written route here uses the default pattern. The
node's public surface therefore gains one REST route and one MCP tool per
unary method of `grpcRegistrations`; the sixteen refused methods refuse on
them too. No hand-written route is a duplicate of a derived one (none shares
its pattern), so none is removed.

**Module MCP tools (decided (a); status below).** go-qrdb gives a hand-registered tool no
permission and refuses every call to it unless the module declares it public;
the module's permission table is no longer a grant. All of this project's
module tools are hand-registered (`RegisterMCP`, from the registry in
`pkg/api/mcp`), so on the node each answers permission denied; the three that
were identity-gated (`qrdb_health`, `quicbaas_liveness`, `quicbaas_readiness`)
would become anonymous if declared public, which opens what is refused today,
so they are not. Moving a tool onto go-qrdb's model means its callers (the
SDK's MCP transport and the CLI over MCP) call the derived tool of the same
gRPC operation, with the request message's JSON as arguments, instead of the
registry name. That is a rewrite of the SDK MCP transport, tool by tool.
Options: **(a)** move the SDK MCP transport and the CLI to the derived tools,
service by service, and retire the hand-registered tool of each operation
that has a gRPC method; tools with no gRPC method are listed for a decision.
**(b)** go-qrdb accepts a permission for a hand-registered tool again (a
module tool-permission seam). Provisional: the hand-registered tools stay
registered as go-qrdb allows (refused), nothing is declared public, and the
MCP transport against a node is broken for module operations until (a) or
(b).

### Still failing at the pins (unit tier, `pkg/server` only)

- None of the earlier list. The nine tests of Q25 cause one pass at go-xkms
  v0.70.0-alpha: the node passes its own user service to the module's PIV
  certificate lookup (`WithServiceModuleCertUserService`).

Resolved since, each by following the lower layer:

- Cert-mode rollback (four tests). go-qrdb undoes a fresh tenant whose
  provisioning fails inside its first-admin binder: the admin it created,
  then the record, and it retires the id. The provisioner now hands go-qrdb a
  user seam that deletes the admin the run created, so the undo completes
  and nothing is left behind the undone tenant; an undo step that fails is a
  `TenantProvisionRollbackError`. The tests run over go-qrdb's tenant service
  and assert the undo, the retired id's refusal and a retry under a new id.
  A failure after go-qrdb has provisioned (the login factor) still rolls back
  only the call's admin and keeps the tenant.
- OIDC leftover metadata (three tests). go-xkms v0.69 deletes with
  compare-and-delete and replaces a delete-intent marker with
  compare-and-swap; the key-material store inherited both unfenced from the
  replicated store. Both are now fenced like Delete and Put. The tests build
  the states the new order leaves (marker with record and blob; marker and a
  blob with no record) beside the earlier order's record with no blob.
- `TestWithTempServer_StartOpensNoPebbleDatabase`. Not a lower-layer defect:
  go-qrdb picks the node store's engine from its own `Storage.Backend`, read
  as pebble when empty, and the node configuration set only the default
  database's backend. It now sets both.
- EK and AK device identity (three tests): see Q27.

### Role methods

Decided and done: the seven role methods (role administration, AssignRole,
RevokeRole) are mapped to their REST twins' grants and served; each handler
refuses a tenant other than the caller's. The other nine of the table stay
refused.

### Module MCP tools: migration status

Decided: (a). The SDK's MCP transport serves a migrated service through the
gRPC transport's own per-service conversion, run on a client connection
whose unary calls are the node's derived tools: the gRPC transport registers
its dispatcher with `sdk/go/transport/internal/grpcverbs`, and
`sdk/go/transport/mcp/derived_services.go` lists, per migrated service, the
gRPC method each SDK verb calls (which is also what `ToolName` answers). A
service moves by adding its table, removing the transport's hand-named
handler, removing the server's hand-registered tools (registry,
`authz_qrdb.go` entries, their tests, after checking the gRPC servicer's
tests cover what they asserted), and adding the service's descriptor to the
naming contract and a case to the node-level check
(`pkg/server/derived_surface_authz_e2e_test.go`).

Done: the parameter store, agent accounts (`AccountService`), prompt sets
(`PromptService`), the agent catalog (`AgentCatalogService`), attestation
(`AttestationService`), dynamic secrets (`DynamicSecretsService`),
embedding (`EmbeddingService`), messaging (`MessagingService`), object
storage administration (`ObjectStorageAdmin`), the service registry's unary
verbs (`RegistryService`; its watch stays the `quicbaas_registry_watch` long
poll), the service plane (`ServicesService`), projects (`ProjectService`),
RAG query and context building (`RAGService`; the `quicbaas_rag_index_*`
tools have no gRPC method and stay), the scheduler's jobs, remote runs and
placement (`SchedulerService`), SDLC (`SDLCService`), SSH (`SSHService`; the
worker's git signing helper calls the derived export and sign tools, which
the session's `keys:get` and `keys:sign` grants admit as before).

Object storage itself (`ObjectStorageService`) and Ollama stay: the gRPC
transport has no conversion for their verbs, so the SDK has none to run on
the derived tools.

Waiting on the CLI: KMS (KeyManagement) and secrets management. The CLI's
MCP factories (`cmd/quicbaas/factories_mcp_kms.go` and its secrets twin) call
the hand-registered `quicbaas_kms_*` and `quicbaas_secrets_*` tools
directly, including verbs the SDK's clients do not have (encrypt, decrypt,
backend test, key safety), so those tools stay until the CLI moves to the
derived tools or the SDK.

Waiting on a decision: the orchestrator (`OrchestratorService`). A spawned
agent session's identity is granted the permission of the hand-registered
`quicbaas_orchestrator_inference` tool, named in `pkg/iam/agent_cert_identity.go`
and `pkg/orchestration/agent_identity.go`, and the session reaches inference
through that tool. Removing it changes the tool a running agent calls; the
options are (a) migrate the SDK verbs and keep `quicbaas_orchestrator_inference`
as the agent's tool, or (b) migrate all and move the agent sessions to the
derived `Inference` tool. Provisional: neither; the orchestrator stays on its
hand-registered tools (no public name added, no behaviour changed). Its
attention verbs call `SDLCService`'s ListAttention and ResolveAttention,
whose derived tools the node serves; they move with the orchestrator.

Remaining, in this order: vector and its admin (`VectorDB`, `VectorAdmin`),
federation (`FederationService`), session (`SessionService`). For each, the
gRPC transport's verb must call only unary methods of services the module
registers on the node (a streaming verb keeps no MCP tool), which
`TestDerivedServices_CasesCoverEveryVerb` checks.

Session needs a decision before it moves. The SDK's auth verbs ListSessions
and RevokeAllSessions mean the caller's own sessions, and the
`quicbaas_iam_session_list` and `quicbaas_iam_session_revoke_all` tools serve
them that way. The `SessionService` RPCs take a tenant and user ID and, with
no user, act on the whole tenant, so the gRPC transport refuses those two
verbs. Moving MCP to the derived tools would therefore refuse two verbs that
work today. `quicbaas_iam_session_revoke_others` and
`quicbaas_iam_session_touch` have no SDK verb on the gRPC transport. The
options are (a) move GetSession and RevokeSession only and keep the four
caller-scoped tools, (b) give `SessionService` a caller-scoped list and
revoke-all (a proto change, adding public names), or (c) accept the refusal.
Provisional: none; session stays on its hand-registered tools (no public name
added, no behaviour changed).

Federation's SDK verbs are split between the auth client (BeginFederatedLogin,
HandleFederatedCallback, ListProviders, GetProvider) and the IAM handler's
`Federation.*` map, which shares its table with the `grpcOnly` IAM verbs.
Vector has the largest hand-registered surface (its registry, handlers and
admin tools). Neither was started in this slice.

Services the module registers `grpcOnly` or `unixOnly` (Crypto, OCI
registry, IAM, Audit, PEP, policy documents, certificate with its
extensions (CrossSign, Chain, IssueDeviceIdentity), trust, PIV) get no
derived tool on the node's MCP server, so their SDK MCP verbs have none to
move to; each needs a decision (a registration that derives tools, or no
MCP verb), and none is invented here.

The TypeScript SDK (`sdk/typescript`) still calls the removed
`quicbaas_agent_account_*`, `quicbaas_parameter_*`, `prompt_*`,
`quicbaas_agents_*`, `quicbaas_agent_pools_*`, `project_*`, `sdlc_*`,
`quicbaas_sdlc_worker_image*`, `quicbaas_scheduler_*` and the RAG query tools
over MCP; it follows in its own change.

Found while migrating attestation (not changed here): on a node with
RequireAuthz, a user whose only role grants `attestation:verify` is admitted
to the Verifier's list and read methods (ListEndorsements and the reference
values) and then refused by the attestation store, which reads the node's KV
under the caller ("cannot range on kv"), so the call answers 503 on every
transport. The node-level check uses VerifyChain, which reads no store.

Found while migrating the service registry (not changed here): a user whose
only role grants `service_registry:read` is admitted to Resolve and then
refused inside the registry, which reads the node's capabilities under the
caller (`admin:capabilities`), so the call answers 503 on every transport.
The node-level check asserts that answer for the holder, and the precondition
answer of the service plane, which the test node does not run.

Found while migrating the scheduler (not changed here): a user whose only
role grants `placement:read` is admitted to ListNodes and then refused inside
the placement store, which scans the node's KV under the caller ("cannot
range on kv"), so the call answers 500 on REST and MCP alike. The node-level
check uses GetSchedulerStatus; go-qrdb denies the `scheduler` family to the
system tenant, as it does `parameters` and `project`.

Node-level check: written. It boots a network-serving node with
RequireAuthz on and, for a method of every migrated service, asserts that a
user whose only role grants the declared permission is admitted on the
derived REST route (200) and through the SDK verb over MCP, and that a user
with no role is refused on both (403, forbidden). go-qrdb denies the
tenant-only `parameters` family to the system tenant, so that case's callers
belong to a provisioned ordinary tenant.

### Go SDK module unit tests at the pins (`make test-sdk-go`)

Nineteen tests of `sdk/go` and `sdk/go/transport/embedded` fail, the same
way at the slice's base commit as after it (they came with the go-qrdb
v0.59.1 and go-xkms v0.69 moves, not with v0.70 or the MCP migration);
`make test` does not run this module. By cause:

- Admin passkey enrolment on every transport: the embedded FIDO2
  credential store's DAO is built without an index servicer
  ("IndexServicer must not be nil").
- Admin PIV enrolment (five tests): go-xkms's CA refuses a certificate
  request that names no tenant.
- `QRDBData` / `QRDBCreateIfAbsent` over gRPC and Unix with a token: the
  Health probe is refused "bearer token required".
- `TestTenantDEK_EmbeddedRefusesAnotherTenant`,
  `TestTPMPolicy_Embedded_SystemCallerIsNotTenantBound` and the four
  `TestAuthPrincipalByCertificate_*`: tenant resolution in the embedded
  transport ("tenant: not found").
- `TestSecurityBarrier_RoutesThroughEmbeddedTransport`: recovery-key
  generation is PIN-gated with no PIN backend configured.
- `TestSecurityBarrier_QUIC_QuorumFieldsRoundTripOverHTTP3`: it calls
  `BarrierRekeyStart`, which this project does not route (decided: the
  method refuses).

## Q27: direct EK and AK device-identity issuance at go-xkms v0.69

go-xkms issues an EK certificate only from a TPM endorsement intermediate
and only for a request naming the TPM's manufacturer, model, firmware version
and specification (read from a device's endorse-01 request), and signs an AK
certificate only after credential activation against a verified EK
(`BeginAKActivation`, `CompleteAKActivation`). `DeviceIdentityIssuance` carries
none of these, so the direct EK and AK flavours are refused by the real CA.

Options: (a) add the TPM identity fields to the request and an endorsement
intermediate to the node CA's hierarchy, and carry AK activation as a
two-step flow (new public names); (b) route EK and AK issuance through
go-xkms's device enrollment only and retire the direct flavours; (c) keep the
direct flavours and assert go-xkms's refusal.

**Provisional: (c)** (adds no public name, changes no behaviour of this
project). The tests assert the refusals against the real CA.

## Q28: a concurrent provision inside a fresh tenant's binding

A provision of the same id that lands while another call's fresh create is
still binding its first admin finds the tenant record and provisions into it
(go-qrdb's existing-tenant path); when the first call then fails, go-qrdb
undoes the tenant, and the concurrent call's success names a tenant that no
longer exists. Options: (a) the tenant manager hides a tenant whose first
admin is still binding, so the concurrent call waits or is refused; (b)
accept go-qrdb's order. **Provisional: (b)**; the test asserts it.
