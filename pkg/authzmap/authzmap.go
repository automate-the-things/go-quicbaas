// Package authzmap is the one table of the permissions that in-tenant IAM
// operations require. REST routes and gRPC methods both name an Operation
// here instead of carrying their own resource:action, so the grant an
// operation takes cannot depend on the transport that carried the call.
//
// The package imports nothing from pkg/api, so both pkg/api/rest and
// pkg/api/grpc may import it.
//
// Tenant lifecycle operations (create, read, list, update and delete of a
// tenant, suspend and resume, quotas, entitlements, the tenant barrier) are
// not in this table: they keep their cross-scope tenants:* and
// tenant_barrier:* grants in each transport's own map. Nothing in this table
// uses the tenants resource.
package authzmap

import "sort"

// Permission is a resource:action pair.
type Permission struct {
	Resource string
	Action   string
}

// String returns the permission as "resource:action".
func (p Permission) String() string { return p.Resource + ":" + p.Action }

// Operation names one in-tenant IAM operation.
type Operation string

// Users.
const (
	UserCreate Operation = "users.create"
	UserRead   Operation = "users.read"
	UserList   Operation = "users.list"
	UserUpdate Operation = "users.update"
	UserDelete Operation = "users.delete"
)

// Role assignment on a user.
const (
	UserRoleAssign   Operation = "users.roles.assign"
	UserRoleUnassign Operation = "users.roles.unassign"
)

// Sessions of a user.
const (
	SessionRead   Operation = "sessions.read"
	SessionCreate Operation = "sessions.create"
	SessionRevoke Operation = "sessions.revoke"
)

// WebAuthn credentials of a user.
const (
	WebAuthnCredentialList   Operation = "webauthn.list"   // #nosec G101 -- an operation name, not a credential.
	WebAuthnCredentialDelete Operation = "webauthn.delete" // #nosec G101 -- an operation name, not a credential.
)

// Roles.
const (
	RoleCreate    Operation = "roles.create"
	RoleRead      Operation = "roles.read"
	RoleList      Operation = "roles.list"
	RoleUpdate    Operation = "roles.update"
	RoleDelete    Operation = "roles.delete"
	RoleReconcile Operation = "roles.reconcile"
)

// Registered applications (OAuth clients).
const (
	AppCreate       Operation = "apps.create"
	AppRead         Operation = "apps.read"
	AppList         Operation = "apps.list"
	AppUpdate       Operation = "apps.update"
	AppRotateSecret Operation = "apps.rotate_secret" // #nosec G101 -- an operation name, not a credential.
	AppDelete       Operation = "apps.delete"
)

// Policies.
const (
	PolicyCreate               Operation = "policies.create"
	PolicyRead                 Operation = "policies.read"
	PolicyList                 Operation = "policies.list"
	PolicyUpdate               Operation = "policies.update"
	PolicyDelete               Operation = "policies.delete"
	PolicyTest                 Operation = "policies.test"
	PolicyValidate             Operation = "policies.validate"
	PolicySimulate             Operation = "policies.simulate"
	PolicyEffectivePermissions Operation = "policies.effective_permissions"
)

// Federation identity providers and the account links that use them.
const (
	ProviderCreate Operation = "providers.create"
	ProviderRead   Operation = "providers.read"
	ProviderList   Operation = "providers.list"
	ProviderUpdate Operation = "providers.update"
	ProviderDelete Operation = "providers.delete"
	LinkCreate     Operation = "links.create"
	LinkList       Operation = "links.list"
	LinkDelete     Operation = "links.delete"
)

// GDPR consent, deletion and export requests.
const (
	ConsentGrant    Operation = "gdpr.consent.grant"
	ConsentWithdraw Operation = "gdpr.consent.withdraw"
	ConsentRead     Operation = "gdpr.consent.read"
	ConsentList     Operation = "gdpr.consent.list"
	DeletionRequest Operation = "gdpr.deletion.request"
	DeletionRead    Operation = "gdpr.deletion.read"
	DeletionCancel  Operation = "gdpr.deletion.cancel"
	ExportRequest   Operation = "gdpr.export.request"
	ExportRead      Operation = "gdpr.export.read"
)

// Multi-factor authentication of a user.
const (
	MFAList            Operation = "mfa.list"
	MFAEnroll          Operation = "mfa.enroll"
	MFAVerify          Operation = "mfa.verify"
	MFAChallenge       Operation = "mfa.challenge"
	MFAVerifyChallenge Operation = "mfa.verify_challenge"
	MFARevoke          Operation = "mfa.revoke"
	MFABackupCodesRead Operation = "mfa.backup_codes.read"
	MFABackupCodesNew  Operation = "mfa.backup_codes.regenerate"
)

// operations is the table: each in-tenant IAM operation and the permission
// it requires.
//
// Resource choice:
//   - users, roles, sessions, WebAuthn credentials and account links act on
//     a user or a role, so they take qrdb's users:* and roles:* (the values
//     gRPC IAMService and QuicBaaS role RPCs already required);
//   - MFA acts on a user's authentication factors, so it takes qrdb's
//     authfactor:* (enroll, verify, challenge, list, revoke);
//   - apps, policies, identity providers and GDPR requests have no qrdb
//     resource, so they take apps:*, policies:*, identity_providers:*,
//     consents:* and gdpr:*, registered self-scoped in pkg/permission and
//     granted by default to the tenant administrator role only.
var operations = map[Operation]Permission{
	UserCreate: {"users", "create"},
	UserRead:   {"users", "read"},
	UserList:   {"users", "list"},
	UserUpdate: {"users", "update"},
	UserDelete: {"users", "delete"},

	UserRoleAssign:   {"roles", "assign"},
	UserRoleUnassign: {"roles", "unassign"},

	SessionRead:   {"users", "read"},
	SessionCreate: {"users", "update"},
	SessionRevoke: {"users", "update"},

	WebAuthnCredentialList:   {"users", "read"},
	WebAuthnCredentialDelete: {"users", "delete"},

	RoleCreate: {"roles", "create"},
	RoleRead:   {"roles", "read"},
	RoleList:   {"roles", "list"},
	RoleUpdate: {"roles", "update"},
	RoleDelete: {"roles", "delete"},
	// ReconcileRoles takes roles:create: a dedicated verb would be absent
	// from every role seeded before it existed, locking out its own remedy.
	RoleReconcile: {"roles", "create"},

	AppCreate:       {"apps", "create"},
	AppRead:         {"apps", "read"},
	AppList:         {"apps", "list"},
	AppUpdate:       {"apps", "update"},
	AppRotateSecret: {"apps", "update"},
	AppDelete:       {"apps", "delete"},

	PolicyCreate:               {"policies", "create"},
	PolicyRead:                 {"policies", "read"},
	PolicyList:                 {"policies", "list"},
	PolicyUpdate:               {"policies", "update"},
	PolicyDelete:               {"policies", "delete"},
	PolicyTest:                 {"policies", "test"},
	PolicyValidate:             {"policies", "test"},
	PolicySimulate:             {"policies", "test"},
	PolicyEffectivePermissions: {"policies", "test"},

	ProviderCreate: {"identity_providers", "create"},
	ProviderRead:   {"identity_providers", "read"},
	ProviderList:   {"identity_providers", "list"},
	ProviderUpdate: {"identity_providers", "update"},
	ProviderDelete: {"identity_providers", "delete"},
	// Creating an account link keeps the tenant-admin grant (owner ruling
	// 361c): a user-profile editor cannot attach a foreign credential.
	LinkCreate: {"tenants", "create"},
	LinkList:   {"users", "read"},
	// REST's handler admits the verified account owner and asks
	// tenants:delete for another user's link; gRPC UnlinkAccount has no
	// verified-self exemption and stays in pkg/api/grpc's static table with
	// tenants:delete, so it is not in grpcMethods.
	LinkDelete: {"users", "update"},

	// Consent, deletion and MFA routes under .../users/{user_id}/ take the
	// grants MCP's quicbaas_iam_user_* tools take (go-quicbaas#3130).
	ConsentGrant:    {"users", "update"},
	ConsentWithdraw: {"users", "update"},
	ConsentRead:     {"users", "read"},
	ConsentList:     {"users", "read"},
	DeletionRequest: {"users", "delete"},
	DeletionRead:    {"users", "read"},
	DeletionCancel:  {"users", "delete"},
	ExportRequest:   {"gdpr", "request_export"},
	ExportRead:      {"gdpr", "read"},

	MFAList:            {"users", "read"},
	MFAEnroll:          {"users", "update"},
	MFAVerify:          {"users", "update"},
	MFAChallenge:       {"users", "update"},
	MFAVerifyChallenge: {"users", "update"},
	MFARevoke:          {"users", "delete"},
	MFABackupCodesRead: {"users", "read"},
	MFABackupCodesNew:  {"authfactor", "enroll"},
}

const tenantPrefix = "/api/v1/tenants/{tenant_id}"

// restRoutes maps each in-tenant IAM REST route ("METHOD /path") to its
// operation.
var restRoutes = map[string]Operation{
	"POST " + tenantPrefix + "/users/":            UserCreate,
	"GET " + tenantPrefix + "/users/":             UserList,
	"GET " + tenantPrefix + "/users/{user_id}":    UserRead,
	"PUT " + tenantPrefix + "/users/{user_id}":    UserUpdate,
	"DELETE " + tenantPrefix + "/users/{user_id}": UserDelete,

	"POST " + tenantPrefix + "/users/{user_id}/roles":          UserRoleAssign,
	"DELETE " + tenantPrefix + "/users/{user_id}/roles/{role}": UserRoleUnassign,

	"GET " + tenantPrefix + "/users/{user_id}/sessions/":    SessionRead,
	"POST " + tenantPrefix + "/users/{user_id}/sessions/":   SessionCreate,
	"DELETE " + tenantPrefix + "/users/{user_id}/sessions/": SessionRevoke,

	"GET " + tenantPrefix + "/users/{user_id}/webauthn/credentials/":                   WebAuthnCredentialList,
	"DELETE " + tenantPrefix + "/users/{user_id}/webauthn/credentials/":                WebAuthnCredentialDelete,
	"DELETE " + tenantPrefix + "/users/{user_id}/webauthn/credentials/{credential_id}": WebAuthnCredentialDelete,

	"POST " + tenantPrefix + "/roles/":            RoleCreate,
	"GET " + tenantPrefix + "/roles/":             RoleList,
	"GET " + tenantPrefix + "/roles/{role_id}":    RoleRead,
	"PUT " + tenantPrefix + "/roles/{role_id}":    RoleUpdate,
	"DELETE " + tenantPrefix + "/roles/{role_id}": RoleDelete,
	"POST " + tenantPrefix + "/roles/reconcile":   RoleReconcile,

	"POST " + tenantPrefix + "/apps/":                          AppCreate,
	"GET " + tenantPrefix + "/apps/":                           AppList,
	"GET " + tenantPrefix + "/apps/{client_id}":                AppRead,
	"PUT " + tenantPrefix + "/apps/{client_id}":                AppUpdate,
	"POST " + tenantPrefix + "/apps/{client_id}/rotate-secret": AppRotateSecret,
	"DELETE " + tenantPrefix + "/apps/{client_id}":             AppDelete,

	"POST " + tenantPrefix + "/policies/":                      PolicyCreate,
	"GET " + tenantPrefix + "/policies/":                       PolicyList,
	"GET " + tenantPrefix + "/policies/{policy_name}":          PolicyRead,
	"PUT " + tenantPrefix + "/policies/{policy_name}":          PolicyUpdate,
	"DELETE " + tenantPrefix + "/policies/{policy_name}":       PolicyDelete,
	"POST " + tenantPrefix + "/policies/test":                  PolicyTest,
	"POST " + tenantPrefix + "/policies/validate":              PolicyValidate,
	"POST " + tenantPrefix + "/policies/simulate":              PolicySimulate,
	"POST " + tenantPrefix + "/policies/effective-permissions": PolicyEffectivePermissions,

	"POST " + tenantPrefix + "/providers/":                            ProviderCreate,
	"GET " + tenantPrefix + "/providers/":                             ProviderList,
	"GET " + tenantPrefix + "/providers/{provider_id}":                ProviderRead,
	"PUT " + tenantPrefix + "/providers/{provider_id}":                ProviderUpdate,
	"DELETE " + tenantPrefix + "/providers/{provider_id}":             ProviderDelete,
	"POST " + tenantPrefix + "/users/{user_id}/links/":                LinkCreate,
	"GET " + tenantPrefix + "/users/{user_id}/links/":                 LinkList,
	"DELETE " + tenantPrefix + "/users/{user_id}/links/{provider_id}": LinkDelete,

	"POST " + tenantPrefix + "/users/{user_id}/gdpr/consent":                    ConsentGrant,
	"PUT " + tenantPrefix + "/users/{user_id}/gdpr/consent/{purpose}/withdraw":  ConsentWithdraw,
	"DELETE " + tenantPrefix + "/users/{user_id}/gdpr/consent/{purpose}":        ConsentWithdraw,
	"GET " + tenantPrefix + "/users/{user_id}/gdpr/consent/{purpose}":           ConsentRead,
	"GET " + tenantPrefix + "/users/{user_id}/gdpr/consents":                    ConsentList,
	"POST " + tenantPrefix + "/users/{user_id}/gdpr/deletion":                   DeletionRequest,
	"GET " + tenantPrefix + "/users/{user_id}/gdpr/deletion/{deletion_id}":      DeletionRead,
	"DELETE " + tenantPrefix + "/users/{user_id}/gdpr/deletion/{deletion_id}":   DeletionCancel,
	"POST " + tenantPrefix + "/users/{user_id}/gdpr/export":                     ExportRequest,
	"GET " + tenantPrefix + "/users/{user_id}/gdpr/export/{export_id}":          ExportRead,
	"GET " + tenantPrefix + "/users/{user_id}/gdpr/export/{export_id}/download": ExportRead,

	"GET " + tenantPrefix + "/users/{user_id}/mfa/":                          MFAList,
	"POST " + tenantPrefix + "/users/{user_id}/mfa/enroll":                   MFAEnroll,
	"POST " + tenantPrefix + "/users/{user_id}/mfa/verify":                   MFAVerify,
	"POST " + tenantPrefix + "/users/{user_id}/mfa/challenge":                MFAChallenge,
	"POST " + tenantPrefix + "/users/{user_id}/mfa/verify-challenge":         MFAVerifyChallenge,
	"DELETE " + tenantPrefix + "/users/{user_id}/mfa/":                       MFARevoke,
	"DELETE " + tenantPrefix + "/users/{user_id}/mfa/enroll/{enrollment_id}": MFARevoke,
	"GET " + tenantPrefix + "/users/{user_id}/mfa/backup-codes":              MFABackupCodesRead,
	"POST " + tenantPrefix + "/users/{user_id}/mfa/backup-codes":             MFABackupCodesNew,
}

const (
	iamSvc        = "/quicbaas.iam.v1.IAMService/"
	federationSvc = "/quicbaas.iam.v1.FederationService/"
	quicbaasSvc   = "/quicbaas.v1.QuicBaaS/"
)

// grpcMethods maps each gRPC twin of an in-tenant IAM operation (full
// method name) to its operation. Methods with no entry here keep their own
// mapping in pkg/api/grpc (or stay unmapped and default-denied).
var grpcMethods = map[string]Operation{
	iamSvc + "CreateUser":                UserCreate,
	iamSvc + "GetUser":                   UserRead,
	iamSvc + "GetUserByUsername":         UserRead,
	iamSvc + "ListUsers":                 UserList,
	iamSvc + "DeleteUser":                UserDelete,
	iamSvc + "ListWebAuthnCredentials":   WebAuthnCredentialList,
	iamSvc + "DeleteWebAuthnCredential":  WebAuthnCredentialDelete,
	iamSvc + "DeleteWebAuthnCredentials": WebAuthnCredentialDelete,
	iamSvc + "ReconcileRoles":            RoleReconcile,

	quicbaasSvc + "CreateRole": RoleCreate,
	quicbaasSvc + "DeleteRole": RoleDelete,
	quicbaasSvc + "ListRoles":  RoleList,
	quicbaasSvc + "AssignRole": UserRoleAssign,
	quicbaasSvc + "RevokeRole": UserRoleUnassign,

	iamSvc + "RegisterApp":     AppCreate,
	iamSvc + "GetApp":          AppRead,
	iamSvc + "ListApps":        AppList,
	iamSvc + "UpdateApp":       AppUpdate,
	iamSvc + "DeleteApp":       AppDelete,
	iamSvc + "RotateAppSecret": AppRotateSecret,

	iamSvc + "CreatePolicy":   PolicyCreate,
	iamSvc + "GetPolicy":      PolicyRead,
	iamSvc + "ListPolicies":   PolicyList,
	iamSvc + "UpdatePolicy":   PolicyUpdate,
	iamSvc + "DeletePolicy":   PolicyDelete,
	iamSvc + "TestPolicy":     PolicyTest,
	iamSvc + "ValidatePolicy": PolicyValidate,

	iamSvc + "GrantConsent":     ConsentGrant,
	iamSvc + "WithdrawConsent":  ConsentWithdraw,
	iamSvc + "GetConsent":       ConsentRead,
	iamSvc + "ListUserConsents": ConsentList,
	iamSvc + "RequestDeletion":  DeletionRequest,

	federationSvc + "CreateProvider": ProviderCreate,
	federationSvc + "GetProvider":    ProviderRead,
	federationSvc + "ListProviders":  ProviderList,
	federationSvc + "UpdateProvider": ProviderUpdate,
	federationSvc + "DeleteProvider": ProviderDelete,
	federationSvc + "LinkAccount":    LinkCreate,
	federationSvc + "GetUserLinks":   LinkList,
}

// For returns the permission an operation requires.
func For(op Operation) (Permission, bool) {
	p, ok := operations[op]
	return p, ok
}

// RESTOperation returns the operation of a REST route key ("METHOD /path").
func RESTOperation(route string) (Operation, bool) {
	op, ok := restRoutes[route]
	return op, ok
}

// GRPCOperation returns the operation of a gRPC full method name.
func GRPCOperation(method string) (Operation, bool) {
	op, ok := grpcMethods[method]
	return op, ok
}

// RESTRoutes returns a copy of the REST route table, resolved to
// permissions.
func RESTRoutes() map[string]Permission { return resolve(restRoutes) }

// GRPCMethods returns a copy of the gRPC method table, resolved to
// permissions.
func GRPCMethods() map[string]Permission { return resolve(grpcMethods) }

// Operations returns every operation in the table, sorted.
func Operations() []Operation {
	ops := make([]Operation, 0, len(operations))
	for op := range operations {
		ops = append(ops, op)
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i] < ops[j] })
	return ops
}

// Permissions returns every distinct permission the table names, sorted.
func Permissions() []Permission {
	seen := map[Permission]bool{}
	var out []Permission
	for _, p := range operations {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func resolve(keys map[string]Operation) map[string]Permission {
	out := make(map[string]Permission, len(keys))
	for key, op := range keys {
		p, ok := operations[op]
		if !ok {
			panic("authzmap: " + key + " names operation " + string(op) + " with no permission")
		}
		out[key] = p
	}
	return out
}
