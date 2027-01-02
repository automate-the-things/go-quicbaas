// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package grpc

import (
	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// brokerServiceDescs is the canonical list of gRPC service descriptors that the
// QuicBaaS broker registers. The exhaustive guard test
// (TestGRPCPermissions_EveryMethodMapped) iterates this slice and verifies that
// every method in every descriptor is either mapped in grpcMethodPermissions or
// declared public in publicGRPCMethods. Any new service registered by the
// broker MUST be added here.
//
// Services whose methods are intentionally unmapped (RAG, agent runtime) are NOT listed here; they are denied by default-deny and their
// absence from this slice documents that posture explicitly.
//
// The qrdb.v1 composition services (qrdb.v1.QRDBService and
// qrdb.v1.UserAuthFactorService) that quicbaasd registers through
// qrdbsdk.RegisterGRPCService (pkg/server/grpc_qrdb_service.go) do NOT appear
// here: their grpc.ServiceDesc values live in qrdb's generated pb package,
// which quicbaas must not import directly (SDK boundary). Their exhaustive
// guard is TestQRDBGRPCPermissions_EveryRegisteredMethodMapped, which
// enumerates the qrdb.v1 proto service descriptors from the protoregistry.
var brokerServiceDescs = []grpc.ServiceDesc{
	pb.QuicBaaS_ServiceDesc,
	pb.Barrier_ServiceDesc,
	pb.TenantBarrier_ServiceDesc,
	pb.Ceremony_ServiceDesc,
	pb.Login_ServiceDesc,
	pb.KeyManagement_ServiceDesc,
	pb.SecretsManagement_ServiceDesc,
	pb.Crypto_ServiceDesc,
	pb.CertificateService_ServiceDesc,
	pb.TrustService_ServiceDesc,
	pb.AttestationService_ServiceDesc,
	pb.RegistryService_ServiceDesc,
	pb.ServicesService_ServiceDesc,
	pb.FIDO2Service_ServiceDesc,
	pb.PIVService_ServiceDesc,
	pb.TrustedCAService_ServiceDesc,
	pb.VectorDB_ServiceDesc,
	pb.VectorAdmin_ServiceDesc,
	pb.ObjectStorageService_ServiceDesc,
	pb.ObjectStorageAdmin_ServiceDesc,
	pb.ObjectTransferService_ServiceDesc,
	pb.OrchestratorService_ServiceDesc,
	pb.SDLCService_ServiceDesc,
	pb.AgentCatalogService_ServiceDesc,
	pb.PolicyDocumentService_ServiceDesc,
	pb.MessagingService_ServiceDesc,
	pb.SchedulerService_ServiceDesc,
	pb.ParameterStore_ServiceDesc,
	pb.DynamicSecretsService_ServiceDesc,
	pb.ProjectService_ServiceDesc,
	pb.PromptService_ServiceDesc,
	pb.AccountService_ServiceDesc,
	pb.SSHService_ServiceDesc,
	pb.OllamaService_ServiceDesc,
	pb.EmbeddingService_ServiceDesc,
	pb.OCIRegistryService_ServiceDesc,
}

// This file maps gRPC FullMethod names onto qrdb-canonical (resource, action)
// permission tuples. The qrdb policy decision point joins the tuple into the
// registered "resource:action" permission (e.g. "kv:put"); the vocabulary here
// MUST match go-qrdb/pkg/permission/constants.go exactly. It mirrors the REST
// PEP mapping (pkg/api/rest/authz_pep_mapping.go), which established the broker
// resource -> qrdb resource translation (kv, keys, certs, credentials,
// tenant_barrier, users, roles, tenants, ...).
//
// The map is exact-match by FullMethod. A method that has no entry is reported
// unmapped: under RequireAuthz the gRPC authz interceptor is default-deny, so an
// unmapped protected method is denied rather than admitted (there is no
// registered qrdb permission to admit it). This is the same posture the REST PEP
// takes for an unmapped path.
//
// Stage 0.5 maps the broker-only data-plane surfaces that qrdb now registers a
// permission family for (go-qrdb/pkg/permission/broker_dataplane_scope.go):
// object storage (objstore), orchestrator, messaging, scheduler, parameter
// store (parameters), dynamic_secrets, project, ollama. Before Stage 0.5 these
// were unmapped and blanket-denied under RequireAuthz default-deny.
//
// EmbeddingService maps onto qrdb's embedding family exactly as the REST
// /api/v1/embedding rules and the MCP embedding tools do: generation and cache
// invalidation are embedding:embed; provider inspection, default selection and
// cache statistics are embedding:list_models.
//
// Surfaces that the qrdb permission registry still does NOT define a resource
// family for — agent runtime, RAG — remain intentionally absent and
// denied under RequireAuthz default-deny. Granting them requires first
// registering a qrdb permission family for the surface; inventing a name here
// would not resolve against the PDP.

// publicGRPCMethods are reachable without authentication. Health and the login
// ceremony (which authenticates the caller via the mTLS handshake / signature,
// before any bearer token exists) bypass the authz gate entirely.
var publicGRPCMethods = map[string]bool{
	"/quicbaas.v1.QuicBaaS/Health":         true,
	"/quicbaas.v1.QuicBaaS/Login":          true, // legacy unauthenticated login entry point
	"/quicbaas.login.v1.Login/BeginLogin":  true,
	"/quicbaas.login.v1.Login/FinishLogin": true,

	// Public like the /v2 REST routes: the registry gates each request itself.
	"/quicbaas.ociregistry.v1.OCIRegistryService/Exchange": true,

	// FIDO2 authentication ceremony: WebAuthn IS the authentication
	// mechanism — the caller holds no token until FinishAuthentication
	// mints one. This mirrors the pre-auth posture of the REST
	// /api/v1/iam/{tenant}/webauthn/login/{begin,finish} routes
	// (authz_public_routes.go). The registration pair stays GATED
	// (user_authfactors:add) because it binds a new authenticator to a
	// caller-supplied identity.
	"/quicbaas.fido2.v1.FIDO2Service/BeginAuthentication":  true,
	"/quicbaas.fido2.v1.FIDO2Service/FinishAuthentication": true,

	// Invite activation: the one-time invite token is the credential and the
	// invitee holds no account token until activation completes. This mirrors
	// the pre-auth posture of REST's /api/v1/iam/{tenant_id}/invites/{token}
	// routes (preAuthRouteTemplates).
	"/quicbaas.iam.v1.IAMService/GetInvite":           true,
	"/quicbaas.iam.v1.IAMService/ActivateFIDO2Begin":  true,
	"/quicbaas.iam.v1.IAMService/ActivateFIDO2Finish": true,
	"/quicbaas.iam.v1.IAMService/ActivatePIV":         true,

	// Federated login: the external identity provider authenticates the
	// caller, who holds no token until the callback mints one. This mirrors
	// the public REST routes
	// /api/v1/auth/providers/{tenant_id}/{provider_name}/{login,callback}.
	"/quicbaas.iam.v1.FederationService/BeginFederatedLogin":     true,
	"/quicbaas.iam.v1.FederationService/HandleFederatedCallback": true,

	// qrdb.v1 composition surface: Health is a liveness probe that carries no
	// data, matching the public posture of /quicbaas.v1.QuicBaaS/Health. The
	// qrdb SDK's gRPC and Unix transports probe it when building a client
	// (sdk/go/qrdb.go buildQRDBClient), before any token exists.
	"/qrdb.v1.QRDBService/Health": true,
}

// iamServiceRefusedMethods names the quicbaas.iam.v1 methods (every service in
// api/proto/iam/iam.proto) that have no grant and are refused by the
// default-deny gate on purpose (UnmappedMethodError). Each entry names why it
// stays refused. A method is moved out of this list only by mapping it in
// grpcMethodPermissions or making it public in publicGRPCMethods; the
// classification test fails on an iam.proto method that is in none, or more
// than one, of the three lists. Nothing outside the
// tests reads this map: refusal comes from the method being unmapped.
var iamServiceRefusedMethods = map[string]string{
	// Role administration on IAMService.
	"/quicbaas.iam.v1.IAMService/CreateRole": "no gRPC grant is defined for role administration on IAMService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.IAMService/GetRole":    "no gRPC grant is defined for role administration on IAMService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.IAMService/UpdateRole": "no gRPC grant is defined for role administration on IAMService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.IAMService/DeleteRole": "no gRPC grant is defined for role administration on IAMService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.IAMService/ListRoles":  "no gRPC grant is defined for role administration on IAMService; mapping one is a new gRPC capability awaiting an owner decision",

	// Role assignment.
	"/quicbaas.iam.v1.IAMService/AssignRole": "role assignment awaits an owner decision on its grant",
	"/quicbaas.iam.v1.IAMService/RevokeRole": "role assignment awaits an owner decision on its grant",

	// CheckAdminPermission, the parallel admin-assignment engine's check.
	"/quicbaas.iam.v1.IAMService/CheckAdminPermission": "the parallel admin-assignment engine, which the authorization row removes",

	// Impersonation end and list.
	"/quicbaas.iam.v1.IAMService/EndImpersonation":        "the manager confines the session to the caller's tenant; the grant awaits an owner decision",
	"/quicbaas.iam.v1.IAMService/GetActiveImpersonations": "the manager confines the session to the caller's tenant; the grant awaits an owner decision",

	// Refused on every transport.
	"/quicbaas.iam.v1.IAMService/RequestExport":   "refused on every transport by owner decision",
	"/quicbaas.iam.v1.IAMService/GenerateExport":  "refused on every transport by owner decision",
	"/quicbaas.iam.v1.IAMService/ProcessDeletion": "refused on every transport by owner decision",

	// PEPService.
	"/quicbaas.iam.v1.PEPService/Subscribe": "the policy stream has no grant; it stays default-denied",

	// MFAService.
	"/quicbaas.iam.v1.MFAService/BeginEnrollment":     "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/CompleteEnrollment":  "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/CancelEnrollment":    "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/BeginChallenge":      "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/VerifyChallenge":     "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/VerifyCode":          "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/GetStatus":           "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/Disable":             "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/GenerateBackupCodes": "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/VerifyBackupCode":    "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
	"/quicbaas.iam.v1.MFAService/GetBackupCodeStatus": "no gRPC grant is defined for MFAService; mapping one is a new gRPC capability awaiting an owner decision",
}

// methodPermission is a qrdb-canonical (resource, action) tuple.
type methodPermission struct {
	resource string
	action   string
}

// qrdbIdentityGatedMethods marks the qrdb.v1 barrier share-claim methods that
// qrdb's own transport permission maps gate with the permission.IdentityGated
// sentinel: any AUTHENTICATED identity may call, and the HANDLER enforces the
// real credential (registered-officer lookup, mTLS SPKI thumbprint match, and
// nonce signature verification). IdentityGated is deliberately NOT a
// registered qrdb permission, so no platform token can ever carry it in scp.
//
// The quicbaas gRPC PEP enforces exact qrdb parity for these verbs through
// the GRPCValidatorAuthenticator seam (platformtoken.Validator.Validate, the
// scope-free authenticated path): the token is fully validated offline
// (signature / iss / aud / exp + DPoP sender-constraint + per-tenant
// liveness) but NO scp permission is demanded — see authorizeGRPCRequest.
// An anonymous caller is denied Unauthenticated; an authorizer without the
// authenticated seam denies outright (fail closed); every deny is mapped by
// validatorGRPCStatus like any other decision. These methods therefore stay
// OUT of grpcMethodPermissions (mapping them would invent policy qrdb does
// not define) and OUT of publicGRPCMethods (public would drop qrdb's
// authenticated-identity requirement). While the daemon is sealed the
// sealed-window allowlist governs them separately (share claims are
// operationally a sealed-window activity).
//
// The ceremony share-claim verbs (the officer CeremonyBeginClaimShare /
// CeremonyCompleteClaimShare handshake and the custodian
// CeremonyClaimShareBegin / CeremonyClaimShareComplete pair) are NOT in this set
// even though qrdb's transport maps also gate them with IdentityGated: qrdb
// registers dedicated ceremony:claim_share_begin / ceremony:claim_share_complete
// permissions, and quicbaas already maps the identical verbs on its own
// quicbaas.ceremony.v1.Ceremony surface to those permissions, so the qrdb.v1
// mirror carries the same (strictly narrower than qrdb) scope requirement.
// systemTenantOnlyGRPCMethods are the gRPC methods only a system-tenant
// identity may call, whatever permissions a token carries. go-qrdb registers
// the backup permissions as cross-tenant scope: a qrdb backup holds every
// tenant's shard data and a restore rolls back every tenant, so a tenant that
// grants itself backup:read or backup:restore must still be refused.
var systemTenantOnlyGRPCMethods = map[string]struct{}{
	"/qrdb.v1.QRDBService/BackupCreate":  {},
	"/qrdb.v1.QRDBService/BackupList":    {},
	"/qrdb.v1.QRDBService/BackupGet":     {},
	"/qrdb.v1.QRDBService/BackupDelete":  {},
	"/qrdb.v1.QRDBService/BackupRestore": {},
	"/qrdb.v1.QRDBService/BackupVerify":  {},
}

// isSystemTenantOnlyGRPCMethod reports whether fullMethod may only be called
// by a system-tenant identity.
func isSystemTenantOnlyGRPCMethod(fullMethod string) bool {
	if _, ok := systemTenantOnlyGRPCMethods[fullMethod]; ok {
		return true
	}
	_, ok := systemTenantOnlyClusterGRPCMethods[fullMethod]
	return ok
}

// systemTenantOnlyClusterGRPCMethods are the qrdb.v1 cluster membership and
// rebalance RPCs whose permissions go-qrdb's cluster-admin cross scope
// reserves for a system-tenant identity: they change or report on the whole
// cluster, not one tenant. Peers (admin:peers) is deliberately absent, as it
// is from go-qrdb's cross scope.
var systemTenantOnlyClusterGRPCMethods = map[string]struct{}{
	"/qrdb.v1.QRDBService/AddMember":                   {},
	"/qrdb.v1.QRDBService/RemoveMember":                {},
	"/qrdb.v1.QRDBService/GetShardState":               {},
	"/qrdb.v1.QRDBService/RebalanceGetShardStats":      {},
	"/qrdb.v1.QRDBService/RebalanceCreatePlan":         {},
	"/qrdb.v1.QRDBService/RebalanceExecute":            {},
	"/qrdb.v1.QRDBService/RebalanceGetImbalanceReport": {},
}

var qrdbIdentityGatedMethods = map[string]bool{
	"/qrdb.v1.QRDBService/BarrierShareClaimBegin":            true,
	"/qrdb.v1.QRDBService/BarrierShareClaimComplete":         true,
	"/qrdb.v1.QRDBService/BarrierRecoveryShareClaimBegin":    true,
	"/qrdb.v1.QRDBService/BarrierRecoveryShareClaimComplete": true,
}

// providerSettingsPermissions is the further grant a federation provider
// create or update takes for its provisioning, account-linking and
// default-role settings: roles:assign when any of them is set, none
// otherwise.
func providerSettingsPermissions(autoProvision, allowLinking bool, defaultRoles []string) []methodPermission {
	if autoProvision || allowLinking || len(defaultRoles) > 0 {
		return []methodPermission{{"roles", "assign"}}
	}
	return nil
}

// providerRequestPermissions is the further grant a federation provider
// create or update takes for its settings: federation_linking:manage when it
// sets allow_linking, then the roles:assign providerSettingsPermissions asks.
func providerRequestPermissions(autoProvision, allowLinking bool, defaultRoles []string) []methodPermission {
	perms := providerSettingsPermissions(autoProvision, allowLinking, defaultRoles)
	if allowLinking {
		return append([]methodPermission{federationLinkingPermission}, perms...)
	}
	return perms
}

// federationLinkingPermission is federation_linking:manage
// (permission.FederationLinkingManage), the permission a request needs to
// turn federated account linking on.
var federationLinkingPermission = methodPermission{"federation_linking", "manage"}

// RequestFieldPermissions returns the further "resource:action" permissions
// req's own fields demand for fullMethod (grpcArgumentPermissions), on top of
// the method's own grant. ok is false when fullMethod has no entry. A non-nil
// error means req is not the type the entry reads; the caller refuses the call.
// The unified server's module (pkg/apimodule) applies the same table the
// legacy interceptor does (authorizeGRPCArguments).
func RequestFieldPermissions(fullMethod string, req interface{}) (perms []string, ok bool, err error) {
	if _, ok := grpcArgumentPermissions[fullMethod]; !ok {
		return nil, false, nil
	}
	perms, err = grpcArgumentPermissionsFor(fullMethod, req)
	if err != nil {
		return nil, true, err
	}
	return perms, true, nil
}

// grpcMethodPermissions maps each protected gRPC FullMethod to the qrdb-canonical
// permission it requires. Every value is a registered qrdb permission (the join
// resource:action exists in go-qrdb/pkg/permission/constants.go).
var grpcMethodPermissions = map[string]methodPermission{
	// ---- quicbaas.v1.QuicBaaS: KV ----
	"/quicbaas.v1.QuicBaaS/Get":            {"kv", "get"},
	"/quicbaas.v1.QuicBaaS/List":           {"kv", "list"},
	"/quicbaas.v1.QuicBaaS/Query":          {"kv", "range"},
	"/quicbaas.v1.QuicBaaS/ScanIndex":      {"index", "scan"},
	"/quicbaas.v1.QuicBaaS/Put":            {"kv", "put"},
	"/quicbaas.v1.QuicBaaS/Delete":         {"kv", "delete"},
	"/quicbaas.v1.QuicBaaS/BatchGet":       {"batch", "execute"},
	"/quicbaas.v1.QuicBaaS/BatchPut":       {"batch", "execute"},
	"/quicbaas.v1.QuicBaaS/BatchDelete":    {"batch", "execute"},
	"/quicbaas.v1.QuicBaaS/BatchExecute":   {"batch", "execute"},
	"/quicbaas.v1.QuicBaaS/StreamBatchPut": {"batch", "execute"},
	"/quicbaas.v1.QuicBaaS/Transaction":    {"transaction", "execute"},
	"/quicbaas.v1.QuicBaaS/Watch":          {"watch", "watch"},

	// ---- quicbaas.v1.QuicBaaS: cluster admin ----
	"/quicbaas.v1.QuicBaaS/ClusterStatus":        {"admin", "status"},
	"/quicbaas.v1.QuicBaaS/GetLeader":            {"admin", "status"},
	"/quicbaas.v1.QuicBaaS/ListEntityTypes":      {"admin", "status"},
	"/quicbaas.v1.QuicBaaS/AddNode":              {"admin", "add_member"},
	"/quicbaas.v1.QuicBaaS/RemoveNode":           {"admin", "remove_member"},
	"/quicbaas.v1.QuicBaaS/CreateShard":          {"admin", "start_shard"},
	"/quicbaas.v1.QuicBaaS/RebalanceCluster":     {"rebalance", "execute"},
	"/quicbaas.v1.QuicBaaS/GetRebalanceProgress": {"rebalance", "report"},
	"/quicbaas.v1.QuicBaaS/MigrateData":          {"admin", "drain"},
	"/quicbaas.v1.QuicBaaS/GetMigrationProgress": {"admin", "status"},
	"/quicbaas.v1.QuicBaaS/ReplaceNode":          {"admin", "add_member"},
	"/quicbaas.v1.QuicBaaS/UpgradeNode":          {"admin", "drain"},
	"/quicbaas.v1.QuicBaaS/GetUpgradeStatus":     {"admin", "status"},

	// ---- quicbaas.v1.QuicBaaS: cache ----
	"/quicbaas.v1.QuicBaaS/GetCacheStats":  {"admin", "status"},
	"/quicbaas.v1.QuicBaaS/GetCacheConfig": {"admin", "status"},
	// The cache is one store every tenant shares, so its flush and its config
	// update are cross-tenant operations on shared state: the Security
	// Officer's alone (permission.SharedStateManage, #1656, #3156).
	"/quicbaas.v1.QuicBaaS/ClearCache":        {"shared_state", "manage"},
	"/quicbaas.v1.QuicBaaS/UpdateCacheConfig": {"shared_state", "manage"},

	// ---- quicbaas.v1.QuicBaaS: backup ----
	"/quicbaas.v1.QuicBaaS/CreateBackup":  {"backup", "create"},
	"/quicbaas.v1.QuicBaaS/ListBackups":   {"backup", "list"},
	"/quicbaas.v1.QuicBaaS/DeleteBackup":  {"backup", "delete"},
	"/quicbaas.v1.QuicBaaS/RestoreBackup": {"backup", "restore"},
	"/quicbaas.v1.QuicBaaS/VerifyBackup":  {"backup", "verify"},

	// ---- quicbaas.v1.QuicBaaS: role management ----
	"/quicbaas.v1.QuicBaaS/CreateRole": {"roles", "create"},
	"/quicbaas.v1.QuicBaaS/DeleteRole": {"roles", "delete"},
	"/quicbaas.v1.QuicBaaS/ListRoles":  {"roles", "list"},
	"/quicbaas.v1.QuicBaaS/AssignRole": {"roles", "assign"},
	"/quicbaas.v1.QuicBaaS/RevokeRole": {"roles", "unassign"},

	// ---- quicbaas.iam.v1.IAMService: WebAuthn credential administration ----
	//
	// IAMService is absent from brokerServiceDescs, so a method of it that is
	// not mapped in this table is denied wholesale under RequireAuthz. The
	// methods mapped are ApproveUser, CreateUser, UpdateUser, GetUser,
	// GetUserByUsername, the WebAuthn credential verbs here, ReconcileRoles,
	// and the tenant verbs (CreateTenant, GetTenant, ListTenants, UpdateTenant,
	// DeleteTenant, ProvisionTenant) below. Mapping the WebAuthn verbs does not
	// carve an exception into that posture — it is the minimum needed for the
	// surface to exist.
	// They are the operator's ONLY recovery path for a WebAuthn credential
	// stranded by a deleted user (go-quicbaas#273): the credential blocks its
	// email from ever registering an authenticator again, and every other way
	// of clearing it was removed with the ceremony-only surface. Left unmapped
	// the verbs would reach the server and be denied at the gate — wiring that
	// looks present and is dead, which is worse than not shipping it.
	//
	// The grants are the qrdb user-admin families the same verbs already
	// require on the MCP plane (pkg/api/mcp/authz_qrdb.go): read to see what
	// is stored, delete to remove it. Nothing new is granted — a caller needs
	// exactly the user-admin rights it would need to delete the user outright.
	//
	// FederationService (provider and account-link management) and
	// SessionService are registered from api/proto/iam alongside IAMService,
	// also outside brokerServiceDescs; they are mapped below by REST parity,
	// each taking the grant its REST twin requires (go-quicbaas#1624).
	//
	// A method is mapped only by REST parity, taking exactly its REST twin's
	// grant; every other IAMService method stays unmapped and default-denied.
	// GenerateExport and ProcessDeletion stay unmapped by owner ruling: export
	// generation and erasure processing are refused on every transport.
	// RequestExport stays unmapped with them: the request starts export
	// generation in the background with no further check.
	// CheckAdminPermission, EndImpersonation and GetActiveImpersonations stay
	// unmapped pending an owner decision.
	// AssignRole and RevokeRole stay unmapped pending the owner's ruling on
	// their grant. UpdateUser is mapped below; requireUserUpdateArguments
	// adds roles:assign/unassign for a role list, users:enable/disable for a
	// lifecycle and tenants:create for an email or auth-method change.
	// Mirrors REST POST /api/v1/iam/users/{user_id}/approve (users:enable).
	"/quicbaas.iam.v1.IAMService/ApproveUser": {"users", "enable"},
	// User create and update take the grants their REST twins require
	// (POST and PUT /api/v1/iam/users), so the roles:assign argument check
	// in authz_interceptor.go is reached on a write that carries roles
	// (go-quicbaas#2064).
	"/quicbaas.iam.v1.IAMService/CreateUser": {"users", "create"},
	"/quicbaas.iam.v1.IAMService/UpdateUser": {"users", "update"},
	// Mirror QRDBService GetUser/GetUserByUsername (users:read).
	"/quicbaas.iam.v1.IAMService/GetUser":           {"users", "read"},
	"/quicbaas.iam.v1.IAMService/GetUserByUsername": {"users", "read"},
	// Listing a user's role bindings is a user read; adding and removing one
	// take the REST routes' roles:assign and roles:unassign (docs/SPEC.md
	// go-sdk: all six transports).
	"/quicbaas.iam.v1.IAMService/ListUserRoleBindings":  {"users", "read"},
	"/quicbaas.iam.v1.IAMService/AddUserRoleBinding":    {"roles", "assign"},
	"/quicbaas.iam.v1.IAMService/RemoveUserRoleBinding": {"roles", "unassign"},
	// Mirror QRDBService ListUsers (users:list).
	"/quicbaas.iam.v1.IAMService/ListUsers": {"users", "list"},
	// Mirror QRDBService DeleteUser (users:delete).
	"/quicbaas.iam.v1.IAMService/DeleteUser":                {"users", "delete"},
	"/quicbaas.iam.v1.IAMService/ListWebAuthnCredentials":   {"users", "read"},
	"/quicbaas.iam.v1.IAMService/DeleteWebAuthnCredential":  {"users", "delete"},
	"/quicbaas.iam.v1.IAMService/DeleteWebAuthnCredentials": {"users", "delete"},

	// ---- quicbaas.iam.v1.AuditService ----
	// The same permissions REST and MCP require for these verbs (#1751):
	// GET /api/v1/iam/audit (audit:query), GET /api/v1/iam/audit/{id}
	// (audit:read) and POST /api/v1/iam/audit (audit_events:record).
	"/quicbaas.iam.v1.AuditService/QueryAuditEvents": {"audit", "query"},
	"/quicbaas.iam.v1.AuditService/GetAuditEvent":    {"audit", "read"},
	"/quicbaas.iam.v1.AuditService/RecordAuditEvent": {"audit_events", "record"},

	// ---- quicbaas.iam.v1.IAMService: built-in role reconciliation ----
	//
	// ReconcileRoles takes the role-create family rather than a verb of its
	// own. A dedicated roles:reconcile would be absent from every role seeded
	// before it existed, so nobody would hold the grant needed to repair that
	// exact absence — the drift the verb exists to fix would lock out its own
	// remedy (go-qrdb's stated guidance on go-quicbaas#573). Reusing
	// roles:create grants nothing new: a caller able to define a role is
	// already able to set the permission sets this converges.
	"/quicbaas.iam.v1.IAMService/ReconcileRoles": {"roles", "create"},

	// ---- quicbaas.iam.v1.IAMService: control-plane tenant provisioning ----
	//
	// ProvisionTenant creates a tenant and its first admin, so it takes the
	// tenant-create family, the same grant REST's
	// POST /api/v1/tenants/{tenant_id}/provision requires (go-quicbaas#358).
	"/quicbaas.iam.v1.IAMService/ProvisionTenant": {"tenants", "create"},
	// The tenant CRUD verbs the CLI calls over gRPC take their REST twin's
	// grant (pkg/api/rest/routes_permissions_generated.go): POST
	// /api/v1/tenants/ tenants:create, GET /api/v1/tenants/{tenant_id}
	// tenants:read, GET /api/v1/tenants/ tenants:list, PUT
	// /api/v1/tenants/{tenant_id} tenants:create, DELETE
	// /api/v1/tenants/{tenant_id} tenants:delete.
	"/quicbaas.iam.v1.IAMService/CreateTenant": {"tenants", "create"},
	"/quicbaas.iam.v1.IAMService/GetTenant":    {"tenants", "read"},
	"/quicbaas.iam.v1.IAMService/ListTenants":  {"tenants", "list"},
	"/quicbaas.iam.v1.IAMService/UpdateTenant": {"tenants", "create"},
	"/quicbaas.iam.v1.IAMService/DeleteTenant": {"tenants", "delete"},

	// ---- IAMService apps, policies, impersonation, gdpr ----
	//
	// By owner ruling each takes exactly its REST route's grant
	// (pkg/api/rest/routes_permissions_generated.go), nothing wider. Paths
	// under .../ are /api/v1/tenants/{tenant_id}/.

	// Mirrors REST POST .../apps/ (tenants:create).
	"/quicbaas.iam.v1.IAMService/RegisterApp": {"tenants", "create"},
	// Mirrors REST GET .../apps/{client_id} (tenants:read).
	"/quicbaas.iam.v1.IAMService/GetApp": {"tenants", "read"},
	// Mirrors REST GET .../apps/ (tenants:read).
	"/quicbaas.iam.v1.IAMService/ListApps": {"tenants", "read"},
	// Mirrors REST PUT .../apps/{client_id} (tenants:create).
	"/quicbaas.iam.v1.IAMService/UpdateApp": {"tenants", "create"},
	// Mirrors REST DELETE .../apps/{client_id} (tenants:delete).
	"/quicbaas.iam.v1.IAMService/DeleteApp": {"tenants", "delete"},
	// Mirrors REST POST .../apps/{client_id}/rotate-secret (tenants:create).
	"/quicbaas.iam.v1.IAMService/RotateAppSecret": {"tenants", "create"},

	// Mirrors REST POST .../policies/ (tenants:create).
	"/quicbaas.iam.v1.IAMService/CreatePolicy": {"tenants", "create"},
	// Mirrors REST GET .../policies/{policy_name} (tenants:read).
	"/quicbaas.iam.v1.IAMService/GetPolicy": {"tenants", "read"},
	// Mirrors REST GET .../policies/ (tenants:read).
	"/quicbaas.iam.v1.IAMService/ListPolicies": {"tenants", "read"},
	// Mirrors REST PUT .../policies/{policy_name} (tenants:create).
	"/quicbaas.iam.v1.IAMService/UpdatePolicy": {"tenants", "create"},
	// Mirrors REST DELETE .../policies/{policy_name} (tenants:delete).
	"/quicbaas.iam.v1.IAMService/DeletePolicy": {"tenants", "delete"},
	// Mirrors REST POST .../policies/test (tenants:create).
	"/quicbaas.iam.v1.IAMService/TestPolicy": {"tenants", "create"},
	// Mirrors REST POST .../policies/validate (tenants:create).
	"/quicbaas.iam.v1.IAMService/ValidatePolicy": {"tenants", "create"},

	// Mirrors REST POST /api/v1/admin/impersonation/start (users:update).
	"/quicbaas.iam.v1.IAMService/StartImpersonation": {"users", "update"},

	// Mirrors REST POST /api/v1/admin/assignments/ (roles:assign).
	"/quicbaas.iam.v1.IAMService/CreateAdminAssignment": {"roles", "assign"},
	// Mirrors REST GET /api/v1/admin/assignments/{assignment_id} (roles:read).
	"/quicbaas.iam.v1.IAMService/GetAdminAssignment": {"roles", "read"},
	// Mirrors REST PUT /api/v1/admin/assignments/{assignment_id} (roles:assign).
	"/quicbaas.iam.v1.IAMService/UpdateAdminAssignment": {"roles", "assign"},
	// Mirrors REST DELETE /api/v1/admin/assignments/{assignment_id} (roles:unassign).
	"/quicbaas.iam.v1.IAMService/DeleteAdminAssignment": {"roles", "unassign"},
	// Mirrors REST GET /api/v1/admin/assignments/ (roles:list).
	"/quicbaas.iam.v1.IAMService/ListAdminAssignments": {"roles", "list"},

	// Mirrors REST POST .../users/{user_id}/gdpr/consent (users:update).
	"/quicbaas.iam.v1.IAMService/GrantConsent": {"users", "update"},
	// Mirrors REST PUT .../users/{user_id}/gdpr/consent/{purpose}/withdraw (users:update).
	"/quicbaas.iam.v1.IAMService/WithdrawConsent": {"users", "update"},
	// Mirrors REST GET .../users/{user_id}/gdpr/consent/{purpose} (users:read).
	"/quicbaas.iam.v1.IAMService/GetConsent": {"users", "read"},
	// Mirrors REST GET .../users/{user_id}/gdpr/consents (users:read).
	"/quicbaas.iam.v1.IAMService/ListUserConsents": {"users", "read"},

	// Mirrors REST POST .../users/{user_id}/gdpr/deletion (users:delete).
	"/quicbaas.iam.v1.IAMService/RequestDeletion": {"users", "delete"},

	// Mirrors REST GET .../users/{user_id}/gdpr/export/{export_id} (tenants:read).
	"/quicbaas.iam.v1.IAMService/GetExportStatus": {"tenants", "read"},

	// Mirrors REST DELETE .../users/{user_id}/gdpr/deletion/{deletion_id} (users:delete).
	"/quicbaas.iam.v1.IAMService/CancelDeletion": {"users", "delete"},

	// Mirrors REST GET .../users/{user_id}/gdpr/deletion/{deletion_id} (users:read).
	"/quicbaas.iam.v1.IAMService/GetDeletionStatus": {"users", "read"},

	// ---- quicbaas.iam.v1.FederationService: providers and account links ----
	//
	// Each RPC takes the grant its REST twin requires (go-quicbaas#1624).
	// BeginFederatedLogin and HandleFederatedCallback are public
	// (publicGRPCMethods) and carry no grant.
	//
	// POST /api/v1/tenants/{tenant_id}/providers/ — a request setting
	// provisioning, account linking or default roles also takes
	// roles:assign (grpcArgumentPermissions).
	"/quicbaas.iam.v1.FederationService/CreateProvider": {"tenants", "create"},
	// GET /api/v1/tenants/{tenant_id}/providers/{provider_id}
	"/quicbaas.iam.v1.FederationService/GetProvider": {"tenants", "read"},
	// GET /api/v1/tenants/{tenant_id}/providers/
	"/quicbaas.iam.v1.FederationService/ListProviders": {"tenants", "read"},
	// PUT /api/v1/tenants/{tenant_id}/providers/{provider_id} — REST gates the
	// update with tenants:create, and gRPC mirrors it. A request setting
	// provisioning, account linking or default roles also takes roles:assign
	// (grpcArgumentPermissions). An update that rebinds a stored provider
	// which grants roles or has linked accounts also takes roles:assign,
	// decided by the handler from stored state
	// (FederationServer.requireProviderRebindGrant).
	"/quicbaas.iam.v1.FederationService/UpdateProvider": {"tenants", "create"},
	// DELETE /api/v1/tenants/{tenant_id}/providers/{provider_id} — deleting a
	// provider that has linked accounts removes those links and also takes
	// roles:assign, decided from stored state by the federation manager
	// with the grant checker the interceptor binds.
	"/quicbaas.iam.v1.FederationService/DeleteProvider": {"tenants", "delete"},
	// An account link is a user credential (it lets an external identity log
	// in as the user). Reading and removing a link take users:* grants
	// (go-quicbaas#341), but creating one is a credential-administration act:
	// it takes its own grant, which only administrators hold, so a
	// user-profile editor cannot attach a foreign credential to an account
	// (go-quicbaas#1665).
	//
	// POST /api/v1/tenants/{tenant_id}/users/{user_id}/links/
	"/quicbaas.iam.v1.FederationService/LinkAccount": {"federation", "link"},
	// GET /api/v1/tenants/{tenant_id}/users/{user_id}/links/
	"/quicbaas.iam.v1.FederationService/GetUserLinks": {"users", "read"},
	// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/links/{provider_id}
	// Removing a federated sign-in is a credential change. REST's route grant
	// is users:update and its handler admits the verified account owner, then
	// asks main's tenant-admin delete grant (tenants:delete) for another
	// user's link, so a user-profile editor (users:update) is still refused.
	// gRPC has no verified-self exemption (as for UpdateUser's credential
	// fields), so the method asks tenants:delete outright.
	"/quicbaas.iam.v1.FederationService/UnlinkAccount": {"tenants", "delete"},

	// ---- quicbaas.iam.v1.SessionService ----
	//
	// Each RPC takes the grant its REST twin requires (go-quicbaas#1624).
	//
	// GET /api/v1/iam/sessions
	"/quicbaas.iam.v1.SessionService/ListSessions": {"users", "read"},
	// GET /api/v1/iam/sessions/{id}
	"/quicbaas.iam.v1.SessionService/GetSession": {"users", "read"},
	// DELETE /api/v1/iam/sessions/{id}
	"/quicbaas.iam.v1.SessionService/RevokeSession": {"users", "update"},
	// DELETE /api/v1/iam/sessions
	"/quicbaas.iam.v1.SessionService/RevokeAllSessions": {"users", "update"},
	// POST /api/v1/iam/sessions/revoke-others
	"/quicbaas.iam.v1.SessionService/RevokeOtherSessions": {"users", "update"},

	// ---- quicbaas.iam.v1.PEPService ----
	//
	// Each RPC takes the grant its REST twin requires. Subscribe stays
	// unmapped, so it is default-denied on the node.
	//
	// POST /api/v1/iam/check
	"/quicbaas.iam.v1.PEPService/Check": {"permissions", "resolve"},
	// POST /api/v1/iam/check/batch
	"/quicbaas.iam.v1.PEPService/CheckBatch": {"permissions", "resolve"},

	// ---- quicbaas.v1.QuicBaaS: auth (token lifecycle) ----
	"/quicbaas.v1.QuicBaaS/Logout":        {"user_authfactors", "login"},
	"/quicbaas.v1.QuicBaaS/RefreshToken":  {"user_authfactors", "login"},
	"/quicbaas.v1.QuicBaaS/ValidateToken": {"user_authfactors", "login"},
	// IntrospectToken is RFC 7662 introspection for a resource server. REST's
	// /oauth2/introspect refuses an unauthenticated caller; here the auth
	// interceptor does, before this grant is checked.
	"/quicbaas.v1.QuicBaaS/IntrospectToken": {"user_authfactors", "login"},

	// ---- quicbaas.v1.QuicBaaS: time-series ----
	"/quicbaas.v1.QuicBaaS/Aggregate":            {"timeseries", "aggregate"},
	"/quicbaas.v1.QuicBaaS/TimeSeriesQuery":      {"timeseries", "query"},
	"/quicbaas.v1.QuicBaaS/TSQuery":              {"timeseries", "query"},
	"/quicbaas.v1.QuicBaaS/TSGetRetentionPolicy": {"timeseries", "get_retention"},
	"/quicbaas.v1.QuicBaaS/TSListMetrics":        {"timeseries", "list_metrics"},
	"/quicbaas.v1.QuicBaaS/TSWritePoint":         {"timeseries", "write_point"},
	"/quicbaas.v1.QuicBaaS/TSWriteBatch":         {"timeseries", "write_batch"},
	"/quicbaas.v1.QuicBaaS/TSSetRetentionPolicy": {"timeseries", "set_retention"},
	"/quicbaas.v1.QuicBaaS/TSDeleteSeries":       {"timeseries", "delete_series"},

	// ---- quicbaas.kms.v1.KeyManagement (cryptographic keys) ----
	"/quicbaas.kms.v1.KeyManagement/GenerateKey":             {"keys", "create"},
	"/quicbaas.kms.v1.KeyManagement/ImportKey":               {"keys", "import"},
	"/quicbaas.kms.v1.KeyManagement/ExportKey":               {"keys", "export"},
	"/quicbaas.kms.v1.KeyManagement/UnwrapKey":               {"keys", "unwrap"},
	"/quicbaas.kms.v1.KeyManagement/GetKey":                  {"keys", "get"},
	"/quicbaas.kms.v1.KeyManagement/GetPublicKey":            {"keys", "get"},
	"/quicbaas.kms.v1.KeyManagement/GetKeyMetadata":          {"keys", "get"},
	"/quicbaas.kms.v1.KeyManagement/GetKeyPolicy":            {"keys", "get"},
	"/quicbaas.kms.v1.KeyManagement/GetSupportedAlgorithms":  {"keys", "list"},
	"/quicbaas.kms.v1.KeyManagement/ListKeys":                {"keys", "list"},
	"/quicbaas.kms.v1.KeyManagement/ListKeyVersions":         {"keys", "list"},
	"/quicbaas.kms.v1.KeyManagement/RotateKey":               {"keys", "rotate"},
	"/quicbaas.kms.v1.KeyManagement/DeleteKey":               {"keys", "delete"},
	"/quicbaas.kms.v1.KeyManagement/DeleteKeyPolicy":         {"keys", "delete"},
	"/quicbaas.kms.v1.KeyManagement/RevokeKey":               {"keys", "delete"},
	"/quicbaas.kms.v1.KeyManagement/SetKeyPolicy":            {"keys", "rotate"},
	"/quicbaas.kms.v1.KeyManagement/SetKeySafety":            {"keys", "rotate"},
	"/quicbaas.kms.v1.KeyManagement/ClearKeySafety":          {"keys", "rotate"},
	"/quicbaas.kms.v1.KeyManagement/UpdateKeyMetadata":       {"keys", "rotate"},
	"/quicbaas.kms.v1.KeyManagement/UpdateKeyStatus":         {"keys", "rotate"},
	"/quicbaas.kms.v1.KeyManagement/SetKeyRotationPolicy":    {"keys", "rotate"},
	"/quicbaas.kms.v1.KeyManagement/GetKeyRotationPolicy":    {"keys", "get"},
	"/quicbaas.kms.v1.KeyManagement/DeleteKeyRotationPolicy": {"keys", "delete"},
	"/quicbaas.kms.v1.KeyManagement/SafetyCheck":             {"keys", "get"},
	"/quicbaas.kms.v1.KeyManagement/SafetyReport":            {"keys", "get"},
	"/quicbaas.kms.v1.KeyManagement/BackendStatus":           {"backends", "read"},
	"/quicbaas.kms.v1.KeyManagement/BackendTest":             {"backends", "read"},

	// ---- quicbaas.kms.v1.Crypto ----
	"/quicbaas.kms.v1.Crypto/Encrypt":                {"keys", "encrypt"},
	"/quicbaas.kms.v1.Crypto/EncryptBatch":           {"keys", "encrypt"},
	"/quicbaas.kms.v1.Crypto/Decrypt":                {"keys", "decrypt"},
	"/quicbaas.kms.v1.Crypto/DecryptBatch":           {"keys", "decrypt"},
	"/quicbaas.kms.v1.Crypto/Sign":                   {"keys", "sign"},
	"/quicbaas.kms.v1.Crypto/Verify":                 {"keys", "verify"},
	"/quicbaas.kms.v1.Crypto/Rewrap":                 {"keys", "unwrap"},
	"/quicbaas.kms.v1.Crypto/GenerateDataKey":        {"keys", "derive"},
	"/quicbaas.kms.v1.Crypto/GenerateWrappedDataKey": {"keys", "wrap"},
	"/quicbaas.kms.v1.Crypto/GenerateHMAC":           {"keys", "sign"},
	"/quicbaas.kms.v1.Crypto/VerifyHMAC":             {"keys", "verify"},
	"/quicbaas.kms.v1.Crypto/Hash":                   {"keys", "sign"},
	"/quicbaas.kms.v1.Crypto/GenerateRandom":         {"keys", "derive"},

	// ---- quicbaas.kms.v1.SecretsManagement (the tenant secret vault) ----
	//
	// This surface carries qrdb's secrets:read / secrets:write / secrets:delete
	// / secrets:list family (go-qrdb/pkg/permission/broker_scope.go), NOT
	// credentials:*. The two families guard different stores: credentials:* is
	// qrdb's named-credential store, which has no tenant namespacing at all and
	// is therefore registered ScopeCross — system tenant only — while every RPC
	// below reads or writes under the CALLER's tenant
	// (pkg/service/secrets_tenant.go secretsTenantScopedID). Under credentials:*
	// qrdb's RBAC cross-scope rule denied every tenant identity, so the whole
	// tenant-facing vault was unreachable over gRPC and the Unix socket while
	// the grant sat unusable on the tenant Admin role (go-quicbaas#534).
	//
	// The action split matches the REST route table entry for entry
	// (pkg/api/rest/routes_permissions_generated.go, the eight /api/v1/secrets
	// routes) so one operation needs one grant whichever transport carries it:
	// list is the names-only enumeration, read is anything that returns secret
	// material or its metadata (including a version listing and a prefix or
	// watch fetch, which return values), write is every mutation — store,
	// generate-on-first-access, rotate, rollback, status, rotation policy — and
	// delete is removal. The rotation-policy verbs have no REST route of their
	// own; they take read/write of the policy sub-resource on the same family.
	//
	// pkg/api/mcp/authz_qrdb.go maps the MCP twin of every verb below and
	// TestSecretsVaultGRPCPermissions pins this block; the proto annotations in
	// api/proto/kms.proto are the second gRPC enforcement point and are pinned
	// to this table by TestGRPCPermissions_ProtoOptionMatchesAuthzMapping.
	"/quicbaas.kms.v1.SecretsManagement/StoreSecret":          {"secrets", "write"},
	"/quicbaas.kms.v1.SecretsManagement/GetSecret":            {"secrets", "read"},
	"/quicbaas.kms.v1.SecretsManagement/ListSecrets":          {"secrets", "list"},
	"/quicbaas.kms.v1.SecretsManagement/DeleteSecret":         {"secrets", "delete"},
	"/quicbaas.kms.v1.SecretsManagement/RotateSecret":         {"secrets", "write"},
	"/quicbaas.kms.v1.SecretsManagement/ListSecretVersions":   {"secrets", "read"},
	"/quicbaas.kms.v1.SecretsManagement/GetSecretVersion":     {"secrets", "read"},
	"/quicbaas.kms.v1.SecretsManagement/RollbackSecret":       {"secrets", "write"},
	"/quicbaas.kms.v1.SecretsManagement/SetRotationPolicy":    {"secrets", "write"},
	"/quicbaas.kms.v1.SecretsManagement/GetRotationPolicy":    {"secrets", "read"},
	"/quicbaas.kms.v1.SecretsManagement/GetSecretsByPrefix":   {"secrets", "read"},
	"/quicbaas.kms.v1.SecretsManagement/UpdateSecretStatus":   {"secrets", "write"},
	"/quicbaas.kms.v1.SecretsManagement/WatchSecretsByPrefix": {"secrets", "read"},
	"/quicbaas.kms.v1.SecretsManagement/EnsureSecret":         {"secrets", "write"},

	// ---- quicbaas.certificate.v1.CertificateService ----
	"/quicbaas.certificate.v1.CertificateService/IssueCertificate":  {"certs", "generate"},
	"/quicbaas.certificate.v1.CertificateService/SignCSR":           {"certs", "generate"},
	"/quicbaas.certificate.v1.CertificateService/RevokeCertificate": {"certs", "revoke"},
	"/quicbaas.certificate.v1.CertificateService/VerifyCertificate": {"certs", "read"},
	"/quicbaas.certificate.v1.CertificateService/GetCACertificate":  {"certs", "read"},
	"/quicbaas.certificate.v1.CertificateService/GetTLSConfig":      {"certs", "read"},

	// Certificate extension verbs (server_certificate_extensions.go).
	//
	// CrossSign mints a CA certificate: it re-certifies a foreign ROOT's
	// subject and public key with basicConstraints CA:TRUE. qrdb states the
	// boundary explicitly — "Holding certs:generate must not imply the
	// authority to mint a new signing CA" (go-qrdb/pkg/permission/
	// acme_admin_scope.go) — so it authorizes with ca:create.
	//
	// Chain runs the CA's Authority Information Access walk, which fetches
	// issuer certificates over the network and imports them into the CA
	// certificate store. That is the same mutation TrustService/AutoImportAIA
	// performs, so it carries the same write-strength verb; mapping it to
	// certs:read would let a read-only principal drive the importer.
	//
	// IssueDeviceIdentity mints TCG EK / AK / IEEE 802.1AR IDevID
	// certificates. Those are END-ENTITY certificates, so they stay in the
	// leaf-issuance family: certs:generate.
	"/quicbaas.certificate.v1.CertificateService/CrossSign": {"ca", "create"},
	// Chain's AIA walk fetches and imports issuer certificates, the mutation
	// TrustService/AutoImportAIA performs, so it takes the same trust:write.
	"/quicbaas.certificate.v1.CertificateService/Chain":               {"trust", "write"},
	"/quicbaas.certificate.v1.CertificateService/IssueDeviceIdentity": {"certs", "generate"},

	// ---- quicbaas.attestation.v1.AttestationService ----
	//
	// Attestation gets its own resource vocabulary rather than borrowing
	// certs:* or ca:*. The verbs answer a different question — "is this
	// host and this workload in the state we approved?" — and a principal
	// that may read the certificate store has no business driving a TPM
	// quote or reading a host's PCR values, which are a fingerprint of the
	// platform's boot state.
	//
	// Verify and VerifyChain are pure computations over caller-supplied
	// material: they mutate nothing, so they carry the read-strength
	// attestation:verify.
	//
	// AttestContainer is NOT a read. It drives the registered attestor,
	// which on the standalone path extends a PCR at measured launch and
	// asks the host TPM for a signed quote — an interaction with hardware
	// that a fleet attestor additionally records against a device registry.
	// It therefore carries its own write-strength verb rather than sharing
	// one with the verification pair.
	"/quicbaas.attestation.v1.AttestationService/Verify":          {"attestation", "verify"},
	"/quicbaas.attestation.v1.AttestationService/VerifyChain":     {"attestation", "verify"},
	"/quicbaas.attestation.v1.AttestationService/AttestContainer": {"attestation", "attest"},

	// ---- quicbaas.registry.v1.RegistryService ----
	//
	// The service registry has its own resource family (pkg/permission):
	// register/renew/deregister mutate only the caller tenant's own
	// registrations and carry the write verb; resolve and the watch stream
	// only read and carry the read verb.
	"/quicbaas.registry.v1.RegistryService/Register":   {"service_registry", "register"},
	"/quicbaas.registry.v1.RegistryService/Renew":      {"service_registry", "register"},
	"/quicbaas.registry.v1.RegistryService/Deregister": {"service_registry", "register"},
	"/quicbaas.registry.v1.RegistryService/Resolve":    {"service_registry", "read"},
	"/quicbaas.registry.v1.RegistryService/Watch":      {"service_registry", "read"},

	// ---- quicbaas.services.v1.ServicesService ----
	//
	// The service plane's own family (pkg/permission): deploy, redeploy and
	// undeploy change which signed code runs and carry services:deploy; the
	// state verbs carry services:control; get and list only read.
	"/quicbaas.services.v1.ServicesService/Deploy":   {"services", "deploy"},
	"/quicbaas.services.v1.ServicesService/Redeploy": {"services", "deploy"},
	"/quicbaas.services.v1.ServicesService/Undeploy": {"services", "deploy"},
	"/quicbaas.services.v1.ServicesService/Start":    {"services", "control"},
	"/quicbaas.services.v1.ServicesService/Stop":     {"services", "control"},
	"/quicbaas.services.v1.ServicesService/Resume":   {"services", "control"},
	"/quicbaas.services.v1.ServicesService/Restart":  {"services", "control"},

	// The plane's jobs take the same two permissions: reading a job carries
	// services:control, as the state verbs do.
	"/quicbaas.services.v1.ServicesService/DeployJob":   {"services", "deploy"},
	"/quicbaas.services.v1.ServicesService/UndeployJob": {"services", "deploy"},
	"/quicbaas.services.v1.ServicesService/GetJob":      {"services", "control"},
	"/quicbaas.services.v1.ServicesService/ListJobs":    {"services", "control"},

	// The Verifier: reading endorsements and reference values, and appraising
	// evidence against them, are reads (attestation:verify); storing or
	// deleting what the Verifier trusts is attestation:provision (Admin).
	"/quicbaas.attestation.v1.AttestationService/PutEndorsement":        {"attestation", "provision"},
	"/quicbaas.attestation.v1.AttestationService/ListEndorsements":      {"attestation", "verify"},
	"/quicbaas.attestation.v1.AttestationService/DeleteEndorsement":     {"attestation", "provision"},
	"/quicbaas.attestation.v1.AttestationService/PutReferenceValues":    {"attestation", "provision"},
	"/quicbaas.attestation.v1.AttestationService/GetReferenceValues":    {"attestation", "verify"},
	"/quicbaas.attestation.v1.AttestationService/ListReferenceValues":   {"attestation", "verify"},
	"/quicbaas.attestation.v1.AttestationService/DeleteReferenceValues": {"attestation", "provision"},
	"/quicbaas.attestation.v1.AttestationService/AppraiseQuote":         {"attestation", "verify"},

	// ---- quicbaas.certificate.v1.TrustService ----
	"/quicbaas.certificate.v1.TrustService/CrossSignedRootPool": {"certs", "read"},
	"/quicbaas.certificate.v1.TrustService/AutoImportAIA":       {"trust", "write"},
	"/quicbaas.certificate.v1.TrustService/PublishDANE":         {"trust", "write"},

	// ---- quicbaas.fido2.v1.FIDO2Service (registration pair) ----
	//
	// The registration ceremony binds a NEW authenticator to a
	// caller-supplied identity, so it carries the same tuple the REST PEP
	// assigns to /api/v1/iam/{tenant}/webauthn/registration/*
	// (authz_pep_mapping.go): user_authfactors:add. The authentication
	// pair is pre-auth and lives in publicGRPCMethods.
	"/quicbaas.fido2.v1.FIDO2Service/BeginRegistration":  {"user_authfactors", "add"},
	"/quicbaas.fido2.v1.FIDO2Service/FinishRegistration": {"user_authfactors", "add"},
	"/quicbaas.fido2.v1.FIDO2Service/BeginAddCredential": {"user_authfactors", "add"},

	// ---- quicbaas.piv.v1.PIVService ----
	//
	// Same piv:* family the REST PEP assigns to /api/v1/xkms/piv/*
	// (authz_pep_mapping.go): slot reads are piv:read, certificate and key
	// mutations are piv:write / piv:delete, and CSR generation exercises
	// the slot's private key so it carries the use-strength verb.
	"/quicbaas.piv.v1.PIVService/ListPIVSlots":         {"piv", "read"},
	"/quicbaas.piv.v1.PIVService/GetPIVCertificate":    {"piv", "read"},
	"/quicbaas.piv.v1.PIVService/ExportPIVCertificate": {"piv", "read"},
	"/quicbaas.piv.v1.PIVService/StorePIVCertificate":  {"piv", "write"},
	"/quicbaas.piv.v1.PIVService/ImportPIVCertificate": {"piv", "write"},
	"/quicbaas.piv.v1.PIVService/DeletePIVCertificate": {"piv", "delete"},
	"/quicbaas.piv.v1.PIVService/GeneratePIVKey":       {"piv", "write"},
	"/quicbaas.piv.v1.PIVService/GeneratePIVCSR":       {"piv", "use"},

	// ---- quicbaas.trustedca.v1.TrustedCAService ----
	//
	// The re-exported go-xkms CAService (#1330): the same permissions the
	// MCP xkms.ca.* tools enforce (pkg/api/mcp authz_qrdb.go).
	"/quicbaas.trustedca.v1.TrustedCAService/GetCABundle":       {"ca", "read"},
	"/quicbaas.trustedca.v1.TrustedCAService/GetCACertificate":  {"ca", "read"},
	"/quicbaas.trustedca.v1.TrustedCAService/IsRevoked":         {"certs", "read"},
	"/quicbaas.trustedca.v1.TrustedCAService/SignCSR":           {"certs", "generate"},
	"/quicbaas.trustedca.v1.TrustedCAService/IssueCertificate":  {"certs", "generate"},
	"/quicbaas.trustedca.v1.TrustedCAService/RevokeCertificate": {"certs", "revoke"},
	"/quicbaas.trustedca.v1.TrustedCAService/GenerateCRL":       {"certs", "revoke"},
	// The TCG verbs take certs:generate, the permission REST uses for them.
	"/quicbaas.trustedca.v1.TrustedCAService/IssueEKCertificate":  {"certs", "generate"},
	"/quicbaas.trustedca.v1.TrustedCAService/IssueAKCertificate":  {"certs", "generate"},
	"/quicbaas.trustedca.v1.TrustedCAService/SignTCGCSR":          {"certs", "generate"},
	"/quicbaas.trustedca.v1.TrustedCAService/EnrollDevice":        {"certs", "generate"},
	"/quicbaas.trustedca.v1.TrustedCAService/IssueDeviceIdentity": {"certs", "generate"},

	// ---- quicbaas.barrier.v1.Barrier (system barrier lifecycle) ----
	"/quicbaas.barrier.v1.Barrier/BarrierStatus":             {"tenant_barrier", "status"},
	"/quicbaas.barrier.v1.Barrier/BarrierInitialize":         {"tenant_barrier", "init"},
	"/quicbaas.barrier.v1.Barrier/BarrierUnseal":             {"tenant_barrier", "unseal"},
	"/quicbaas.barrier.v1.Barrier/BarrierSeal":               {"tenant_barrier", "seal"},
	"/quicbaas.barrier.v1.Barrier/BarrierRekey":              {"seal", "rekey"},
	"/quicbaas.barrier.v1.Barrier/BarrierRootToken":          {"seal", "bootstrap"},
	"/quicbaas.barrier.v1.Barrier/BarrierRecoveryStatus":     {"seal", "status"},
	"/quicbaas.barrier.v1.Barrier/BarrierRecoveryGenerate":   {"seal", "generate_recovery"},
	"/quicbaas.barrier.v1.Barrier/BarrierRecoveryRecover":    {"seal", "recover_with_keys"},
	"/quicbaas.barrier.v1.Barrier/BarrierRecoveryDelete":     {"seal", "generate_recovery"},
	"/quicbaas.barrier.v1.Barrier/BarrierShamirUnsealShare":  {"barrier", "unseal-share"},
	"/quicbaas.barrier.v1.Barrier/BarrierShamirUnsealShares": {"barrier", "unseal-share"},
	"/quicbaas.barrier.v1.Barrier/BarrierEnableEncryption":   {"seal", "enable_encryption"},

	// ---- quicbaas.tenant.v1.TenantBarrier (per-tenant barrier lifecycle) ----
	"/quicbaas.tenant.v1.TenantBarrier/Init":               {"tenant_barrier", "init"},
	"/quicbaas.tenant.v1.TenantBarrier/Unseal":             {"tenant_barrier", "unseal"},
	"/quicbaas.tenant.v1.TenantBarrier/UnsealShare":        {"tenant_barrier", "unseal"},
	"/quicbaas.tenant.v1.TenantBarrier/Seal":               {"tenant_barrier", "seal"},
	"/quicbaas.tenant.v1.TenantBarrier/Status":             {"tenant_barrier", "status"},
	"/quicbaas.tenant.v1.TenantBarrier/EnableEncryption":   {"tenant_barrier", "enable_encryption"},
	"/quicbaas.tenant.v1.TenantBarrier/UpdateQuotas":       {"tenants", "set_quotas"},
	"/quicbaas.tenant.v1.TenantBarrier/UpdateEntitlements": {"tenants", "set_entitlements"},

	// ---- quicbaas.ceremony.v1.Ceremony ----
	"/quicbaas.ceremony.v1.Ceremony/CeremonyInitialize":            {"ceremony", "initialize"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonyStatus":                {"ceremony", "status"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonyEnrollExternalOfficer": {"ceremony", "enroll_custodian"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonyListOfficers":          {"ceremony", "status"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonyClaimCertBegin":        {"ceremony", "claim_cert"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonyClaimCertComplete":     {"ceremony", "claim_cert"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonyBeginClaimShare":       {"ceremony", "claim_share_begin"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonyCompleteClaimShare":    {"ceremony", "claim_share_complete"},
	"/quicbaas.ceremony.v1.Ceremony/CeremonySignCSR":               {"ceremony", "sign_csr"},

	// ---- quicbaas.vector.v1.VectorDB ----
	"/quicbaas.vector.v1.VectorDB/CreateNamespace":    {"vector", "namespace_create"},
	"/quicbaas.vector.v1.VectorDB/DeleteNamespace":    {"vector", "namespace_delete"},
	"/quicbaas.vector.v1.VectorDB/ListNamespaces":     {"vector", "namespace_list"},
	"/quicbaas.vector.v1.VectorDB/GetNamespaceInfo":   {"vector", "namespace_info"},
	"/quicbaas.vector.v1.VectorDB/UpdateMetadata":     {"vector", "update_metadata"},
	"/quicbaas.vector.v1.VectorDB/SearchSimilar":      {"vector", "search_similar"},
	"/quicbaas.vector.v1.VectorDB/SearchByMetadata":   {"vector", "search_by_metadata"},
	"/quicbaas.vector.v1.VectorDB/HybridSearch":       {"vector", "hybrid_search"},
	"/quicbaas.vector.v1.VectorDB/UpsertVector":       {"vector", "upsert"},
	"/quicbaas.vector.v1.VectorDB/GetVector":          {"vector", "get"},
	"/quicbaas.vector.v1.VectorDB/DeleteVector":       {"vector", "delete"},
	"/quicbaas.vector.v1.VectorDB/BatchDeleteVectors": {"vector", "batch_delete"},
	"/quicbaas.vector.v1.VectorDB/BatchUpsertVectors": {"vector", "batch_upsert"},
	"/quicbaas.vector.v1.VectorDB/SearchByID":         {"vector", "search_by_id"},
	"/quicbaas.vector.v1.VectorDB/ListVectors":        {"vector", "list"},
	"/quicbaas.vector.v1.VectorDB/UpdateNamespace":    {"vector", "namespace_create"},
	"/quicbaas.vector.v1.VectorDB/GetVectorStats":     {"vector", "get_index_stats"},
	"/quicbaas.vector.v1.VectorDB/GetIndexProgress":   {"vector", "get_rebuild_progress"},
	"/quicbaas.vector.v1.VectorDB/Health":             {"vector", "namespace_list"},
	"/quicbaas.vector.v1.VectorDB/RebuildIndex":       {"vector", "rebuild_index"},

	// ---- quicbaas.vector.v1.VectorAdmin (index lifecycle + cluster management) ----
	"/quicbaas.vector.v1.VectorAdmin/CompactNamespace":      {"vector", "compact"},
	"/quicbaas.vector.v1.VectorAdmin/GetCompactionProgress": {"vector", "get_compaction_progress"},
	"/quicbaas.vector.v1.VectorAdmin/GetClusterStats":       {"vector", "get_index_stats"},
	"/quicbaas.vector.v1.VectorAdmin/CreateScalarIndex":     {"vector", "rebuild_index"},
	"/quicbaas.vector.v1.VectorAdmin/DropScalarIndex":       {"vector", "rebuild_index"},
	"/quicbaas.vector.v1.VectorAdmin/ListScalarIndexes":     {"vector", "get_index_stats"},
	"/quicbaas.vector.v1.VectorAdmin/ExportVectors":         {"vector", "list"},
	"/quicbaas.vector.v1.VectorAdmin/ImportVectors":         {"vector", "batch_upsert"},

	// ---- Stage 0.5: broker data-plane surfaces (qrdb-registered) ----

	// ---- quicbaas.objectstorage.v1.ObjectStorageService ----
	"/quicbaas.objectstorage.v1.ObjectStorageService/PutObject":                    {"objstore", "put"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/StreamPutObject":              {"objstore", "put"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/GetObject":                    {"objstore", "get"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/StreamGetObject":              {"objstore", "get"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/DeleteObject":                 {"objstore", "delete"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/HeadObject":                   {"objstore", "head"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/ListObjects":                  {"objstore", "list"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/ListByTag":                    {"objstore", "list"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/ListByTenant":                 {"objstore", "list"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/CopyObject":                   {"objstore", "copy"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/ArchiveObject":                {"objstore", "archive"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/RestoreObject":                {"objstore", "restore"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/VerifyObject":                 {"objstore", "verify"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/ReplicateObject":              {"objstore", "replicate"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/MigrateObject":                {"objstore", "migrate"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/BatchPutObjects":              {"objstore", "batch"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/BatchGetObjects":              {"objstore", "batch"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/BatchDeleteObjects":           {"objstore", "batch"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/GetObjectPolicy":              {"objstore", "read_policy"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/SetObjectPolicy":              {"objstore", "write_policy"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/ListBackends":                 {"objstore", "read_backend"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/GetBackendHealth":             {"objstore", "read_backend"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/GetObjectStorageTenantUsage":  {"objstore", "tenant_usage"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/GetObjectStorageTenantQuotas": {"objstore", "tenant_quota_read"},
	"/quicbaas.objectstorage.v1.ObjectStorageService/SetObjectStorageTenantQuotas": {"objstore", "tenant_quota_write"},

	// ---- quicbaas.objectstorage.v1.ObjectStorageAdmin ----
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/CreateBackend":                {"objstore", "admin"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/UpdateBackend":                {"objstore", "admin"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/DeleteBackend":                {"objstore", "admin"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/SetBackendStatus":             {"objstore", "admin"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/GetStorageStats":              {"objstore", "read_stats"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/RunGarbageCollection":         {"objstore", "admin"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/GetGarbageCollectionProgress": {"objstore", "admin"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/RepairObject":                 {"objstore", "admin"},
	"/quicbaas.objectstorage.v1.ObjectStorageAdmin/CompactBackend":               {"objstore", "admin"},

	// ---- quicbaas.v1.ObjectTransferService ----
	"/quicbaas.v1.ObjectTransferService/FetchObject":        {"objstore", "get"},
	"/quicbaas.v1.ObjectTransferService/StreamFetchObjects": {"objstore", "get"},

	// ---- quicbaas.orchestrator.v1.OrchestratorService ----
	"/quicbaas.orchestrator.v1.OrchestratorService/SpawnSession":  {"orchestrator", "spawn"},
	"/quicbaas.orchestrator.v1.OrchestratorService/SpawnChildJob": {"orchestrator", "job_start"},
	"/quicbaas.orchestrator.v1.OrchestratorService/PromptSession": {"orchestrator", "prompt"},
	"/quicbaas.orchestrator.v1.OrchestratorService/SessionStatus": {"orchestrator", "status"},
	"/quicbaas.orchestrator.v1.OrchestratorService/CloseSession":  {"orchestrator", "close"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListSessions":  {"orchestrator", "list"},
	// Rotation closes the session's agent process and reconstitutes it against
	// a newly selected pooled credential — the authority a spawn carries, not a
	// close or a status read. orchestrator:spawn is therefore the deliberate
	// choice: it is exactly the permission the session was created with, and
	// the weaker close/status verbs must never let a caller consume a
	// different account's credential. Mirrored on REST
	// (/api/v1/orchestrator/.../rotate-account), QUIC (rotateSubOpPermissions)
	// and MCP (quicbaas_orchestrator_rotate_account).
	"/quicbaas.orchestrator.v1.OrchestratorService/RotateSessionAccount":         {"orchestrator", "spawn"},
	"/quicbaas.orchestrator.v1.OrchestratorService/SubscribeSessionEvents":       {"orchestrator", "status"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetSessionConversation":       {"orchestrator", "status"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetSpendReport":               {"spend_report", "read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetTenantSpendPolicy":         {"orchestrator", "status"},
	"/quicbaas.orchestrator.v1.OrchestratorService/SetTenantSpendPolicy":         {"spend_policy", "write"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetCostSettings":              {"orchestrator", "status"},
	"/quicbaas.orchestrator.v1.OrchestratorService/DeclareFleetPlacementSpec":    {"placement", "manage"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetFleetPlacementSpec":        {"placement", "read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListFleetPlacementSpecs":      {"placement", "read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/WithdrawFleetPlacementSpec":   {"placement", "manage"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetFleetPlacementDrift":       {"placement", "read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListFleetPlacementConsents":   {"placement", "read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/AnswerFleetPlacementConsent":  {"placement", "consent"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListFleetPlacementActuations": {"placement", "read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/SetCostSettings":              {"cost_settings", "write"},
	"/quicbaas.orchestrator.v1.OrchestratorService/CreateTask":                   {"orchestrator", "task_create"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetTask":                      {"orchestrator", "task_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListTasks":                    {"orchestrator", "task_list"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ClaimTask":                    {"orchestrator", "task_claim"},
	"/quicbaas.orchestrator.v1.OrchestratorService/CompleteTask":                 {"orchestrator", "task_complete"},
	"/quicbaas.orchestrator.v1.OrchestratorService/BlockTask":                    {"orchestrator", "task_block"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ReadmitTask":                  {"orchestrator", "task_readmit"},
	"/quicbaas.orchestrator.v1.OrchestratorService/DeleteTask":                   {"orchestrator", "task_create"},
	"/quicbaas.orchestrator.v1.OrchestratorService/DecomposeTask":                {"orchestrator", "task_decompose"},
	"/quicbaas.orchestrator.v1.OrchestratorService/SubmitTaskArtifacts":          {"orchestrator", "artifact_submit"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetTaskArtifact":              {"orchestrator", "artifact_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListTaskArtifacts":            {"orchestrator", "artifact_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/StartJob":                     {"orchestrator", "job_start"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetJobStatus":                 {"orchestrator", "job_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListJobs":                     {"orchestrator", "job_list"},
	"/quicbaas.orchestrator.v1.OrchestratorService/CancelJob":                    {"orchestrator", "job_cancel"},
	"/quicbaas.orchestrator.v1.OrchestratorService/SubscribeJobEvents":           {"orchestrator", "job_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListBackends":                 {"orchestrator", "backend_list"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListRunners":                  {"orchestrator", "status"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListWorkflows":                {"orchestrator", "workflow_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/CreateWorkflow":               {"orchestrator", "workflow_write"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetWorkflow":                  {"orchestrator", "workflow_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/UpdateWorkflow":               {"orchestrator", "workflow_write"},
	"/quicbaas.orchestrator.v1.OrchestratorService/DeleteWorkflow":               {"orchestrator", "workflow_write"},
	"/quicbaas.orchestrator.v1.OrchestratorService/Health":                       {"orchestrator", "health"},
	"/quicbaas.orchestrator.v1.OrchestratorService/Inference":                    {"orchestrator", "inference"},
	"/quicbaas.orchestrator.v1.OrchestratorService/InferenceStream":              {"orchestrator", "inference"},
	"/quicbaas.orchestrator.v1.OrchestratorService/RegisterFleetNode":            {"orchestrator", "agent_register"},
	"/quicbaas.orchestrator.v1.OrchestratorService/GetFleetNode":                 {"orchestrator", "agent_read"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListFleetNodes":               {"orchestrator", "agent_list"},
	"/quicbaas.orchestrator.v1.OrchestratorService/RemoveFleetNode":              {"orchestrator", "agent_remove"},
	"/quicbaas.orchestrator.v1.OrchestratorService/FleetNodeHeartbeat":           {"orchestrator", "agent_heartbeat"},
	"/quicbaas.orchestrator.v1.OrchestratorService/ListBackendModels":            {"orchestrator", "backend_list"},
	"/quicbaas.orchestrator.v1.OrchestratorService/PushEvents":                   {"orchestrator", "hook"},

	// ---- quicbaas.messaging.v1.MessagingService ----
	"/quicbaas.messaging.v1.MessagingService/CreateChannel":       {"messaging", "channel_create"},
	"/quicbaas.messaging.v1.MessagingService/GetChannel":          {"messaging", "channel_read"},
	"/quicbaas.messaging.v1.MessagingService/ListChannels":        {"messaging", "channel_list"},
	"/quicbaas.messaging.v1.MessagingService/DeleteChannel":       {"messaging", "channel_delete"},
	"/quicbaas.messaging.v1.MessagingService/Publish":             {"messaging", "publish"},
	"/quicbaas.messaging.v1.MessagingService/PublishDelta":        {"messaging", "publish"},
	"/quicbaas.messaging.v1.MessagingService/Subscribe":           {"messaging", "subscribe"},
	"/quicbaas.messaging.v1.MessagingService/Unsubscribe":         {"messaging", "unsubscribe"},
	"/quicbaas.messaging.v1.MessagingService/WatchChannel":        {"messaging", "watch"},
	"/quicbaas.messaging.v1.MessagingService/StreamNotifications": {"messaging", "watch"},
	"/quicbaas.messaging.v1.MessagingService/GetStats":            {"messaging", "stats"},
	"/quicbaas.messaging.v1.MessagingService/GetChannelStats":     {"messaging", "stats"},
	"/quicbaas.messaging.v1.MessagingService/GetDedupStats":       {"messaging", "stats"},

	// ---- quicbaas.scheduler.v1.SchedulerService ----
	"/quicbaas.scheduler.v1.SchedulerService/CreateJob":          {"scheduler", "create"},
	"/quicbaas.scheduler.v1.SchedulerService/GetJob":             {"scheduler", "read"},
	"/quicbaas.scheduler.v1.SchedulerService/ListJobs":           {"scheduler", "list"},
	"/quicbaas.scheduler.v1.SchedulerService/UpdateJob":          {"scheduler", "update"},
	"/quicbaas.scheduler.v1.SchedulerService/DeleteJob":          {"scheduler", "delete"},
	"/quicbaas.scheduler.v1.SchedulerService/TriggerJob":         {"scheduler", "trigger"},
	"/quicbaas.scheduler.v1.SchedulerService/PauseJob":           {"scheduler", "pause"},
	"/quicbaas.scheduler.v1.SchedulerService/ResumeJob":          {"scheduler", "resume"},
	"/quicbaas.scheduler.v1.SchedulerService/CancelJob":          {"scheduler", "cancel"},
	"/quicbaas.scheduler.v1.SchedulerService/GetJobHistory":      {"scheduler", "history"},
	"/quicbaas.scheduler.v1.SchedulerService/GetSchedulerStatus": {"scheduler", "status"},
	"/quicbaas.scheduler.v1.SchedulerService/ListRemoteRuns":     {"scheduler", "read"},
	"/quicbaas.scheduler.v1.SchedulerService/CompleteRemoteRun":  {"scheduler", "trigger"},

	// Workload placement rides the SchedulerService but carries its own
	// "placement" family: qrdb owns "scheduler" (see pkg/permission).
	// Reads read; Place/Release consume capacity; node registration,
	// cordon and drain reshape the pool.
	"/quicbaas.scheduler.v1.SchedulerService/GetNode":        {"placement", "read"},
	"/quicbaas.scheduler.v1.SchedulerService/ListNodes":      {"placement", "read"},
	"/quicbaas.scheduler.v1.SchedulerService/GetPlacement":   {"placement", "read"},
	"/quicbaas.scheduler.v1.SchedulerService/ListPlacements": {"placement", "read"},
	"/quicbaas.scheduler.v1.SchedulerService/Place":          {"placement", "place"},
	"/quicbaas.scheduler.v1.SchedulerService/Release":        {"placement", "place"},
	"/quicbaas.scheduler.v1.SchedulerService/RegisterNode":   {"placement", "manage"},
	"/quicbaas.scheduler.v1.SchedulerService/RenewNode":      {"placement", "manage"},
	"/quicbaas.scheduler.v1.SchedulerService/DeregisterNode": {"placement", "manage"},
	"/quicbaas.scheduler.v1.SchedulerService/CordonNode":     {"placement", "manage"},
	"/quicbaas.scheduler.v1.SchedulerService/UncordonNode":   {"placement", "manage"},
	"/quicbaas.scheduler.v1.SchedulerService/DrainNode":      {"placement", "manage"},

	// ---- quicbaas.parameterstore.v1.ParameterStore ----
	"/quicbaas.parameterstore.v1.ParameterStore/GetParameter":     {"parameters", "read"},
	"/quicbaas.parameterstore.v1.ParameterStore/GetParameters":    {"parameters", "read"},
	"/quicbaas.parameterstore.v1.ParameterStore/SetParameter":     {"parameters", "write"},
	"/quicbaas.parameterstore.v1.ParameterStore/SetParameters":    {"parameters", "write"},
	"/quicbaas.parameterstore.v1.ParameterStore/DeleteParameter":  {"parameters", "delete"},
	"/quicbaas.parameterstore.v1.ParameterStore/DeleteParameters": {"parameters", "delete"},
	"/quicbaas.parameterstore.v1.ParameterStore/ListParameters":   {"parameters", "list"},
	"/quicbaas.parameterstore.v1.ParameterStore/SearchByTags":     {"parameters", "search"},

	// ---- quicbaas.dynamicsecrets.v1.DynamicSecretsService ----
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/CreateRole":         {"dynamic_secrets", "role_create"},
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/GetRole":            {"dynamic_secrets", "role_read"},
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/ListRoles":          {"dynamic_secrets", "role_list"},
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/DeleteRole":         {"dynamic_secrets", "role_delete"},
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/GenerateCredential": {"dynamic_secrets", "generate"},
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/RenewLease":         {"dynamic_secrets", "lease_renew"},
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/RevokeLease":        {"dynamic_secrets", "lease_revoke"},
	"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/ListLeases":         {"dynamic_secrets", "lease_list"},

	// ---- quicbaas.agents.v1.AgentCatalogService ----
	// A tenant's AI agent definitions and pools, mirroring GET/POST/PUT/DELETE
	// /api/v1/agents and /api/v1/agent-pools and the MCP quicbaas_agents_* /
	// quicbaas_agent_pools_* tools. Reads are agents:read; every change —
	// including a delete, which the catalog refuses while anything uses the
	// Agent — is agents:write.
	"/quicbaas.agents.v1.AgentCatalogService/ListAgents":      {"agents", "read"},
	"/quicbaas.agents.v1.AgentCatalogService/GetAgent":        {"agents", "read"},
	"/quicbaas.agents.v1.AgentCatalogService/AgentUsedBy":     {"agents", "read"},
	"/quicbaas.agents.v1.AgentCatalogService/CreateAgent":     {"agents", "write"},
	"/quicbaas.agents.v1.AgentCatalogService/UpdateAgent":     {"agents", "write"},
	"/quicbaas.agents.v1.AgentCatalogService/DeleteAgent":     {"agents", "write"},
	"/quicbaas.agents.v1.AgentCatalogService/ListAgentPools":  {"agents", "read"},
	"/quicbaas.agents.v1.AgentCatalogService/GetAgentPool":    {"agents", "read"},
	"/quicbaas.agents.v1.AgentCatalogService/AgentPoolUsedBy": {"agents", "read"},
	"/quicbaas.agents.v1.AgentCatalogService/CreateAgentPool": {"agents", "write"},
	"/quicbaas.agents.v1.AgentCatalogService/UpdateAgentPool": {"agents", "write"},
	"/quicbaas.agents.v1.AgentCatalogService/DeleteAgentPool": {"agents", "write"},

	// ---- quicbaas.policydocs.v1.PolicyDocumentService ----
	// A tenant's signed policy documents, mirroring the REST rules for
	// /api/v1/policy-documents/{kind}/{name} and the MCP policy_documents tools.
	"/quicbaas.policydocs.v1.PolicyDocumentService/PutPolicyDocument": {"policies", "write"},
	"/quicbaas.policydocs.v1.PolicyDocumentService/GetPolicyDocument": {"policies", "read"},

	// ---- quicbaas.sdlc.v1.SDLCService ----
	// The SDLC module's verbs, mirroring the REST rules for the binding,
	// delivery and forges routes and the MCP sdlc_* tools. ListForges is
	// gated sdlc:read because GET /api/v1/sdlc/forges is.
	"/quicbaas.sdlc.v1.SDLCService/BindProject":   {"sdlc", "bind"},
	"/quicbaas.sdlc.v1.SDLCService/UnbindProject": {"sdlc", "unbind"},
	"/quicbaas.sdlc.v1.SDLCService/GetBinding":    {"sdlc", "read"},
	"/quicbaas.sdlc.v1.SDLCService/GetDelivery":   {"sdlc", "read"},
	"/quicbaas.sdlc.v1.SDLCService/ListForges":    {"sdlc", "read"},
	// Onboard WRITES to the forge, so it is gated with the bind permission
	// that PUT .../binding is; GetConformance only reads, and is gated with
	// the read permission GET .../conformance is. The split is the point:
	// a reader may ask what state a repository is in without being able to
	// change it.
	"/quicbaas.sdlc.v1.SDLCService/Onboard":        {"sdlc", "bind"},
	"/quicbaas.sdlc.v1.SDLCService/OnboardRepo":    {"sdlc", "bind"},
	"/quicbaas.sdlc.v1.SDLCService/GetConformance": {"sdlc", "read"},
	// Open work is read from the forge and changes nothing, like conformance.
	"/quicbaas.sdlc.v1.SDLCService/GetOpenWork": {"sdlc", "read"},
	// Choosing which reviewer judges a pull request is a decision about the
	// project's review, so writing an override carries the bind permission
	// the binding does; reading one is sdlc:read.
	"/quicbaas.sdlc.v1.SDLCService/GetReviewerSelection":  {"sdlc", "read"},
	"/quicbaas.sdlc.v1.SDLCService/SetReviewerOverride":   {"sdlc", "bind"},
	"/quicbaas.sdlc.v1.SDLCService/ClearReviewerOverride": {"sdlc", "bind"},
	// Filing an issue is an operator write on the bound forge with its own
	// action; listing the collaborators a ruler is picked from only reads.
	"/quicbaas.sdlc.v1.SDLCService/FileIssue":         {"sdlc", "issue_create"},
	"/quicbaas.sdlc.v1.SDLCService/ListCollaborators": {"sdlc", "read"},
	// The worker image refresh is a HOST verb over every tenant's bindings,
	// so it has its own cross-tenant family rather than an sdlc:* action,
	// mirroring GET /api/v1/sdlc/worker-image and POST .../refresh.
	"/quicbaas.sdlc.v1.SDLCService/GetWorkerImageStatus": {"worker_images", "read"},
	"/quicbaas.sdlc.v1.SDLCService/RefreshWorkerImage":   {"worker_images", "refresh"},
	// Adopting an issue creates its task, and is gated as task creation is,
	// mirroring POST /api/v1/sdlc/projects/{projectID}/adopt.
	"/quicbaas.sdlc.v1.SDLCService/AdoptIssue": {"orchestrator", "task_create"},
	// The attention inbox, mirroring GET /api/v1/orchestrator/attention and
	// POST .../attention/{taskID}/resolve.
	"/quicbaas.sdlc.v1.SDLCService/ListAttention":    {"orchestrator", "status"},
	"/quicbaas.sdlc.v1.SDLCService/ResolveAttention": {"orchestrator", "task_readmit"},

	// ---- quicbaas.project.v1.ProjectService ----
	"/quicbaas.project.v1.ProjectService/CreateProject":    {"project", "create"},
	"/quicbaas.project.v1.ProjectService/GetProject":       {"project", "read"},
	"/quicbaas.project.v1.ProjectService/GetProjectByName": {"project", "read"},
	"/quicbaas.project.v1.ProjectService/ListProjects":     {"project", "list"},
	"/quicbaas.project.v1.ProjectService/UpdateProject":    {"project", "update"},
	"/quicbaas.project.v1.ProjectService/DeleteProject":    {"project", "delete"},
	// Membership verbs mirror the REST PEP rules for
	// PUT/DELETE /api/v1/projects/{id}/permissions/{node_id}.
	"/quicbaas.project.v1.ProjectService/GrantFleetNodeRole":  {"project", "grant"},
	"/quicbaas.project.v1.ProjectService/RevokeFleetNodeRole": {"project", "revoke"},

	// ---- quicbaas.prompt.v1.PromptService ----
	// Mirrors the REST rules for /api/v1/prompts/{set}[/{name}].
	"/quicbaas.prompt.v1.PromptService/ListPrompts":        {"prompts", "read"},
	"/quicbaas.prompt.v1.PromptService/GetPrompt":          {"prompts", "read"},
	"/quicbaas.prompt.v1.PromptService/GetEffectivePrompt": {"prompts", "read"},
	"/quicbaas.prompt.v1.PromptService/DiffPrompt":         {"prompts", "read"},
	"/quicbaas.prompt.v1.PromptService/GetPromptHistory":   {"prompts", "history"},
	"/quicbaas.prompt.v1.PromptService/PutPrompt":          {"prompts", "write"},
	"/quicbaas.prompt.v1.PromptService/RollbackPrompt":     {"prompts", "write"},
	"/quicbaas.prompt.v1.PromptService/ResetPrompt":        {"prompts", "write"},

	// ---- quicbaas.account.v1.AccountService ----
	// Pooled provider accounts custody credential material (an Anthropic /
	// Codex / OpenCode login), so they authorize with the qrdb credentials:*
	// vocabulary — the same family the /api/v1/secrets and /v1/credentials
	// REST surfaces use (pkg/api/rest/authz_pep_mapping.go). qrdb registers
	// no account:* family; when one is added these mappings should move to it.
	//
	// The METADATA READS take QuicBaaS's own tenant-scoped agent_accounts:*
	// family rather than credentials:*, and that is a correction rather than a
	// split for its own sake: credentials:* is registered ScopeCross — system
	// tenant only — because qrdb's named-credential store has no tenant
	// namespacing, while a pooled account is written into the requesting
	// tenant's own keyspace. Under credentials:* the RBAC cross-scope rule
	// denied every tenant identity a surface that is tenant data, including the
	// enrolled fleet node daemon that has to select over it (go-quicbaas#734). Same
	// correction as go-quicbaas#534 made for /api/v1/secrets.
	//
	// The WRITE verbs take the same family's write / rotate / delete verbs, held
	// by the tenant admin only, for the same reason: under credentials:* no
	// principal could write a non-system tenant's pool (go-quicbaas#1355).
	"/quicbaas.account.v1.AccountService/CreateAccount":           {"agent_accounts", "write"},
	"/quicbaas.account.v1.AccountService/GetAccount":              {"agent_accounts", "read"},
	"/quicbaas.account.v1.AccountService/ListAccounts":            {"agent_accounts", "list"},
	"/quicbaas.account.v1.AccountService/UpdateAccount":           {"agent_accounts", "write"},
	"/quicbaas.account.v1.AccountService/DeleteAccount":           {"agent_accounts", "delete"},
	"/quicbaas.account.v1.AccountService/RotateAccountCredential": {"agent_accounts", "rotate"},
	// Revoking excludes the account from every selection strategy but keeps
	// the record and its usage history, so it is a write, not a delete.
	"/quicbaas.account.v1.AccountService/RevokeAccount":     {"agent_accounts", "write"},
	"/quicbaas.account.v1.AccountService/SetDefaultAccount": {"agent_accounts", "write"},
	"/quicbaas.account.v1.AccountService/GetAccountUsage":   {"agent_accounts", "read"},
	// Materializing RELEASES the credential envelope, so it is the ONE verb
	// here that does not take a credentials:* grant. It carries QuicBaaS's own
	// agent_accounts:materialize (pkg/permission), for two reasons the
	// paragraph above could not anticipate: credentials:* is registered
	// ScopeCross — system tenant only — and would deny the tenant-scoped agent
	// daemon this verb exists for; and an identity that may READ the pool's
	// metadata must not thereby be able to extract every login in it.
	"/quicbaas.account.v1.AccountService/MaterializeAccountCredential": {"agent_accounts", "materialize"},
	// The session reservation is the release's companion: taken immediately
	// before it, by the same principal, for the session the release serves.
	"/quicbaas.account.v1.AccountService/ReserveAccountSession": {"agent_accounts", "materialize"},
	"/quicbaas.account.v1.AccountService/ReleaseAccountSession": {"agent_accounts", "materialize"},

	// ---- quicbaas.ssh.v1.SSHService ----
	// SSH assets are cryptographic keys, so they authorize with the qrdb
	// keys:* vocabulary — byte-for-byte the same (resource, action) pairs the
	// REST PEP assigns to /api/v1/ssh (pkg/api/rest/authz_pep_mapping.go
	// sshOps). One grant therefore authorizes the same SSH verb identically
	// on REST, gRPC, Unix, QUIC, and MCP. qrdb does register an ssh:* family
	// (ssh:read / ssh:write / ssh:delete); migrating to it is a cross-surface
	// change that must move REST and this map together, not one of them.
	"/quicbaas.ssh.v1.SSHService/GenerateSSHKey":     {"keys", "create"},
	"/quicbaas.ssh.v1.SSHService/ImportSSHKey":       {"keys", "import"},
	"/quicbaas.ssh.v1.SSHService/GetSSHKey":          {"keys", "get"},
	"/quicbaas.ssh.v1.SSHService/ListSSHKeys":        {"keys", "list"},
	"/quicbaas.ssh.v1.SSHService/DeleteSSHKey":       {"keys", "delete"},
	"/quicbaas.ssh.v1.SSHService/ExportSSHPublicKey": {"keys", "get"},
	"/quicbaas.ssh.v1.SSHService/SignSSHDigest":      {"keys", "sign"},

	"/quicbaas.ssh.v1.SSHService/AddSSHKnownHost":    {"keys", "create"},
	"/quicbaas.ssh.v1.SSHService/ListSSHKnownHosts":  {"keys", "list"},
	"/quicbaas.ssh.v1.SSHService/RemoveSSHKnownHost": {"keys", "delete"},

	"/quicbaas.ssh.v1.SSHService/AddSSHAuthorizedKey":    {"keys", "create"},
	"/quicbaas.ssh.v1.SSHService/ListSSHAuthorizedKeys":  {"keys", "list"},
	"/quicbaas.ssh.v1.SSHService/RemoveSSHAuthorizedKey": {"keys", "delete"},
	// Emitting an authorized_keys line is a formatting read of a public key.
	"/quicbaas.ssh.v1.SSHService/EmitSSHAuthorizedKey": {"keys", "get"},

	// ---- quicbaas.ollama.v1.OllamaService ----
	"/quicbaas.ollama.v1.OllamaService/Health":         {"ollama", "health"},
	"/quicbaas.ollama.v1.OllamaService/ListModels":     {"ollama", "model_list"},
	"/quicbaas.ollama.v1.OllamaService/GetModelInfo":   {"ollama", "model_info"},
	"/quicbaas.ollama.v1.OllamaService/Embed":          {"ollama", "embed"},
	"/quicbaas.ollama.v1.OllamaService/EmbedBatch":     {"ollama", "embed"},
	"/quicbaas.ollama.v1.OllamaService/EmbedWithModel": {"ollama", "embed"},

	// ---- quicbaas.rag.v1.RAGService ----
	// rag:query, as REST /api/v1/rag/{query,context} and the MCP RAG tools
	// require (#1611: one RAG service on every transport).
	"/quicbaas.rag.v1.RAGService/Query":        {"rag", "query"},
	"/quicbaas.rag.v1.RAGService/BuildContext": {"rag", "query"},

	// ---- quicbaas.embedding.v1.EmbeddingService ----
	// The cache flush and the default-provider change act on state every
	// tenant shares: shared_state:manage, system tenant only (#3156).
	"/quicbaas.embedding.v1.EmbeddingService/EmbeddingGenerate":           {"embedding", "embed"},
	"/quicbaas.embedding.v1.EmbeddingService/EmbeddingBatchGenerate":      {"embedding", "embed"},
	"/quicbaas.embedding.v1.EmbeddingService/EmbeddingClearCache":         {"shared_state", "manage"},
	"/quicbaas.embedding.v1.EmbeddingService/EmbeddingListProviders":      {"embedding", "list_models"},
	"/quicbaas.embedding.v1.EmbeddingService/EmbeddingGetProviderInfo":    {"embedding", "list_models"},
	"/quicbaas.embedding.v1.EmbeddingService/EmbeddingSetDefaultProvider": {"shared_state", "manage"},
	"/quicbaas.embedding.v1.EmbeddingService/EmbeddingGetCacheStats":      {"embedding", "list_models"},

	// ==== qrdb.v1 composition surface ====
	//
	// quicbaasd registers qrdb's QRDBServiceServer (and the standalone
	// qrdb.v1.UserAuthFactorService) on the SAME grpc.Server as the quicbaas
	// services (pkg/server/grpc_qrdb_service.go), so the qrdb SDK's gRPC and
	// Unix transports (go-qrdb sdk/go buildQRDBTransport) can dial the
	// barrier / ceremony / credential / user / user-auth-factor /
	// time-series surfaces through the broker listener. The entries below
	// mirror go-qrdb's OWN gRPC permission map (go-qrdb/pkg/auth/middleware/
	// mapping.go grpcPermissions, and the (qrdb.v1.permission) method
	// options) verbatim, so a permission grant authorizes the same verb
	// identically on a direct qrdb node and through the broker.
	//
	// Scope: ONLY the families whose servicers buildQRDBRegisterOptions
	// actually wires — barrier, backup, ceremony, credential, user,
	// user-auth-factor, timeseries, tenant DEK — plus Health (public, above), Status, and
	// the audit query service registerQRDBService wires next to them.
	// The KV, MVCC, batch, transaction, collection and index methods dispatch
	// through the node's registry, and time-series and vector through its
	// scoped registry. Every other qrdb.v1 method (lease, lock, watch, ...)
	// is refused server-side and stays default-denied here; the
	// quicbaas-namespaced services are the canonical broker surface for those
	// capabilities.
	//
	// These mappings apply POST-unseal. While the daemon is sealed the authz
	// gate is not in force and the sealed-window allowlist governs instead.

	// ---- qrdb.v1.QRDBService: admin status ----
	// Health is public (see publicGRPCMethods). Status mirrors both qrdb's
	// AdminStatus entry and the broker's own ClusterStatus mapping.
	"/qrdb.v1.QRDBService/Status": {"admin", "status"},

	// ---- qrdb.v1.QRDBService: cluster membership and rebalance ----
	// The RPCs the SDK's QRDBCluster membership and rebalance clients call,
	// with go-qrdb's own permissions. All but Peers are system-tenant only
	// (see systemTenantOnlyClusterGRPCMethods). Other admin RPCs stay
	// unmapped and so stay denied.
	"/qrdb.v1.QRDBService/Peers":                       {"admin", "peers"},
	"/qrdb.v1.QRDBService/AddMember":                   {"admin", "add_member"},
	"/qrdb.v1.QRDBService/RemoveMember":                {"admin", "remove_member"},
	"/qrdb.v1.QRDBService/GetShardState":               {"admin", "shard_state"},
	"/qrdb.v1.QRDBService/RebalanceGetShardStats":      {"rebalance", "stats"},
	"/qrdb.v1.QRDBService/RebalanceCreatePlan":         {"rebalance", "plan"},
	"/qrdb.v1.QRDBService/RebalanceExecute":            {"rebalance", "execute"},
	"/qrdb.v1.QRDBService/RebalanceGetImbalanceReport": {"rebalance", "report"},

	// ---- qrdb.v1.AuditService ----
	// Query mirrors go-qrdb's own audit:query permission option and the
	// broker's QueryAuditEvents mapping. go-qrdb confines the query to the
	// caller's tenant (bound by this interceptor), so the grant reads only
	// that tenant's events.
	"/qrdb.v1.AuditService/Query": {"audit", "query"},

	// ---- qrdb.v1.QRDBService: time-series ----
	// Each RPC carries the narrowest permission go-qrdb itself enforces, its
	// (qrdb.v1.permission) method option in qrdbv1/qrdb.proto.
	"/qrdb.v1.QRDBService/TSWrite":        {"timeseries", "write"},
	"/qrdb.v1.QRDBService/TSWriteBatch":   {"timeseries", "write_batch"},
	"/qrdb.v1.QRDBService/TSQuery":        {"timeseries", "query"},
	"/qrdb.v1.QRDBService/TSAggregate":    {"timeseries", "aggregate"},
	"/qrdb.v1.QRDBService/TSWritePoint":   {"timeseries", "write_point"},
	"/qrdb.v1.QRDBService/TSRichQuery":    {"timeseries", "rich_query"},
	"/qrdb.v1.QRDBService/TSDeleteSeries": {"timeseries", "delete_series"},
	"/qrdb.v1.QRDBService/TSGetRetention": {"timeseries", "get_retention"},
	"/qrdb.v1.QRDBService/TSSetRetention": {"timeseries", "set_retention"},
	"/qrdb.v1.QRDBService/TSListMetrics":  {"timeseries", "list_metrics"},

	// ---- qrdb.v1.QRDBService: vector ----
	// Each RPC carries the narrowest permission go-qrdb itself enforces, its
	// (qrdb.v1.permission) method option in qrdbv1/qrdb.proto.
	"/qrdb.v1.QRDBService/VectorCreateNamespace":       {"vector", "namespace_create"},
	"/qrdb.v1.QRDBService/VectorDeleteNamespace":       {"vector", "namespace_delete"},
	"/qrdb.v1.QRDBService/VectorListNamespaces":        {"vector", "namespace_list"},
	"/qrdb.v1.QRDBService/VectorGetNamespaceInfo":      {"vector", "namespace_info"},
	"/qrdb.v1.QRDBService/VectorUpsert":                {"vector", "upsert"},
	"/qrdb.v1.QRDBService/VectorGet":                   {"vector", "get"},
	"/qrdb.v1.QRDBService/VectorDelete":                {"vector", "delete"},
	"/qrdb.v1.QRDBService/VectorBatchUpsert":           {"vector", "batch_upsert"},
	"/qrdb.v1.QRDBService/VectorBatchDelete":           {"vector", "batch_delete"},
	"/qrdb.v1.QRDBService/VectorList":                  {"vector", "list"},
	"/qrdb.v1.QRDBService/VectorUpdateMetadata":        {"vector", "update_metadata"},
	"/qrdb.v1.QRDBService/VectorSearchSimilar":         {"vector", "search_similar"},
	"/qrdb.v1.QRDBService/VectorSearchByMetadata":      {"vector", "search_by_metadata"},
	"/qrdb.v1.QRDBService/VectorHybridSearch":          {"vector", "hybrid_search"},
	"/qrdb.v1.QRDBService/VectorSearchByID":            {"vector", "search_by_id"},
	"/qrdb.v1.QRDBService/VectorRebuildIndex":          {"vector", "rebuild_index"},
	"/qrdb.v1.QRDBService/VectorGetRebuildProgress":    {"vector", "get_rebuild_progress"},
	"/qrdb.v1.QRDBService/VectorGetIndexStats":         {"vector", "get_index_stats"},
	"/qrdb.v1.QRDBService/VectorCompactNamespace":      {"vector", "compact"},
	"/qrdb.v1.QRDBService/VectorGetCompactionProgress": {"vector", "get_compaction_progress"},

	// ---- qrdb.v1.QRDBService: tenant DEK keyring ----
	// Each RPC carries the narrowest permission go-qrdb itself enforces, its
	// (qrdb.v1.permission) method option in qrdbv1/qrdb.proto.
	"/qrdb.v1.QRDBService/TenantDEKStatus":  {"dek", "status"},
	"/qrdb.v1.QRDBService/TenantDEKRotate":  {"dek", "rotate"},
	"/qrdb.v1.QRDBService/TenantDEKRetire":  {"dek", "retire"},
	"/qrdb.v1.QRDBService/TenantDEKEncrypt": {"dek", "encrypt"},
	"/qrdb.v1.QRDBService/TenantDEKDecrypt": {"dek", "decrypt"},
	"/qrdb.v1.QRDBService/TenantDEKRewrap":  {"dek", "rewrap"},

	// ---- qrdb.v1.QRDBService: system barrier lifecycle ----
	// BarrierShamirInitialize stays unmapped, so it is default-denied: the
	// system init-shamir verb is removed from every transport (#1830).
	// Shamir initialisation runs in-process during
	// `quicbaasd init --barrier-strategy shamir`.
	"/qrdb.v1.QRDBService/BarrierInitialize":        {"seal", "bootstrap"},
	"/qrdb.v1.QRDBService/BarrierUnseal":            {"seal", "unseal"},
	"/qrdb.v1.QRDBService/BarrierSeal":              {"seal", "seal"},
	"/qrdb.v1.QRDBService/BarrierStatus":            {"seal", "status"},
	"/qrdb.v1.QRDBService/BarrierShamirUnsealShare": {"barrier", "unseal-share"},
	// UnsealShares (plural) submits a batch of shares toward the same quorum.
	"/qrdb.v1.QRDBService/BarrierShamirUnsealShares": {"barrier", "unseal-share"},
	"/qrdb.v1.QRDBService/BarrierRekey":              {"seal", "rekey"},
	"/qrdb.v1.QRDBService/BarrierEnableEncryption":   {"seal", "enable_encryption"},
	"/qrdb.v1.QRDBService/BarrierRootToken":          {"seal", "bootstrap"},
	// Security Officer registration / listing. The four share-claim methods
	// (BarrierShareClaimBegin/Complete, BarrierRecoveryShareClaimBegin/
	// Complete) are IdentityGated in qrdb and deliberately NOT mapped here —
	// see qrdbIdentityGatedMethods.
	"/qrdb.v1.QRDBService/BarrierOfficerRegister":         {"seal", "officer_register"},
	"/qrdb.v1.QRDBService/BarrierOfficerList":             {"seal", "officer_list"},
	"/qrdb.v1.QRDBService/BarrierOfficerClaimStatus":      {"seal", "officer_list"},
	"/qrdb.v1.QRDBService/BarrierShamirSealVote":          {"seal", "submit_seal_vote"},
	"/qrdb.v1.QRDBService/BarrierRecoveryOfficerRegister": {"seal", "officer_register"},
	// Recovery key lifecycle.
	"/qrdb.v1.QRDBService/BarrierRecoveryGenerate": {"seal", "generate_recovery"},
	"/qrdb.v1.QRDBService/BarrierRecoveryRecover":  {"seal", "recover_with_keys"},
	"/qrdb.v1.QRDBService/BarrierRecoveryDelete":   {"seal", "generate_recovery"},
	"/qrdb.v1.QRDBService/BarrierRecoveryStatus":   {"seal", "status"},

	// ---- qrdb.v1.QRDBService: Shamir initialization ceremony ----
	// The custodian claim-share verbs are IdentityGated in qrdb's own maps,
	// but qrdb registers dedicated ceremony:claim_share_begin/_complete
	// permissions and quicbaas already maps the identical verb on
	// quicbaas.ceremony.v1.Ceremony to them, so the qrdb.v1 mirror carries
	// the same (strictly narrower than qrdb) scope requirement: the token
	// must carry the claim_share scope AND the handler still verifies the
	// enrolled custodian's factor challenge.
	"/qrdb.v1.QRDBService/CeremonyInitialize":            {"ceremony", "initialize"},
	"/qrdb.v1.QRDBService/CeremonyStatus":                {"ceremony", "status"},
	"/qrdb.v1.QRDBService/CeremonyClaimCertBegin":        {"ceremony", "claim_cert"},
	"/qrdb.v1.QRDBService/CeremonyClaimCertComplete":     {"ceremony", "claim_cert"},
	"/qrdb.v1.QRDBService/CeremonyBeginClaimShare":       {"ceremony", "claim_share_begin"},
	"/qrdb.v1.QRDBService/CeremonyCompleteClaimShare":    {"ceremony", "claim_share_complete"},
	"/qrdb.v1.QRDBService/CeremonyClaimShareBegin":       {"ceremony", "claim_share_begin"},
	"/qrdb.v1.QRDBService/CeremonyClaimShareComplete":    {"ceremony", "claim_share_complete"},
	"/qrdb.v1.QRDBService/CeremonySignCSR":               {"ceremony", "sign_csr"},
	"/qrdb.v1.QRDBService/CeremonyEnrollExternalOfficer": {"ceremony", "enroll_custodian"},
	"/qrdb.v1.QRDBService/CeremonySubmitUnsealShare":     {"barrier", "unseal-share"},

	// ---- qrdb.v1.QRDBService: versioned named-credential rotation ----
	"/qrdb.v1.QRDBService/CredentialSubmit":          {"credentials", "submit"},
	"/qrdb.v1.QRDBService/CredentialStrategy":        {"credentials", "strategy"},
	"/qrdb.v1.QRDBService/CredentialList":            {"credentials", "list"},
	"/qrdb.v1.QRDBService/CredentialDelete":          {"credentials", "delete"},
	"/qrdb.v1.QRDBService/CredentialRotate":          {"credentials", "rotate"},
	"/qrdb.v1.QRDBService/CredentialGCExpired":       {"credentials", "gc_expired"},
	"/qrdb.v1.QRDBService/CredentialRetrieveVersion": {"credentials", "retrieve_version"},
	"/qrdb.v1.QRDBService/CredentialListVersions":    {"credentials", "list_versions"},
	"/qrdb.v1.QRDBService/CredentialStore":           {"credentials", "store"},
	"/qrdb.v1.QRDBService/CredentialRetrieve":        {"credentials", "retrieve"},

	// ---- qrdb.v1.QRDBService: user management ----
	// Backs the qrdb SDK's Security().Auth().Factors() subject resolution
	// (resolveSubjectUserID) and user CRUD. Same vocabulary as the REST
	// scope rules (pkg/api/rest/authz_default_deny.go) and the MCP
	// qrdb_user_* tool mappings (pkg/api/mcp/authz_qrdb.go).
	"/qrdb.v1.QRDBService/CreateUser":              {"users", "create"},
	"/qrdb.v1.QRDBService/GetUser":                 {"users", "read"},
	"/qrdb.v1.QRDBService/GetUserByUsername":       {"users", "read"},
	"/qrdb.v1.QRDBService/GetUserByCertThumbprint": {"users", "get_by_cert_thumbprint"},
	"/qrdb.v1.QRDBService/AddCertBinding":          {"users", "add_cert_binding"},
	"/qrdb.v1.QRDBService/UpdateUser":              {"users", "update"},
	"/qrdb.v1.QRDBService/DeleteUser":              {"users", "delete"},
	"/qrdb.v1.QRDBService/ListUsers":               {"users", "list"},
	"/qrdb.v1.QRDBService/EnableUser":              {"users", "enable"},
	"/qrdb.v1.QRDBService/DisableUser":             {"users", "disable"},

	// ---- qrdb.v1.QRDBService: backup ----
	// The same permissions the quicbaas.v1 backup RPCs (above) and go-qrdb's
	// own transports use for these verbs.
	"/qrdb.v1.QRDBService/BackupCreate":  {"backup", "create"},
	"/qrdb.v1.QRDBService/BackupList":    {"backup", "list"},
	"/qrdb.v1.QRDBService/BackupGet":     {"backup", "read"},
	"/qrdb.v1.QRDBService/BackupDelete":  {"backup", "delete"},
	"/qrdb.v1.QRDBService/BackupRestore": {"backup", "restore"},
	"/qrdb.v1.QRDBService/BackupVerify":  {"backup", "verify"},

	// ---- qrdb.v1.QRDBService: data services (registry-backed) ----
	// Served on the Unix socket through the data-registry proxy. Each
	// entry is the permission qrdb declares in the method's
	// (qrdb.v1.permission) proto option.
	"/qrdb.v1.QRDBService/Put":               {"kv", "put"},
	"/qrdb.v1.QRDBService/PutIfAbsent":       {"kv", "put"},
	"/qrdb.v1.QRDBService/CompareAndSwap":    {"kv", "put"},
	"/qrdb.v1.QRDBService/Get":               {"kv", "get"},
	"/qrdb.v1.QRDBService/Delete":            {"kv", "delete"},
	"/qrdb.v1.QRDBService/CompareAndDelete":  {"kv", "delete"},
	"/qrdb.v1.QRDBService/List":              {"kv", "list"},
	"/qrdb.v1.QRDBService/Scan":              {"kv", "range"},
	"/qrdb.v1.QRDBService/PutWithLease":      {"mvcc", "put_with_lease"},
	"/qrdb.v1.QRDBService/GetRevision":       {"mvcc", "get_revision"},
	"/qrdb.v1.QRDBService/GetAtRevision":     {"mvcc", "get_at_revision"},
	"/qrdb.v1.QRDBService/Range":             {"mvcc", "range"},
	"/qrdb.v1.QRDBService/Compact":           {"mvcc", "compact"},
	"/qrdb.v1.QRDBService/CurrentRevision":   {"mvcc", "current_revision"},
	"/qrdb.v1.QRDBService/RestoreToRevision": {"mvcc", "restore"},
	"/qrdb.v1.QRDBService/Transaction":       {"transaction", "execute"},
	"/qrdb.v1.QRDBService/Batch":             {"batch", "execute"},
	"/qrdb.v1.QRDBService/BatchImport":       {"batch", "execute"},
	"/qrdb.v1.QRDBService/IndexCreate":       {"index", "create"},
	"/qrdb.v1.QRDBService/IndexDrop":         {"index", "drop"},
	"/qrdb.v1.QRDBService/IndexQuery":        {"index", "query"},
	"/qrdb.v1.QRDBService/IndexScan":         {"index", "scan"},
	"/qrdb.v1.QRDBService/IndexList":         {"index", "list"},
	"/qrdb.v1.QRDBService/CreateCollection":  {"collections", "create"},
	"/qrdb.v1.QRDBService/GetCollectionInfo": {"collections", "read"},
	"/qrdb.v1.QRDBService/ListCollections":   {"collections", "list"},
	"/qrdb.v1.QRDBService/DropCollection":    {"collections", "drop"},
	"/qrdb.v1.QRDBService/InsertDocument":    {"collections", "insert"},
	"/qrdb.v1.QRDBService/GetDocument":       {"collections", "read"},
	"/qrdb.v1.QRDBService/UpdateDocument":    {"collections", "update"},
	"/qrdb.v1.QRDBService/DeleteDocument":    {"collections", "delete"},
	"/qrdb.v1.QRDBService/ListDocuments":     {"collections", "list"},

	// ---- qrdb.v1.QRDBService: RAG ----
	// Served on the Unix socket with the in-process RAG servicer. Each entry
	// is the permission qrdb.proto declares in the method's
	// (qrdb.v1.permission) option, and the one REST requires for the same
	// verb (pkg/api/rest/testdata/route_permissions_rag.golden).
	"/qrdb.v1.QRDBService/RAGIngestDocument": {"rag", "ingest"},
	"/qrdb.v1.QRDBService/RAGQuery":          {"rag", "query"},
	"/qrdb.v1.QRDBService/RAGDeleteDocument": {"rag", "delete_document"},
	"/qrdb.v1.QRDBService/RAGListDocuments":  {"rag", "list_documents"},

	// ---- qrdb.v1.UserAuthFactorService (user-login factor surface) ----
	// Registered as a separate proto service by qrdbsdk.RegisterGRPCService
	// alongside QRDBService. 1:1 with qrdb's UserAuthFactorService entries
	// and the MCP qrdb_user_authfactor_* tool mappings.
	"/qrdb.v1.UserAuthFactorService/Add":     {"user_authfactors", "add"},
	"/qrdb.v1.UserAuthFactorService/List":    {"user_authfactors", "list"},
	"/qrdb.v1.UserAuthFactorService/Get":     {"user_authfactors", "get"},
	"/qrdb.v1.UserAuthFactorService/Remove":  {"user_authfactors", "remove"},
	"/qrdb.v1.UserAuthFactorService/Rotate":  {"user_authfactors", "rotate"},
	"/qrdb.v1.UserAuthFactorService/Relabel": {"user_authfactors", "relabel"},
	"/qrdb.v1.UserAuthFactorService/Login":   {"user_authfactors", "login"},
}

// grpcResourceAndAction returns the qrdb-canonical (resource, action) for the
// gRPC FullMethod and whether a mapping exists. An unmapped method has ok=false:
// the default-deny authz gate denies it under RequireAuthz.
func grpcResourceAndAction(fullMethod string) (resource, action string, ok bool) {
	if perm, found := grpcMethodPermissions[fullMethod]; found {
		return perm.resource, perm.action, true
	}
	return "", "", false
}

// isPublicGRPCMethod reports whether the gRPC method bypasses authorization.
func isPublicGRPCMethod(fullMethod string) bool {
	return publicGRPCMethods[fullMethod]
}
