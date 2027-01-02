// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"context"
	stderrors "errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// IAMServer implements the IAM gRPC service.
type IAMServer struct {
	iampb.UnimplementedIAMServiceServer
	iamService IAMService
	logger     *logger.Logger

	// inviteOrigin is the origin activation links are built under: the one
	// the WebAuthn relying party accepts. Empty leaves invite_url unset.
	inviteOrigin string

	// roleAuthorizer checks the request-dependent permissions the method
	// annotation cannot carry (roles:assign when UpdateUser names roles), so
	// the check holds on every gRPC listener, not only the legacy one. Nil
	// refuses such requests (fail closed).
	roleAuthorizer GRPCValidatorAuthorizer

	// callers resolves the authenticated caller to its qrdb account, the id
	// a deletion request and its cancellation are recorded under. Nil
	// refuses those calls.
	callers service.CallerAccountResolver
	// argumentAuthz resolves go-qrdb's authorizer for the permissions a user
	// write's own arguments demand (SetArgumentAuthorizer).
	argumentAuthz func() qrdbsdk.Authorizer
}

// IAMService defines the interface for IAM operations.
// This will be implemented by the service layer.
type IAMService interface {
	// Tenant operations
	//
	// CreateTenant takes the full CreateTenantOptions rather than an
	// *iam.Tenant because a tenant's engine-side provisioning knobs
	// (isolation strategy, engine quotas, engine entitlements) are creation
	// inputs that have no home on the persisted Tenant record — passing a
	// Tenant would silently drop them.
	CreateTenant(ctx context.Context, opts iam.CreateTenantOptions) (*iam.Tenant, error)
	GetTenant(ctx context.Context, id string) (*iam.Tenant, error)
	UpdateTenant(ctx context.Context, tenant *iam.Tenant) (*iam.Tenant, error)
	DeleteTenant(ctx context.Context, id string) error
	ListTenants(ctx context.Context, limit, offset int) ([]*iam.Tenant, int, error)
	ProvisionTenant(ctx context.Context, req *service.IAMProvisionTenantRequest) (*service.IAMProvisionTenantResponse, error)

	// User operations
	//
	// CreateUser returns, for a user created pending, the one-time invite
	// token and its record; both are empty for any other lifecycle.
	CreateUser(ctx context.Context, user *iam.User, inviteTTL time.Duration) (*iam.User, string, *iam.InviteRecord, error)
	GetUser(ctx context.Context, tenantID, userID string) (*iam.User, error)
	GetUserByUsername(ctx context.Context, tenantID, username string) (*iam.User, error)
	UpdateUser(ctx context.Context, user *iam.User) (*iam.User, error)
	ApproveUser(ctx context.Context, tenantID string, userID uint64) (*iam.User, error)
	DeleteUser(ctx context.Context, tenantID, userID string) error
	ListUsers(ctx context.Context, tenantID string, limit, offset int, filters map[string]string) ([]*iam.User, int, error)

	// Role operations
	CreateRole(ctx context.Context, role *iam.Role) (*iam.Role, error)
	GetRole(ctx context.Context, tenantID, roleID string) (*iam.Role, error)
	UpdateRole(ctx context.Context, role *iam.Role) (*iam.Role, error)
	DeleteRole(ctx context.Context, tenantID, roleID string) error
	ListRoles(ctx context.Context, tenantID string, limit, offset int) ([]*iam.Role, int, error)
	AssignRole(ctx context.Context, tenantID string, userID uint64, role string) error
	RevokeRole(ctx context.Context, tenantID string, userID uint64, role string) error
	ReconcileBuiltInRoles(ctx context.Context, tenantID string) (*iam.RoleReconcileReport, error)

	// Application operations
	RegisterApp(ctx context.Context, app *iam.Application) (*iam.Application, error)
	GetApp(ctx context.Context, tenantID, clientID string) (*iam.Application, error)
	UpdateApp(ctx context.Context, tenantID, clientID string, opts iam.UpdateAppOptions) (*iam.Application, error)
	DeleteApp(ctx context.Context, tenantID, clientID string) error
	ListApps(ctx context.Context, tenantID string, limit, offset int) ([]*iam.Application, int, error)
	RotateAppSecret(ctx context.Context, tenantID, clientID string) (*iam.Application, error)

	// Policy operations
	CreatePolicy(ctx context.Context, policy *iam.Policy) (*iam.Policy, error)
	GetPolicy(ctx context.Context, tenantID, policyName string) (*iam.Policy, error)
	UpdatePolicy(ctx context.Context, policy *iam.Policy) (*iam.Policy, error)
	DeletePolicy(ctx context.Context, tenantID, policyName string) error
	ListPolicies(ctx context.Context, tenantID string, limit, offset int) ([]*iam.Policy, int, error)
	ValidatePolicy(ctx context.Context, tenantID, name string, specYAML []byte) (bool, []string, error)
	TestPolicy(ctx context.Context, tenantID string, req *iam.CheckRequest) (*iam.CheckResponse, error)

	// Delegated Administration operations
	CreateAdminAssignment(ctx context.Context, opts iam.CreateAdminAssignmentOptions) (*iam.AdminAssignment, error)
	GetAdminAssignment(ctx context.Context, id string) (*iam.AdminAssignment, error)
	UpdateAdminAssignment(ctx context.Context, id string, opts iam.UpdateAdminAssignmentOptions) (*iam.AdminAssignment, error)
	DeleteAdminAssignment(ctx context.Context, id string) error
	ListAdminAssignments(ctx context.Context, opts iam.ListAdminAssignmentsOptions) ([]*iam.AdminAssignment, error)
	CheckAdminPermission(ctx context.Context, req *iam.AdminCheckRequest) (*iam.AdminCheckResponse, error)
	StartImpersonation(ctx context.Context, opts *iam.StartImpersonationOptions) (*iam.ImpersonationSession, error)
	EndImpersonation(ctx context.Context, sessionID string) error
	GetActiveImpersonations(ctx context.Context, adminUserID uint64) ([]*iam.ImpersonationSession, error)

	// GDPR Consent operations
	GrantConsent(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose, version string, expiresAt *time.Time, ipAddress, userAgent string) (*iam.Consent, error)
	WithdrawConsent(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose, ipAddress, userAgent string) error
	GetConsent(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose) (*iam.Consent, error)
	ListUserConsents(ctx context.Context, tenantID string, userID uint64) ([]*iam.Consent, error)

	// GDPR Data Export operations
	RequestExport(ctx context.Context, tenantID string, userID, requestedBy uint64, format iam.DataExportFormat, includeCategories, excludeCategories []string) (*iam.DataExportRequest, error)
	GetExportStatus(ctx context.Context, exportID string) (*iam.DataExportRequest, error)
	GenerateExport(ctx context.Context, exportID string) (*iam.UserDataExport, error)

	// GDPR Data Deletion operations
	RequestDeletion(ctx context.Context, tenantID string, userID, requestedBy uint64, reason string, deleteCategories, preserveCategories []string, gracePeriodDays int) (*iam.DataDeletionRequest, error)
	CancelDeletion(ctx context.Context, deletionID, cancelledBy string) error
	ProcessDeletion(ctx context.Context, deletionID string) (*iam.DeletionSummary, error)
	GetDeletionStatus(ctx context.Context, deletionID string) (*iam.DataDeletionRequest, error)
}

// NewIAMServer creates a new IAM gRPC server.
func NewIAMServer(iamService IAMService, log *logger.Logger) *IAMServer {
	return &IAMServer{
		iamService: iamService,
		logger:     log.WithField("component", "iam-grpc-server"),
	}
}

// SetInviteOrigin sets the origin CreateUser builds activation links under.
// It must be the origin the WebAuthn relying party accepts, or the link loads
// and the ceremony is then refused.
func (s *IAMServer) SetInviteOrigin(origin string) {
	s.inviteOrigin = origin
}

// SetRoleAuthorizer sets the authorizer UpdateUser asks for roles:assign
// when a request names roles. Without one such requests are refused.
func (s *IAMServer) SetRoleAuthorizer(authorizer GRPCValidatorAuthorizer) {
	s.roleAuthorizer = authorizer
}

// requireRoleAssign demands roles:assign of the caller's bearer token, as
// the legacy interceptor does for the same request (grpcRequestPermissions),
// so a caller holding only users:update cannot grant itself roles on a
// listener whose interceptor checks only the method annotation.
//
// The grant is bound to the call: it is decided in tenantID, and the
// principal the bearer token resolves to must be the authenticated caller
// already on ctx (the one requireCallerTenant checked) in that same tenant.
// Otherwise a caller authenticated as one principal (for example by its
// certificate) could borrow another principal's or another tenant's
// roles:assign by attaching that principal's token. A call with no bearer
// token, or no authenticated caller on ctx, is refused.
func (s *IAMServer) requireRoleAssign(ctx context.Context, tenantID string) error {
	return s.requireGrant(ctx, tenantID, "roles:assign", "role assignment")
}

// lifecyclePermission is the grant a lifecycle write needs: activating an
// account is REST's approve (users:enable); any other state takes it out of
// service, which is REST's reject (users:disable).
func lifecyclePermission(lifecycle string) methodPermission {
	if iam.Lifecycle(lifecycle) == iam.LifecycleActive {
		return methodPermission{"users", "enable"}
	}
	return methodPermission{"users", "disable"}
}

// requireLifecycleGrant checks, in the handler, the grant a lifecycle write
// needs (lifecyclePermission), bound to the caller and target tenant exactly
// as requireRoleAssign binds roles:assign.
func (s *IAMServer) requireLifecycleGrant(ctx context.Context, tenantID, lifecycle string) error {
	p := lifecyclePermission(lifecycle)
	return s.requireGrant(ctx, tenantID, p.resource+":"+p.action, "lifecycle change")
}

// requireGrant checks that the bearer token carries perm, that it belongs to
// the authenticated caller, and that it is scoped to tenantID.
func (s *IAMServer) requireGrant(ctx context.Context, tenantID, perm, what string) error {
	if s.roleAuthorizer == nil {
		return status.Errorf(codes.PermissionDenied, "%s requires %s and no authorizer is configured", what, perm)
	}
	token := bearerFromContext(ctx)
	if token == "" {
		return status.Errorf(codes.Unauthenticated, "%s requires a bearer token carrying %s", what, perm)
	}
	granted, err := s.roleAuthorizer.Authorize(ctx, token, perm, "", "", "")
	if err != nil {
		return validatorGRPCStatus(err)
	}
	caller, ok := auth.SubjectFromContext(ctx)
	if !ok || !caller.Authenticated || caller.ID == "" || granted == nil {
		return status.Errorf(codes.PermissionDenied, "%s requires the authenticated caller to hold %s", what, perm)
	}
	if !s.samePrincipal(ctx, tenantID, caller, granted) {
		return status.Errorf(codes.PermissionDenied, "%s requires the authenticated caller to hold %s: the bearer token names another principal", what, perm)
	}
	if tenantID == "" || granted.TenantID != tenantID || (caller.TenantID != "" && caller.TenantID != tenantID) {
		return status.Errorf(codes.PermissionDenied, "%s requires %s in the target tenant", what, perm)
	}
	return nil
}

// samePrincipal reports whether the bearer token's principal is the
// authenticated caller. The immutable user ID decides it: the subject strings
// differ for one account across authenticators (a certificate caller is named
// by its username, a session token by its email, a generated token by its
// decimal user ID). A certificate caller carries no user ID, so its username
// is resolved to one in the target tenant. When no user ID is known for both
// sides, only equal subject strings match.
func (s *IAMServer) samePrincipal(ctx context.Context, tenantID string, caller interfaces.Subject, granted *platformtoken.AuthorizedContext) bool {
	callerUserID := caller.UserID
	if callerUserID == 0 && caller.IDKind == interfaces.SubjectIDUsername && tenantID != "" && s.iamService != nil {
		if user, err := s.iamService.GetUserByUsername(ctx, tenantID, caller.ID); err == nil && user != nil {
			callerUserID = user.ID
		}
	}
	if granted.UserID != 0 && callerUserID != 0 {
		return granted.UserID == callerUserID
	}
	return granted.Subject == caller.ID
}

// SetCallerAccounts sets the resolver that maps the authenticated caller to
// its qrdb account. RequestDeletion and CancelDeletion record that account
// as the actor and are refused while it is unset.
func (s *IAMServer) SetCallerAccounts(callers service.CallerAccountResolver) {
	s.callers = callers
}

// callerAccountID returns the qrdb account id of the authenticated caller,
// in any tenant, the system tenant included. No authenticated principal is
// Unauthenticated, no resolver Internal, and a principal that names no user
// account PermissionDenied.
func (s *IAMServer) callerAccountID(ctx context.Context) (uint64, error) {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated || subject.ID == "" {
		return 0, status.Error(codes.Unauthenticated, "caller is not authenticated")
	}
	// A service token names no account: its subject may equal a username or
	// email in the tenant, and resolving it would record that user as the
	// actor of what the service did.
	if auth.IsUnboundTokenSubject(qrdbsdk.IdentityFromContext(ctx)) {
		return 0, status.Error(codes.PermissionDenied, "caller is not a user")
	}
	if s.callers == nil {
		return 0, status.Error(codes.Internal, "caller account resolution not available")
	}
	userID, err := s.callers.ResolveCallerAccount(ctx, subject)
	if err != nil {
		if service.IsCallerAccountRefused(err) {
			return 0, status.Error(codes.PermissionDenied, "caller is not a user")
		}
		return 0, convertIAMError(err)
	}
	return userID, nil
}

// SetArgumentAuthorizer installs go-qrdb's authorizer, resolved per call
// because the node builds it after the server, to decide the permissions a
// user write's own arguments demand (roles, attributes, lifecycle). Without
// one those writes are refused.
func (s *IAMServer) SetArgumentAuthorizer(resolve func() qrdbsdk.Authorizer) {
	s.argumentAuthz = resolve
}

// authorizeArguments asks go-qrdb's authorizer, in tenantID, for every
// permission req's own arguments demand on top of fullMethod's descriptor
// permission (grpcArgumentPermissionsFor). It lives in the handler so every
// listener that serves this IAMServer enforces it, including the unified
// module, which checks only the descriptor permission. It fails closed: a
// request the table cannot read, a caller with no identity, and a missing
// authorizer are each refused. The identity is go-qrdb's on the unified path
// and, on the legacy path, the token-validated subject the interceptor bound.
//
// The token and the PDP must both allow (docs/authorization/architecture.md:31).
// On the legacy path authorizeGRPCArguments already held each permission to
// the token's scp. On the unified path nothing did, so each permission is
// checked here against the identity's verified scope, with the validator's
// wildcard rules, before the authorizer is asked. The scope is read from this
// identity, before the authorizer's own copy drops it.
//
// The scope ceiling binds an identity a quicbaas token authenticated (marked
// by auth.MarkTokenSubject) or one carrying token scopes; a token identity
// with an empty scope list is refused. A go-qrdb certificate identity carries
// no scope list, and the authorizer alone decides it.
//
// On the unified path the method's own permission (users:create,
// users:update) is asked here too, first, under the same scope ceiling and
// through the same authorizer. go-qrdb's descriptor check counts the scopes
// granted at token issuance as grants, while the authorizer decides on the
// user's current stored roles, so a grant revoked since issuance no longer
// authorizes even a profile-only write. On the legacy path the interceptor
// has already passed the method permission, and a request with no argument
// permissions asks nothing more.
func (s *IAMServer) authorizeArguments(ctx context.Context, fullMethod, tenantID string, req interface{}) error {
	perms, err := grpcArgumentPermissionsFor(fullMethod, req)
	if err != nil {
		return status.Error(codes.PermissionDenied, "permission denied")
	}
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity != nil {
		resource, action, ok := grpcResourceAndAction(fullMethod)
		if !ok {
			return status.Error(codes.PermissionDenied, "permission denied")
		}
		perms = append([]string{resource + ":" + action}, perms...)
	}
	return s.authorizeStoredPermissions(ctx, identity, tenantID, perms)
}

// authorizeStoredPermissions asks go-qrdb's authorizer, in tenantID, for
// each of perms on the caller's current stored grants, so a grant revoked
// since the token was issued no longer authorizes. identity is go-qrdb's on
// the unified path (held to its token scope first, as authorizeArguments
// describes) and nil on the legacy path, where the token-validated subject
// the interceptor bound is asked. It fails closed: a caller with no identity
// and a missing authorizer are refused.
func (s *IAMServer) authorizeStoredPermissions(ctx context.Context, identity *qrdbsdk.Identity, tenantID string, perms []string) error {
	if len(perms) == 0 {
		return nil
	}
	if identity != nil && (auth.IsTokenSubject(identity) || len(identity.ScopePermissions) > 0) {
		scope := &platformtoken.AuthorizedContext{Scopes: identity.ScopePermissions}
		for _, perm := range perms {
			if !scope.HasScope(perm) {
				return status.Error(codes.PermissionDenied, "permission denied")
			}
		}
	}
	if identity == nil {
		subj, ok := auth.SubjectFromContext(ctx)
		if !ok || !subj.Authenticated {
			return status.Error(codes.Unauthenticated, "authentication required")
		}
		identity = &qrdbsdk.Identity{Subject: subj.ID, TenantID: subj.TenantID, Roles: subj.Roles}
	}
	var authz qrdbsdk.Authorizer
	if s.argumentAuthz != nil {
		authz = s.argumentAuthz()
	}
	if authz == nil {
		return status.Error(codes.PermissionDenied, "permission denied")
	}
	tctx := qrdbsdk.ContextWithTenant(ctx, tenantID)
	for _, perm := range perms {
		resource, action, ok := strings.Cut(perm, ":")
		if !ok {
			return status.Error(codes.PermissionDenied, "permission denied")
		}
		if err := authz.Authorize(tctx, identity, resource, action); err != nil {
			return rbacGRPCStatus(err)
		}
	}
	return nil
}

// =============================================================================
// Tenant Operations
// =============================================================================

// CreateTenant creates a new tenant.
func (s *IAMServer) CreateTenant(ctx context.Context, req *iampb.CreateTenantRequest) (*iampb.Tenant, error) {
	s.logger.WithField("tenant_id", req.Id).Debug("Processing CreateTenant request")

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant id is required")
	}
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant name is required")
	}

	opts := iam.CreateTenantOptions{
		ID:                 req.Id,
		Name:               req.Name,
		IsolationType:      qrdbsdk.TenantIsolationType(req.IsolationType),
		EngineQuotas:       engineQuotasFromProto(req.EngineQuotas),
		EngineEntitlements: engineEntitlementsFromProto(req.EngineEntitlements),
	}

	if req.Settings != nil {
		settings := iam.TenantSettings{
			MaxUsers:      int(req.Settings.GetMaxUsers()),
			MFAPolicy:     &iam.MFAPolicy{Required: req.Settings.GetMfaRequired()},
			DisplayName:   req.Settings.GetDisplayName(),
			NamedNetworks: make(map[string][]string),
		}

		for name, cidr := range req.Settings.NamedNetworks {
			settings.NamedNetworks[name] = []string{cidr}
		}
		opts.Settings = &settings
	}

	created, err := s.iamService.CreateTenant(ctx, opts)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertTenantToProto(created)
}

// GetTenant retrieves a tenant by ID.
func (s *IAMServer) GetTenant(ctx context.Context, req *iampb.GetTenantRequest) (*iampb.Tenant, error) {
	s.logger.WithField("tenant_id", req.Id).Debug("Processing GetTenant request")

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant id is required")
	}
	if _, _, err := tenantctx.AdminTarget(ctx, "grpc.iam.tenant", req.Id); err != nil {
		return nil, convertIAMError(err)
	}

	tenant, err := s.iamService.GetTenant(ctx, req.Id)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertTenantToProto(tenant)
}

// UpdateTenant updates an existing tenant.
func (s *IAMServer) UpdateTenant(ctx context.Context, req *iampb.UpdateTenantRequest) (*iampb.Tenant, error) {
	s.logger.WithField("tenant_id", req.Id).Debug("Processing UpdateTenant request")

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant id is required")
	}
	if _, _, err := tenantctx.AdminTarget(ctx, "grpc.iam.tenant", req.Id); err != nil {
		return nil, convertIAMError(err)
	}

	updated, err := s.updateTenantFields(ctx, req)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertTenantToProto(updated)
}

// tenantPatcher is the capability of an IAMService that changes the fields of
// a tenant that opts sets and keeps the others, in one atomic step.
type tenantPatcher interface {
	patchTenant(ctx context.Context, id string, opts iam.UpdateTenantOptions) (*iam.Tenant, error)
}

// updateTenantFields changes the fields of a tenant that req sets and keeps
// the others (#1518).
func (s *IAMServer) updateTenantFields(ctx context.Context, req *iampb.UpdateTenantRequest) (*iam.Tenant, error) {
	if patcher, ok := s.iamService.(tenantPatcher); ok {
		opts := iam.UpdateTenantOptions{SettingsUpdate: tenantSettingsUpdateFromProto(req.Settings)}
		if req.Name != "" {
			opts.Name = &req.Name
		}
		return patcher.patchTenant(ctx, req.Id, opts)
	}

	// IAMService.UpdateTenant replaces the name and settings whole: start from
	// the stored tenant so a field the request leaves unset is not lost.
	current, err := s.iamService.GetTenant(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	tenant := *current
	if req.Name != "" {
		tenant.Name = req.Name
	}
	if req.Settings != nil {
		tenant.Settings = applyTenantSettingsUpdate(tenant.Settings, req.Settings)
	}
	return s.iamService.UpdateTenant(ctx, &tenant)
}

// applyTenantSettingsUpdate applies the set fields of an update's settings
// over the stored settings. The scalars are optional: a present field is
// applied, including false and 0, and an absent one leaves the stored
// setting unchanged.
func applyTenantSettingsUpdate(stored iam.TenantSettings, update *iampb.TenantSettings) iam.TenantSettings {
	settings := stored
	if update.MaxUsers != nil {
		settings.MaxUsers = int(update.GetMaxUsers())
	}
	if update.MfaRequired != nil {
		policy := iam.MFAPolicy{}
		if stored.MFAPolicy != nil {
			policy = *stored.MFAPolicy
		}
		policy.Required = update.GetMfaRequired()
		settings.MFAPolicy = &policy
	}
	if len(update.NamedNetworks) > 0 {
		settings.NamedNetworks = make(map[string][]string, len(update.NamedNetworks))
		for name, cidr := range update.NamedNetworks {
			settings.NamedNetworks[name] = []string{cidr}
		}
	}
	if update.DisplayName != nil {
		settings.DisplayName = update.GetDisplayName()
	}
	return settings
}

// tenantSettingsUpdateFromProto converts the settings of an update. The
// scalars are optional: a present one is applied, including false and 0, and
// an absent one keeps the stored setting. So does an empty network map, which
// the wire cannot tell from an absent one.
func tenantSettingsUpdateFromProto(update *iampb.TenantSettings) *iam.TenantSettingsUpdate {
	if update == nil {
		return nil
	}
	settings := &iam.TenantSettingsUpdate{
		MFARequired: update.MfaRequired,
		DisplayName: update.DisplayName,
	}
	if update.MaxUsers != nil {
		maxUsers := int(update.GetMaxUsers())
		settings.MaxUsers = &maxUsers
	}
	if len(update.NamedNetworks) > 0 {
		settings.NamedNetworks = make(map[string][]string, len(update.NamedNetworks))
		for name, cidr := range update.NamedNetworks {
			settings.NamedNetworks[name] = []string{cidr}
		}
	}
	return settings
}

// DeleteTenant deletes a tenant.
func (s *IAMServer) DeleteTenant(ctx context.Context, req *iampb.DeleteTenantRequest) (*iampb.DeleteTenantResponse, error) {
	s.logger.WithField("tenant_id", req.Id).Info("Processing DeleteTenant request")

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant id is required")
	}
	if _, _, err := tenantctx.AdminTarget(ctx, "grpc.iam.tenant", req.Id); err != nil {
		return nil, convertIAMError(err)
	}

	err := s.iamService.DeleteTenant(ctx, req.Id)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.DeleteTenantResponse{Success: true}, nil
}

// ListTenants lists all tenants with pagination.
func (s *IAMServer) ListTenants(ctx context.Context, req *iampb.ListTenantsRequest) (*iampb.ListTenantsResponse, error) {
	s.logger.Debug("Processing ListTenants request")

	limit := int(req.Limit)
	if limit == 0 {
		limit = 100
	}
	offset := int(req.Offset)

	tenants, total, err := s.iamService.ListTenants(ctx, limit, offset)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbTenants := make([]*iampb.Tenant, 0, len(tenants))
	for _, tenant := range tenants {
		converted, err := convertTenantToProto(tenant)
		if err != nil {
			return nil, err
		}
		pbTenants = append(pbTenants, converted)
	}

	total32, err := responseInt32("total", total)
	if err != nil {
		return nil, err
	}

	return &iampb.ListTenantsResponse{
		Tenants: pbTenants,
		Total:   total32,
	}, nil
}

// =============================================================================
// User Operations
// =============================================================================

// CreateUser creates a new user.
func (s *IAMServer) CreateUser(ctx context.Context, req *iampb.CreateUserRequest) (*iampb.User, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"email":     req.Email,
	}).Debug("Processing CreateUser request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if err := s.authorizeArguments(ctx, iampb.IAMService_CreateUser_FullMethodName, req.TenantId, req); err != nil {
		return nil, err
	}
	if req.Email == "" {
		return nil, status.Error(codes.InvalidArgument, "email is required")
	}
	if err := iam.RequireNamedRole(req.Roles); err != nil {
		return nil, convertIAMError(err)
	}

	user := &iam.User{
		TenantID:    req.TenantId,
		Email:       req.Email,
		Username:    req.Username,
		Name:        req.Name,
		Roles:       req.Roles,
		AuthMethods: req.AuthMethods,
		Lifecycle:   iam.Lifecycle(req.Lifecycle),
	}

	if len(req.Attributes) > 0 {
		user.Attributes = make(map[string]string, len(req.Attributes))
		for k, v := range req.Attributes {
			user.Attributes[k] = v
		}
	}

	inviteTTL := time.Duration(req.InviteExpiryHours) * time.Hour
	created, inviteToken, invite, err := s.iamService.CreateUser(ctx, user, inviteTTL)
	if err != nil {
		return nil, convertIAMError(err)
	}

	resp := convertUserToProto(created)
	if inviteToken != "" {
		resp.InviteToken = inviteToken
		if s.inviteOrigin != "" {
			resp.InviteUrl = iam.InviteURL(s.inviteOrigin, created.TenantID, inviteToken)
		}
		if invite != nil {
			resp.InviteExpiresAt = timestamppb.New(invite.ExpiresAt)
		}
	}
	return resp, nil
}

// GetUser retrieves a user by ID. The RPC takes users:read, and
// requireCallerTenant refuses a foreign or absent tenant.
func (s *IAMServer) GetUser(ctx context.Context, req *iampb.GetUserRequest) (*iampb.User, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Debug("Processing GetUser request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}

	user, err := s.iamService.GetUser(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertUserToProto(user), nil
}

// GetUserByUsername is the tenant-scoped username lookup. Like GetUser the RPC
// takes users:read. An empty tenant_id names the caller's own tenant; a foreign
// or absent caller tenant is refused.
func (s *IAMServer) GetUserByUsername(ctx context.Context, req *iampb.GetUserByUsernameRequest) (*iampb.User, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"username":  req.Username,
	}).Debug("Processing GetUserByUsername request")

	tenantID, err := targetTenant(ctx, "grpc.IAM", req.TenantId)
	if err != nil {
		return nil, err
	}
	if req.Username == "" {
		return nil, status.Error(codes.InvalidArgument, "username is required")
	}

	user, err := s.iamService.GetUserByUsername(ctx, tenantID, req.Username)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertUserToProto(user), nil
}

// UpdateUser updates an existing user.
func (s *IAMServer) UpdateUser(ctx context.Context, req *iampb.UpdateUserRequest) (*iampb.User, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Debug("Processing UpdateUser request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if err := s.authorizeArguments(ctx, iampb.IAMService_UpdateUser_FullMethodName, req.TenantId, req); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	// Attributes are authorization data: writing them needs roles:assign
	// exactly as naming roles does, checked before any write.
	if len(req.GetRoles()) > 0 || len(req.GetAttributes()) > 0 {
		if err := s.requireRoleAssign(ctx, req.TenantId); err != nil {
			return nil, err
		}
	}
	// A lifecycle write activates or deactivates the account: it needs the
	// grant ApproveUser (users:enable) or reject (users:disable) needs, not
	// users:update alone.
	if req.GetLifecycle() != "" {
		if err := s.requireLifecycleGrant(ctx, req.TenantId, req.GetLifecycle()); err != nil {
			return nil, err
		}
	}

	user := &iam.User{
		ID:        userID,
		TenantID:  req.TenantId,
		Email:     req.Email,
		Username:  req.Username,
		Name:      req.Name,
		Roles:     req.Roles,
		Lifecycle: iam.Lifecycle(req.Lifecycle),
	}
	// PRESENCE of the wrapper is the instruction, and a nil vs empty-but-present
	// slice is how it survives into the domain value — the same distinction the
	// storage layer already uses to tell "leave alone" from "clear".
	if req.AuthMethods != nil {
		methods := req.AuthMethods.Values
		if methods == nil {
			methods = []string{}
		}
		user.AuthMethods = methods
	}

	if len(req.Attributes) > 0 {
		user.Attributes = make(map[string]string, len(req.Attributes))
		for k, v := range req.Attributes {
			user.Attributes[k] = v
		}
	}

	updated, err := s.iamService.UpdateUser(ctx, user)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertUserToProto(updated), nil
}

// ApproveUser moves a pending user to active, the transition REST's
// POST /api/v1/iam/users/{user_id}/approve makes.
func (s *IAMServer) ApproveUser(ctx context.Context, req *iampb.ApproveUserRequest) (*iampb.ApproveUserResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Info("Processing ApproveUser request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}

	approved, err := s.iamService.ApproveUser(ctx, req.TenantId, userID)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.ApproveUserResponse{User: convertUserToProto(approved)}, nil
}

// DeleteUser deletes a user.
func (s *IAMServer) DeleteUser(ctx context.Context, req *iampb.DeleteUserRequest) (*iampb.DeleteUserResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Info("Processing DeleteUser request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}

	err := s.iamService.DeleteUser(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.DeleteUserResponse{Success: true}, nil
}

// ListUsers lists users with pagination and optional filters.
func (s *IAMServer) ListUsers(ctx context.Context, req *iampb.ListUsersRequest) (*iampb.ListUsersResponse, error) {
	s.logger.WithField("tenant_id", req.TenantId).Debug("Processing ListUsers request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}

	limit := int(req.Limit)
	if limit == 0 {
		limit = 100
	}
	offset := int(req.Offset)

	filters := make(map[string]string)
	if req.Email != "" {
		filters["email"] = req.Email
	}
	if req.Role != "" {
		filters["role"] = req.Role
	}

	users, total, err := s.iamService.ListUsers(ctx, req.TenantId, limit, offset, filters)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbUsers := make([]*iampb.User, 0, len(users))
	for _, user := range users {
		pbUsers = append(pbUsers, convertUserToProto(user))
	}

	total32, err := responseInt32("total", total)
	if err != nil {
		return nil, err
	}

	return &iampb.ListUsersResponse{
		Users: pbUsers,
		Total: total32,
	}, nil
}

// =============================================================================
// Role Operations
// =============================================================================

// CreateRole creates a new role.
func (s *IAMServer) CreateRole(ctx context.Context, req *iampb.CreateRoleRequest) (*iampb.Role, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"role_id":   req.Id,
	}).Debug("Processing CreateRole request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "role id is required")
	}
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "role name is required")
	}

	role := &iam.Role{
		ID:          req.Id,
		TenantID:    req.TenantId,
		Name:        req.Name,
		Description: req.Description,
		Permissions: req.Permissions,
	}

	created, err := s.iamService.CreateRole(ctx, role)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertRoleToProto(created), nil
}

// GetRole retrieves a role by ID.
func (s *IAMServer) GetRole(ctx context.Context, req *iampb.GetRoleRequest) (*iampb.Role, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"role_id":   req.RoleId,
	}).Debug("Processing GetRole request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.RoleId == "" {
		return nil, status.Error(codes.InvalidArgument, "role_id is required")
	}

	role, err := s.iamService.GetRole(ctx, req.TenantId, req.RoleId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertRoleToProto(role), nil
}

// UpdateRole updates an existing role.
func (s *IAMServer) UpdateRole(ctx context.Context, req *iampb.UpdateRoleRequest) (*iampb.Role, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"role_id":   req.RoleId,
	}).Debug("Processing UpdateRole request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.RoleId == "" {
		return nil, status.Error(codes.InvalidArgument, "role_id is required")
	}

	role := &iam.Role{
		ID:          req.RoleId,
		TenantID:    req.TenantId,
		Name:        req.Name,
		Description: req.Description,
		Permissions: req.Permissions,
	}

	updated, err := s.iamService.UpdateRole(ctx, role)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertRoleToProto(updated), nil
}

// DeleteRole deletes a role.
func (s *IAMServer) DeleteRole(ctx context.Context, req *iampb.DeleteRoleRequest) (*iampb.DeleteRoleResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"role_id":   req.RoleId,
	}).Info("Processing DeleteRole request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.RoleId == "" {
		return nil, status.Error(codes.InvalidArgument, "role_id is required")
	}

	err := s.iamService.DeleteRole(ctx, req.TenantId, req.RoleId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.DeleteRoleResponse{Success: true}, nil
}

// ListRoles lists roles with pagination.
func (s *IAMServer) ListRoles(ctx context.Context, req *iampb.ListRolesRequest) (*iampb.ListRolesResponse, error) {
	s.logger.WithField("tenant_id", req.TenantId).Debug("Processing ListRoles request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}

	limit := int(req.Limit)
	if limit == 0 {
		limit = 100
	}
	offset := int(req.Offset)

	roles, total, err := s.iamService.ListRoles(ctx, req.TenantId, limit, offset)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbRoles := make([]*iampb.Role, 0, len(roles))
	for _, role := range roles {
		pbRoles = append(pbRoles, convertRoleToProto(role))
	}

	total32, err := responseInt32("total", total)
	if err != nil {
		return nil, err
	}

	return &iampb.ListRolesResponse{
		Roles: pbRoles,
		Total: total32,
	}, nil
}

// AssignRole assigns a role to a user.
func (s *IAMServer) AssignRole(ctx context.Context, req *iampb.AssignRoleRequest) (*iampb.AssignRoleResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
		"role":      req.Role,
	}).Debug("Processing AssignRole request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.Role == "" {
		return nil, status.Error(codes.InvalidArgument, "role is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	err = s.iamService.AssignRole(ctx, req.TenantId, userID, req.Role)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.AssignRoleResponse{Success: true}, nil
}

// RevokeRole revokes a role from a user.
func (s *IAMServer) RevokeRole(ctx context.Context, req *iampb.RevokeRoleRequest) (*iampb.RevokeRoleResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
		"role":      req.Role,
	}).Debug("Processing RevokeRole request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.Role == "" {
		return nil, status.Error(codes.InvalidArgument, "role is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	err = s.iamService.RevokeRole(ctx, req.TenantId, userID, req.Role)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.RevokeRoleResponse{Success: true}, nil
}

// ReconcileRoles converges a tenant's stored built-in roles onto the
// definitions the running build carries and reports only what changed.
//
// It is idempotent: a tenant that already agrees with the build reports no
// roles and writes nothing, so a caller may run it on every start as well as
// on demand.
func (s *IAMServer) ReconcileRoles(ctx context.Context, req *iampb.ReconcileRolesRequest) (*iampb.ReconcileRolesResponse, error) {
	s.logger.WithField("tenant_id", req.TenantId).Info("Processing ReconcileRoles request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}

	report, err := s.iamService.ReconcileBuiltInRoles(ctx, req.TenantId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertRoleReconcileReportToProto(report), nil
}

// =============================================================================
// Application Operations
// =============================================================================

// RegisterApp registers a new OAuth application.
func (s *IAMServer) RegisterApp(ctx context.Context, req *iampb.RegisterAppRequest) (*iampb.Application, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"app_name":  req.Name,
	}).Debug("Processing RegisterApp request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "app name is required")
	}

	app := &iam.Application{
		TenantID:                req.TenantId,
		Name:                    req.Name,
		RedirectURIs:            req.RedirectUris,
		ResourcePrefix:          req.ResourcePrefix,
		GrantTypes:              req.GrantTypes,
		ResponseTypes:           req.ResponseTypes,
		TokenEndpointAuthMethod: req.TokenEndpointAuthMethod,
		JWKSURI:                 req.JwksUri,
		JWKS:                    req.Jwks,
	}

	created, err := s.iamService.RegisterApp(ctx, app)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertApplicationToProto(created), nil
}

// GetApp retrieves an application by client ID.
func (s *IAMServer) GetApp(ctx context.Context, req *iampb.GetAppRequest) (*iampb.Application, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"client_id": req.ClientId,
	}).Debug("Processing GetApp request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.ClientId == "" {
		return nil, status.Error(codes.InvalidArgument, "client_id is required")
	}

	app, err := s.iamService.GetApp(ctx, req.TenantId, req.ClientId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	// Don't return client secret in GET operations
	appProto := convertApplicationToProto(app)
	appProto.ClientSecret = ""

	return appProto, nil
}

// UpdateApp updates an existing application.
func (s *IAMServer) UpdateApp(ctx context.Context, req *iampb.UpdateAppRequest) (*iampb.Application, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"client_id": req.ClientId,
	}).Debug("Processing UpdateApp request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.ClientId == "" {
		return nil, status.Error(codes.InvalidArgument, "client_id is required")
	}

	updated, err := s.iamService.UpdateApp(ctx, req.TenantId, req.ClientId, updateAppOptionsFromProto(req))
	if err != nil {
		return nil, convertIAMError(err)
	}

	// Don't return client secret in update operations
	appProto := convertApplicationToProto(updated)
	appProto.ClientSecret = ""

	return appProto, nil
}

// DeleteApp deletes an application.
func (s *IAMServer) DeleteApp(ctx context.Context, req *iampb.DeleteAppRequest) (*iampb.DeleteAppResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"client_id": req.ClientId,
	}).Info("Processing DeleteApp request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.ClientId == "" {
		return nil, status.Error(codes.InvalidArgument, "client_id is required")
	}

	err := s.iamService.DeleteApp(ctx, req.TenantId, req.ClientId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.DeleteAppResponse{Success: true}, nil
}

// ListApps lists applications with pagination.
func (s *IAMServer) ListApps(ctx context.Context, req *iampb.ListAppsRequest) (*iampb.ListAppsResponse, error) {
	s.logger.WithField("tenant_id", req.TenantId).Debug("Processing ListApps request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}

	limit := int(req.Limit)
	if limit == 0 {
		limit = 100
	}
	offset := int(req.Offset)

	apps, total, err := s.iamService.ListApps(ctx, req.TenantId, limit, offset)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbApps := make([]*iampb.Application, 0, len(apps))
	for _, app := range apps {
		appProto := convertApplicationToProto(app)
		// Don't return client secrets in list operations
		appProto.ClientSecret = ""
		pbApps = append(pbApps, appProto)
	}

	total32, err := responseInt32("total", total)
	if err != nil {
		return nil, err
	}

	return &iampb.ListAppsResponse{
		Apps:  pbApps,
		Total: total32,
	}, nil
}

// RotateAppSecret rotates an application's client secret.
func (s *IAMServer) RotateAppSecret(ctx context.Context, req *iampb.RotateAppSecretRequest) (*iampb.Application, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"client_id": req.ClientId,
	}).Info("Processing RotateAppSecret request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.ClientId == "" {
		return nil, status.Error(codes.InvalidArgument, "client_id is required")
	}

	app, err := s.iamService.RotateAppSecret(ctx, req.TenantId, req.ClientId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	// Return the new client secret (only time it's returned)
	return convertApplicationToProto(app), nil
}

// =============================================================================
// Policy Operations
// =============================================================================

// CreatePolicy creates a new policy.
func (s *IAMServer) CreatePolicy(ctx context.Context, req *iampb.CreatePolicyRequest) (*iampb.Policy, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id":   req.TenantId,
		"policy_name": req.Name,
	}).Debug("Processing CreatePolicy request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "policy name is required")
	}
	if len(req.SpecYaml) > 0 && len(req.Rules) > 0 {
		return nil, status.Error(codes.InvalidArgument, "set spec_yaml or rules, not both")
	}
	if len(req.SpecYaml) == 0 && len(req.Rules) == 0 {
		return nil, status.Error(codes.InvalidArgument, "spec_yaml or rules is required")
	}
	// The engine stores no enabled flag: every stored policy is in force. A
	// policy asked to be off is refused rather than put in force.
	if req.Enabled != nil && !req.GetEnabled() {
		return nil, status.Error(codes.InvalidArgument, "enabled must be absent or true: stored policies are always enabled")
	}

	var policy *iam.Policy
	if len(req.Rules) > 0 {
		rules, err := policyRulesFromProto(req.Rules)
		if err != nil {
			return nil, err
		}
		policy = &iam.Policy{
			APIVersion: "v1",
			Kind:       "Policy",
			Metadata: iam.PolicyMetadata{
				Name:        req.Name,
				Tenant:      req.TenantId,
				Description: req.Description,
				Labels:      req.Labels,
				Priority:    int(req.Priority),
			},
			Spec: iam.PolicySpec{Rules: rules},
		}
	} else {
		// Parse without the request's name so a full document keeps its own
		// metadata.name for the check below.
		parsed, err := iam.ParsePolicyYAML(req.SpecYaml, iam.PolicyMetadata{
			Tenant:      req.TenantId,
			Description: req.Description,
			Labels:      req.Labels,
			Priority:    int(req.Priority),
		})
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid spec_yaml: %v", err)
		}
		// The request selects the name; the document may not name another policy.
		if err := iam.CheckPolicyName(parsed, req.Name); err != nil {
			return nil, convertIAMError(err)
		}
		policy = parsed
	}

	created, err := s.iamService.CreatePolicy(ctx, policy)
	if err != nil {
		return nil, convertIAMError(err)
	}

	// The response describes the stored policy, never the request's spec_yaml.
	return convertPolicyToProto(created)
}

// GetPolicy retrieves a policy by name.
func (s *IAMServer) GetPolicy(ctx context.Context, req *iampb.GetPolicyRequest) (*iampb.Policy, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id":   req.TenantId,
		"policy_name": req.PolicyName,
	}).Debug("Processing GetPolicy request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.PolicyName == "" {
		return nil, status.Error(codes.InvalidArgument, "policy_name is required")
	}

	policy, err := s.iamService.GetPolicy(ctx, req.TenantId, req.PolicyName)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertPolicyToProto(policy)
}

// UpdatePolicy updates an existing policy.
func (s *IAMServer) UpdatePolicy(ctx context.Context, req *iampb.UpdatePolicyRequest) (*iampb.Policy, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id":   req.TenantId,
		"policy_name": req.PolicyName,
	}).Debug("Processing UpdatePolicy request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.PolicyName == "" {
		return nil, status.Error(codes.InvalidArgument, "policy_name is required")
	}
	if len(req.SpecYaml) > 0 && len(req.Rules) > 0 {
		return nil, status.Error(codes.InvalidArgument, "set spec_yaml or rules, not both")
	}
	if req.ClearLabels && len(req.Labels) > 0 {
		return nil, status.Error(codes.InvalidArgument, "set labels or clear_labels, not both")
	}
	var rules []iam.Rule
	if len(req.Rules) > 0 {
		var err error
		if rules, err = policyRulesFromProto(req.Rules); err != nil {
			return nil, err
		}
	}

	// Read-modify-write: the stored policy is the base, so a metadata-only
	// update keeps the stored spec rather than replacing it with an empty one.
	existing, err := s.iamService.GetPolicy(ctx, req.TenantId, req.PolicyName)
	if err != nil {
		return nil, convertIAMError(err)
	}
	policy := *existing
	if len(req.SpecYaml) > 0 {
		parsed, err := parsePolicyDocument(req.SpecYaml)
		if err != nil {
			return nil, err
		}
		// The request selects the target; the document may not redirect it.
		if err := iam.CheckPolicyName(parsed, req.PolicyName); err != nil {
			return nil, convertIAMError(err)
		}
		policy.Spec = parsed.Spec
		if existing.LoadError != nil {
			// A flagged record's stored header did not decode, so the
			// corrected document supplies it. The name, tenant and
			// creation time stay those of the stored record.
			policy.APIVersion = parsed.APIVersion
			policy.Kind = parsed.Kind
			policy.Metadata.Description = parsed.Metadata.Description
			policy.Metadata.Labels = parsed.Metadata.Labels
			policy.Metadata.Priority = parsed.Metadata.Priority
		}
		// A document that parsed strictly repairs a flagged record.
		policy.LoadError = nil
	}
	if rules != nil {
		// Structured rules replace the stored rules; the stored subjects
		// and variables stay.
		policy.Spec.Rules = rules
	}
	applyPolicyMetadata(&policy.Metadata, req)

	updated, err := s.iamService.UpdatePolicy(ctx, &policy)
	if err != nil {
		return nil, convertIAMError(err)
	}

	// The response describes the stored policy, never the request's spec_yaml.
	return convertPolicyToProto(updated)
}

// policyRulesFromProto maps structured request rules to engine rules, whole. A
// rule's effect must be exactly "allow" or "deny", and each condition must say
// something; anything else is InvalidArgument naming the rule, so nothing is
// stored.
func policyRulesFromProto(in []*iampb.PolicyRule) ([]iam.Rule, error) {
	rules := make([]iam.Rule, 0, len(in))
	for i, r := range in {
		effect := iam.Effect(r.GetEffect())
		if effect != iam.EffectAllow && effect != iam.EffectDeny {
			return nil, status.Errorf(codes.InvalidArgument,
				"rules[%d].effect must be %q or %q, got %q", i, iam.EffectAllow, iam.EffectDeny, r.GetEffect())
		}
		when, err := policyConditionsFromProto(fmt.Sprintf("rules[%d].when", i), r.GetWhen())
		if err != nil {
			return nil, err
		}
		unless, err := policyConditionsFromProto(fmt.Sprintf("rules[%d].unless", i), r.GetUnless())
		if err != nil {
			return nil, err
		}
		rules = append(rules, iam.Rule{
			Name:      r.GetName(),
			Effect:    effect,
			Priority:  int(r.GetPriority()),
			Actions:   append([]string(nil), r.GetActions()...),
			Resources: append([]string(nil), r.GetResources()...),
			When:      when,
			Unless:    unless,
		})
	}
	return rules, nil
}

// policyConditionsFromProto maps a rule's conditions to the engine's. A
// condition that sets nothing is InvalidArgument naming its path in field: a
// rule stored without it would permit more than its author wrote. One that
// nests is refused here too, since the engine stores flat expressions only.
func policyConditionsFromProto(field string, in []*iampb.PolicyCondition) ([]iam.Condition, error) {
	if len(in) == 0 {
		return nil, nil
	}
	conditions := make([]iam.Condition, 0, len(in))
	for i, c := range in {
		if len(c.GetAnd()) > 0 || len(c.GetOr()) > 0 || c.GetNot() != nil {
			return nil, status.Errorf(codes.InvalidArgument,
				"%s[%d] nests and, or or not: nested conditions are not supported", field, i)
		}
		if strings.TrimSpace(c.GetExpression()) == "" {
			return nil, status.Errorf(codes.InvalidArgument, "%s[%d].expression is required", field, i)
		}
		conditions = append(conditions, iam.Condition{Expression: c.GetExpression()})
	}
	return conditions, nil
}

// parsePolicyDocument parses a spec_yaml document. A document that names its
// apiVersion and kind is a full policy; anything else is a bare policy spec.
func parsePolicyDocument(specYAML []byte) (*iam.Policy, error) {
	policy, err := iam.ParsePolicyYAML(specYAML, iam.PolicyMetadata{})
	if err != nil {
		return nil, &PolicySpecYAMLError{Err: err}
	}
	return policy, nil
}

// applyPolicyMetadata overlays the request's metadata fields that are
// present. A present description or priority replaces the stored one, also
// when empty or zero; non-empty labels replace the stored labels and
// clear_labels removes them. The caller refuses clear_labels with labels.
func applyPolicyMetadata(meta *iam.PolicyMetadata, req *iampb.UpdatePolicyRequest) {
	if req.Description != nil {
		meta.Description = req.GetDescription()
	}
	if len(req.Labels) > 0 {
		meta.Labels = req.Labels
	}
	if req.ClearLabels {
		meta.Labels = nil
	}
	if req.Priority != nil {
		meta.Priority = int(req.GetPriority())
	}
}

// DeletePolicy deletes a policy.
func (s *IAMServer) DeletePolicy(ctx context.Context, req *iampb.DeletePolicyRequest) (*iampb.DeletePolicyResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id":   req.TenantId,
		"policy_name": req.PolicyName,
	}).Info("Processing DeletePolicy request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.PolicyName == "" {
		return nil, status.Error(codes.InvalidArgument, "policy_name is required")
	}

	err := s.iamService.DeletePolicy(ctx, req.TenantId, req.PolicyName)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.DeletePolicyResponse{Success: true}, nil
}

// ListPolicies lists policies with pagination.
func (s *IAMServer) ListPolicies(ctx context.Context, req *iampb.ListPoliciesRequest) (*iampb.ListPoliciesResponse, error) {
	s.logger.WithField("tenant_id", req.TenantId).Debug("Processing ListPolicies request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}

	limit := int(req.Limit)
	if limit == 0 {
		limit = 100
	}
	offset := int(req.Offset)

	policies, total, err := s.iamService.ListPolicies(ctx, req.TenantId, limit, offset)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbPolicies := make([]*iampb.Policy, 0, len(policies))
	for _, policy := range policies {
		converted, err := convertPolicyToProto(policy)
		if err != nil {
			return nil, err
		}
		pbPolicies = append(pbPolicies, converted)
	}

	total32, err := responseInt32("total", total)
	if err != nil {
		return nil, err
	}

	return &iampb.ListPoliciesResponse{
		Policies: pbPolicies,
		Total:    total32,
	}, nil
}

// ValidatePolicy validates a policy YAML without creating it.
func (s *IAMServer) ValidatePolicy(ctx context.Context, req *iampb.ValidatePolicyRequest) (*iampb.ValidatePolicyResponse, error) {
	s.logger.WithField("tenant_id", req.TenantId).Debug("Processing ValidatePolicy request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if len(req.SpecYaml) == 0 {
		return nil, status.Error(codes.InvalidArgument, "spec_yaml is required")
	}

	valid, validationErrors, err := s.iamService.ValidatePolicy(ctx, req.TenantId, req.Name, req.SpecYaml)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.ValidatePolicyResponse{
		Valid:  valid,
		Errors: validationErrors,
	}, nil
}

// TestPolicy tests a policy against a specific request.
func (s *IAMServer) TestPolicy(ctx context.Context, req *iampb.TestPolicyRequest) (*iampb.TestPolicyResponse, error) {
	s.logger.WithField("tenant_id", req.TenantId).Debug("Processing TestPolicy request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.Subject == nil {
		return nil, status.Error(codes.InvalidArgument, "subject is required")
	}
	if req.Action == "" {
		return nil, status.Error(codes.InvalidArgument, "action is required")
	}
	if req.Resource == "" {
		return nil, status.Error(codes.InvalidArgument, "resource is required")
	}

	checkReq := &iam.CheckRequest{
		Subject:  *convertProtoToSubject(req.Subject),
		Action:   req.Action,
		Resource: req.Resource,
		Context:  make(map[string]interface{}),
	}

	for k, v := range req.Context {
		checkReq.Context[k] = v
	}

	result, err := s.iamService.TestPolicy(ctx, req.TenantId, checkReq)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.TestPolicyResponse{
		Allowed:          result.Allowed,
		MatchedPolicy:    result.MatchedPolicy,
		MatchedRule:      result.MatchedRule,
		EvaluationTimeNs: result.EvaluationTimeNs,
	}, nil
}

// =============================================================================
// Delegated Administration Operations
// =============================================================================

// CreateAdminAssignment creates a new admin assignment.
func (s *IAMServer) CreateAdminAssignment(ctx context.Context, req *iampb.CreateAdminAssignmentRequest) (*iampb.AdminAssignment, error) {
	s.logger.WithFields(map[string]interface{}{
		"user_id":    req.UserId,
		"admin_role": req.AdminRole.String(),
	}).Debug("Processing CreateAdminAssignment request")

	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.AdminRole == iampb.AdminRole_ADMIN_ROLE_UNSPECIFIED {
		return nil, status.Error(codes.InvalidArgument, "admin_role is required")
	}
	if req.GrantedBy == "" {
		return nil, status.Error(codes.InvalidArgument, "granted_by is required")
	}

	// Convert permissions from proto to domain
	permissions := make([]iam.AdminPermission, 0, len(req.Permissions))
	for _, p := range req.Permissions {
		permissions = append(permissions, iam.AdminPermission(p))
	}

	deniedPermissions := make([]iam.AdminPermission, 0, len(req.DeniedPermissions))
	for _, p := range req.DeniedPermissions {
		deniedPermissions = append(deniedPermissions, iam.AdminPermission(p))
	}

	// Convert resource scopes
	resourceScopes := make([]iam.ResourceScope, 0, len(req.ResourceScopes))
	for _, rs := range req.ResourceScopes {
		resourceScopes = append(resourceScopes, iam.ResourceScope{
			ResourceType:    rs.ResourceType,
			ResourcePattern: rs.ResourcePattern,
		})
	}

	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t := req.ExpiresAt.AsTime()
		expiresAt = &t
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	opts := iam.CreateAdminAssignmentOptions{
		UserID:            userID,
		AdminRole:         convertProtoAdminRole(req.AdminRole),
		TenantIDs:         req.TenantIds,
		Permissions:       permissions,
		DeniedPermissions: deniedPermissions,
		ResourceScopes:    resourceScopes,
		ExpiresAt:         expiresAt,
		GrantedBy:         req.GrantedBy,
		Metadata:          req.Metadata,
	}

	if err := iam.AuthorizeAdminAssignmentTenants(ctx, "grpc.IAM.CreateAdminAssignment", opts.TenantIDs); err != nil {
		return nil, convertIAMError(err)
	}

	assignment, err := s.iamService.CreateAdminAssignment(ctx, opts)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertAdminAssignmentToProto(assignment), nil
}

// GetAdminAssignment retrieves an admin assignment by ID.
func (s *IAMServer) GetAdminAssignment(ctx context.Context, req *iampb.GetAdminAssignmentRequest) (*iampb.AdminAssignment, error) {
	s.logger.WithField("assignment_id", req.Id).Debug("Processing GetAdminAssignment request")

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}

	assignment, err := s.iamService.GetAdminAssignment(ctx, req.Id)
	if err != nil {
		return nil, convertIAMError(err)
	}
	if err := iam.AuthorizeAdminAssignment(ctx, "grpc.IAM.GetAdminAssignment", assignment); err != nil {
		return nil, convertIAMError(err)
	}

	return convertAdminAssignmentToProto(assignment), nil
}

// UpdateAdminAssignment updates an existing admin assignment.
func (s *IAMServer) UpdateAdminAssignment(ctx context.Context, req *iampb.UpdateAdminAssignmentRequest) (*iampb.AdminAssignment, error) {
	s.logger.WithField("assignment_id", req.Id).Debug("Processing UpdateAdminAssignment request")

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}

	opts, err := adminAssignmentUpdateFromProto(req)
	if err != nil {
		return nil, err
	}

	if err := s.authorizeAdminAssignmentByID(ctx, "grpc.IAM.UpdateAdminAssignment", req.Id); err != nil {
		return nil, err
	}
	if opts.TenantIDs != nil {
		if err := iam.AuthorizeAdminAssignmentTenants(ctx, "grpc.IAM.UpdateAdminAssignment", opts.TenantIDs); err != nil {
			return nil, convertIAMError(err)
		}
	}

	assignment, err := s.iamService.UpdateAdminAssignment(ctx, req.Id, opts)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertAdminAssignmentToProto(assignment), nil
}

// adminAssignmentUpdateFields holds, for each field an update mask can name,
// how the field is copied from the request. A named list is copied as a non-nil
// slice, so an empty one clears what is stored. An empty tenant_ids is refused,
// because no tenants is the scope of the system tenant, and so is an empty
// metadata, because entries are merged and it would change nothing.
var adminAssignmentUpdateFields = map[string]func(*iampb.UpdateAdminAssignmentRequest, *iam.UpdateAdminAssignmentOptions) error{
	"admin_role": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		if req.AdminRole == iampb.AdminRole_ADMIN_ROLE_UNSPECIFIED {
			return status.Error(codes.InvalidArgument, "update_mask names admin_role, which is not set")
		}
		role := convertProtoAdminRole(req.AdminRole)
		opts.AdminRole = &role
		return nil
	},
	"tenant_ids": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		if len(req.TenantIds) == 0 {
			return status.Error(codes.InvalidArgument, "update_mask names tenant_ids, which is empty: an update cannot clear the tenants of an assignment")
		}
		opts.TenantIDs = append([]string{}, req.TenantIds...)
		return nil
	},
	"permissions": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		opts.Permissions = adminPermissionsFromProto(req.Permissions)
		return nil
	},
	"denied_permissions": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		opts.DeniedPermissions = adminPermissionsFromProto(req.DeniedPermissions)
		return nil
	},
	"resource_scopes": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		opts.ResourceScopes = make([]iam.ResourceScope, 0, len(req.ResourceScopes))
		for _, rs := range req.ResourceScopes {
			opts.ResourceScopes = append(opts.ResourceScopes, iam.ResourceScope{
				ResourceType:    rs.GetResourceType(),
				ResourcePattern: rs.GetResourcePattern(),
			})
		}
		return nil
	},
	"expires_at": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		if req.ExpiresAt == nil {
			return status.Error(codes.InvalidArgument, "update_mask names expires_at, which is not set")
		}
		t := req.ExpiresAt.AsTime()
		opts.ExpiresAt = &t
		return nil
	},
	"active": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		active := req.Active
		opts.Active = &active
		return nil
	},
	"metadata": func(req *iampb.UpdateAdminAssignmentRequest, opts *iam.UpdateAdminAssignmentOptions) error {
		if len(req.Metadata) == 0 {
			return status.Error(codes.InvalidArgument, "update_mask names metadata, which is empty: entries are merged into the stored ones")
		}
		opts.Metadata = req.Metadata
		return nil
	},
}

// adminPermissionsFromProto converts permission names to a non-nil slice.
func adminPermissionsFromProto(names []string) []iam.AdminPermission {
	permissions := make([]iam.AdminPermission, 0, len(names))
	for _, name := range names {
		permissions = append(permissions, iam.AdminPermission(name))
	}
	return permissions
}

// adminAssignmentUpdateFromProto returns the changes req asks for: the fields
// its update mask names, or, from a client that sends no mask, every field that
// is set and always active. Such a client cannot send active=false in any other
// way than by leaving it out.
func adminAssignmentUpdateFromProto(req *iampb.UpdateAdminAssignmentRequest) (iam.UpdateAdminAssignmentOptions, error) {
	var opts iam.UpdateAdminAssignmentOptions
	paths := req.GetUpdateMask().GetPaths()
	if req.UpdateMask == nil {
		paths = adminAssignmentFieldsSet(req)
	}
	for _, path := range paths {
		apply, ok := adminAssignmentUpdateFields[path]
		if !ok {
			return iam.UpdateAdminAssignmentOptions{}, status.Errorf(codes.InvalidArgument, "update_mask names an unknown field %q", path)
		}
		if err := apply(req, &opts); err != nil {
			return iam.UpdateAdminAssignmentOptions{}, err
		}
	}
	return opts, nil
}

// adminAssignmentFieldsSet names the fields an update without a mask changes.
func adminAssignmentFieldsSet(req *iampb.UpdateAdminAssignmentRequest) []string {
	paths := []string{"active"}
	for path, set := range map[string]bool{
		"admin_role":         req.AdminRole != iampb.AdminRole_ADMIN_ROLE_UNSPECIFIED,
		"tenant_ids":         len(req.TenantIds) > 0,
		"permissions":        len(req.Permissions) > 0,
		"denied_permissions": len(req.DeniedPermissions) > 0,
		"resource_scopes":    len(req.ResourceScopes) > 0,
		"expires_at":         req.ExpiresAt != nil,
		"metadata":           len(req.Metadata) > 0,
	} {
		if set {
			paths = append(paths, path)
		}
	}
	return paths
}

// DeleteAdminAssignment deletes an admin assignment.
func (s *IAMServer) DeleteAdminAssignment(ctx context.Context, req *iampb.DeleteAdminAssignmentRequest) (*iampb.DeleteAdminAssignmentResponse, error) {
	s.logger.WithField("assignment_id", req.Id).Info("Processing DeleteAdminAssignment request")

	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}

	if err := s.authorizeAdminAssignmentByID(ctx, "grpc.IAM.DeleteAdminAssignment", req.Id); err != nil {
		return nil, err
	}

	err := s.iamService.DeleteAdminAssignment(ctx, req.Id)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.DeleteAdminAssignmentResponse{Success: true}, nil
}

// authorizeAdminAssignmentByID loads an admin assignment and refuses it
// unless it lies wholly in the caller's tenant; a system caller reaches
// every assignment (#2745).
func (s *IAMServer) authorizeAdminAssignmentByID(ctx context.Context, op, id string) error {
	assignment, err := s.iamService.GetAdminAssignment(ctx, id)
	if err != nil {
		return convertIAMError(err)
	}
	if err := iam.AuthorizeAdminAssignment(ctx, op, assignment); err != nil {
		return convertIAMError(err)
	}
	return nil
}

// ListAdminAssignments lists admin assignments with filters.
func (s *IAMServer) ListAdminAssignments(ctx context.Context, req *iampb.ListAdminAssignmentsRequest) (*iampb.AdminAssignmentList, error) {
	s.logger.Debug("Processing ListAdminAssignments request")

	userID, err := parseOptionalUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	opts := iam.ListAdminAssignmentsOptions{
		UserID:     userID,
		TenantID:   req.TenantId,
		AdminRole:  convertProtoAdminRole(req.AdminRole),
		ActiveOnly: req.ActiveOnly,
		Limit:      int(req.Limit),
		Offset:     int(req.Offset),
	}

	if opts.Limit == 0 {
		opts.Limit = 100
	}

	opts, err = iam.ScopeAdminAssignmentList(ctx, "grpc.IAM.ListAdminAssignments", opts)
	if err != nil {
		return nil, convertIAMError(err)
	}

	assignments, err := s.iamService.ListAdminAssignments(ctx, opts)
	if err != nil {
		return nil, convertIAMError(err)
	}
	assignments, err = iam.FilterAdminAssignments(ctx, "grpc.IAM.ListAdminAssignments", assignments)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbAssignments := make([]*iampb.AdminAssignment, 0, len(assignments))
	for _, assignment := range assignments {
		pbAssignments = append(pbAssignments, convertAdminAssignmentToProto(assignment))
	}

	total32, err := responseInt32("total", len(assignments))
	if err != nil {
		return nil, err
	}

	return &iampb.AdminAssignmentList{
		Assignments: pbAssignments,
		Total:       total32,
	}, nil
}

// CheckAdminPermission checks if an admin has a specific permission.
func (s *IAMServer) CheckAdminPermission(ctx context.Context, req *iampb.CheckAdminPermissionRequest) (*iampb.CheckAdminPermissionResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"user_id":    req.UserId,
		"permission": req.Permission,
	}).Debug("Processing CheckAdminPermission request")

	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.Permission == "" {
		return nil, status.Error(codes.InvalidArgument, "permission is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	checkTenant, err := iam.ScopeAdminTenant(ctx, "grpc.IAM.CheckAdminPermission", req.TenantId)
	if err != nil {
		return nil, convertIAMError(err)
	}
	checkReq := &iam.AdminCheckRequest{
		UserID:       userID,
		Permission:   iam.AdminPermission(req.Permission),
		TenantID:     checkTenant,
		ResourceType: req.ResourceType,
		ResourceID:   req.ResourceId,
	}

	result, err := s.iamService.CheckAdminPermission(ctx, checkReq)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.CheckAdminPermissionResponse{
		Allowed:      result.Allowed,
		AssignmentId: result.AssignmentID,
		AdminRole:    convertAdminRoleToProto(result.AdminRole),
		Reason:       result.Reason,
	}, nil
}

// StartImpersonation starts an impersonation session. The acting admin is
// the authenticated caller, resolved by the service/manager from the
// verified principal in context — never taken from the request, which no
// longer carries an actor id (go-quicbaas#383).
func (s *IAMServer) StartImpersonation(ctx context.Context, req *iampb.StartImpersonationRequest) (*iampb.ImpersonationSession, error) {
	s.logger.WithFields(map[string]interface{}{
		"target_user_id": req.TargetUserId,
		"tenant_id":      req.TenantId,
	}).Info("Processing StartImpersonation request")

	if req.TargetUserId == "" {
		return nil, status.Error(codes.InvalidArgument, "target_user_id is required")
	}
	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.Reason == "" {
		return nil, status.Error(codes.InvalidArgument, "reason is required")
	}

	var duration time.Duration
	if req.Duration != nil {
		duration = req.Duration.AsDuration()
	}

	targetUserID, err := parseUserID("target_user_id", req.TargetUserId)
	if err != nil {
		return nil, err
	}
	opts := &iam.StartImpersonationOptions{
		TargetUserID: targetUserID,
		TenantID:     req.TenantId,
		Reason:       req.Reason,
		Duration:     duration,
	}

	session, err := s.iamService.StartImpersonation(ctx, opts)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertImpersonationSessionToProto(session), nil
}

// EndImpersonation ends an impersonation session.
func (s *IAMServer) EndImpersonation(ctx context.Context, req *iampb.EndImpersonationRequest) (*iampb.EndImpersonationResponse, error) {
	s.logger.WithField("session_id", req.SessionId).Info("Processing EndImpersonation request")

	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session_id is required")
	}

	err := s.iamService.EndImpersonation(ctx, req.SessionId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.EndImpersonationResponse{Success: true}, nil
}

// GetActiveImpersonations retrieves active impersonation sessions.
func (s *IAMServer) GetActiveImpersonations(ctx context.Context, req *iampb.GetActiveImpersonationsRequest) (*iampb.ImpersonationSessionList, error) {
	s.logger.WithField("admin_user_id", req.AdminUserId).Debug("Processing GetActiveImpersonations request")

	if req.AdminUserId == "" {
		return nil, status.Error(codes.InvalidArgument, "admin_user_id is required")
	}

	adminUserID, err := parseUserID("admin_user_id", req.AdminUserId)
	if err != nil {
		return nil, err
	}
	sessions, err := s.iamService.GetActiveImpersonations(ctx, adminUserID)
	if err != nil {
		return nil, convertIAMError(err)
	}
	sessions, err = iam.FilterImpersonationSessions(ctx, "grpc.IAM.GetActiveImpersonations", sessions)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbSessions := make([]*iampb.ImpersonationSession, 0, len(sessions))
	for _, session := range sessions {
		pbSessions = append(pbSessions, convertImpersonationSessionToProto(session))
	}

	return &iampb.ImpersonationSessionList{Sessions: pbSessions}, nil
}

// =============================================================================
// GDPR Consent Operations
// =============================================================================

// GrantConsent grants consent for a specific purpose.
func (s *IAMServer) GrantConsent(ctx context.Context, req *iampb.GrantConsentRequest) (*iampb.Consent, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
		"purpose":   req.Purpose.String(),
	}).Debug("Processing GrantConsent request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.Purpose == iampb.ConsentPurpose_CONSENT_PURPOSE_UNSPECIFIED {
		return nil, status.Error(codes.InvalidArgument, "purpose is required")
	}

	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t := req.ExpiresAt.AsTime()
		expiresAt = &t
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	consent, err := s.iamService.GrantConsent(
		ctx,
		req.TenantId,
		userID,
		convertProtoConsentPurpose(req.Purpose),
		req.Version,
		expiresAt,
		req.IpAddress,
		req.UserAgent,
	)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertConsentToProto(consent), nil
}

// WithdrawConsent withdraws a previously granted consent.
func (s *IAMServer) WithdrawConsent(ctx context.Context, req *iampb.WithdrawConsentRequest) (*iampb.WithdrawConsentResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
		"purpose":   req.Purpose.String(),
	}).Info("Processing WithdrawConsent request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.Purpose == iampb.ConsentPurpose_CONSENT_PURPOSE_UNSPECIFIED {
		return nil, status.Error(codes.InvalidArgument, "purpose is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	err = s.iamService.WithdrawConsent(
		ctx,
		req.TenantId,
		userID,
		convertProtoConsentPurpose(req.Purpose),
		req.IpAddress,
		req.UserAgent,
	)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.WithdrawConsentResponse{Success: true}, nil
}

// GetConsent retrieves a specific consent.
func (s *IAMServer) GetConsent(ctx context.Context, req *iampb.GetConsentRequest) (*iampb.Consent, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
		"purpose":   req.Purpose.String(),
	}).Debug("Processing GetConsent request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.Purpose == iampb.ConsentPurpose_CONSENT_PURPOSE_UNSPECIFIED {
		return nil, status.Error(codes.InvalidArgument, "purpose is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	consent, err := s.iamService.GetConsent(ctx, req.TenantId, userID, convertProtoConsentPurpose(req.Purpose))
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertConsentToProto(consent), nil
}

// ListUserConsents lists all consents for a user.
func (s *IAMServer) ListUserConsents(ctx context.Context, req *iampb.ListUserConsentsRequest) (*iampb.ConsentList, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Debug("Processing ListUserConsents request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	consents, err := s.iamService.ListUserConsents(ctx, req.TenantId, userID)
	if err != nil {
		return nil, convertIAMError(err)
	}

	pbConsents := make([]*iampb.Consent, 0, len(consents))
	for _, consent := range consents {
		pbConsents = append(pbConsents, convertConsentToProto(consent))
	}

	total32, err := responseInt32("total", len(consents))
	if err != nil {
		return nil, err
	}

	return &iampb.ConsentList{
		Consents: pbConsents,
		Total:    total32,
	}, nil
}

// =============================================================================
// GDPR Data Export Operations
// =============================================================================

// RequestExport creates a new data export request.
func (s *IAMServer) RequestExport(ctx context.Context, req *iampb.RequestExportRequest) (*iampb.DataExportRequest, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Debug("Processing RequestExport request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.RequestedBy == "" {
		return nil, status.Error(codes.InvalidArgument, "requested_by is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	// requested_by must still be a user id, but it never names the
	// requester: that is the authenticated caller, recorded as the actor of
	// the export's audit events.
	if _, err := parseUserID("requested_by", req.RequestedBy); err != nil {
		return nil, err
	}
	requestedBy, err := s.callerAccountID(ctx)
	if err != nil {
		return nil, err
	}
	exportReq, err := s.iamService.RequestExport(
		ctx,
		req.TenantId,
		userID,
		requestedBy,
		convertProtoDataExportFormat(req.Format),
		req.IncludeCategories,
		req.ExcludeCategories,
	)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertDataExportRequestToProto(exportReq), nil
}

// GetExportStatus retrieves the status of an export request.
func (s *IAMServer) GetExportStatus(ctx context.Context, req *iampb.GetExportStatusRequest) (*iampb.DataExportRequest, error) {
	s.logger.WithField("export_id", req.ExportId).Debug("Processing GetExportStatus request")

	if req.ExportId == "" {
		return nil, status.Error(codes.InvalidArgument, "export_id is required")
	}

	exportReq, err := s.iamService.GetExportStatus(ctx, req.ExportId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertDataExportRequestToProto(exportReq), nil
}

// GenerateExport generates a user data export.
func (s *IAMServer) GenerateExport(ctx context.Context, req *iampb.GenerateExportRequest) (*iampb.UserDataExport, error) {
	s.logger.WithField("export_id", req.ExportId).Info("Processing GenerateExport request")

	if req.ExportId == "" {
		return nil, status.Error(codes.InvalidArgument, "export_id is required")
	}

	export, err := s.iamService.GenerateExport(ctx, req.ExportId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertUserDataExportToProto(export)
}

// =============================================================================
// GDPR Data Deletion Operations
// =============================================================================

// RequestDeletion creates a new data deletion request.
//
// A negative grace_period_days is refused (InvalidArgument); an omitted or
// zero value is handed to the GDPR manager as 0 and takes the manager's
// configured default grace period, and the GDPR manager refuses
// one above iam.MaxGracePeriodDays (InvalidArgument). requested_by must still be a
// user id, but the request is always recorded as made by the authenticated
// caller's own account.
func (s *IAMServer) RequestDeletion(ctx context.Context, req *iampb.RequestDeletionRequest) (*iampb.DataDeletionRequest, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Info("Processing RequestDeletion request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.IAM", req.TenantId); err != nil {
		return nil, err
	}
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.RequestedBy == "" {
		return nil, status.Error(codes.InvalidArgument, "requested_by is required")
	}

	userID, err := parseUserID("user_id", req.UserId)
	if err != nil {
		return nil, err
	}
	if _, err := parseUserID("requested_by", req.RequestedBy); err != nil {
		return nil, err
	}
	// The requester is the authenticated caller, never the request field.
	requestedBy, err := s.callerAccountID(ctx)
	if err != nil {
		return nil, err
	}
	// Erasing another user's account takes tenants:delete. The GDPR manager
	// decides it itself, with the decider the authorization interceptor
	// bound; the handler refuses early with the same decider. That decider
	// authorizes the caller's token, which requireCallerTenant above has
	// bound to req.TenantId, so the grant is decided in the request's tenant
	// as over REST and MCP.
	if requestedBy != userID {
		if err := requireCallerGrant(ctx, "tenants", "delete"); err != nil {
			return nil, err
		}
	}
	// proto3 cannot tell an omitted grace_period_days from an explicit 0, so
	// both are handed to the GDPR manager as 0, and the manager applies its
	// configured default grace period, as it does over REST and MCP; a
	// request never schedules the erasure to run at once. A negative value
	// is refused.
	if req.GracePeriodDays < 0 {
		return nil, status.Error(codes.InvalidArgument, "grace_period_days must not be negative")
	}
	gracePeriodDays := int(req.GracePeriodDays)
	deletionReq, err := s.iamService.RequestDeletion(
		ctx,
		req.TenantId,
		userID,
		requestedBy,
		req.Reason,
		req.DeleteCategories,
		req.PreserveCategories,
		gracePeriodDays,
	)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertDataDeletionRequestToProto(deletionReq)
}

// CancelDeletion cancels a pending deletion request. cancelled_by is still
// required, but the cancellation is always recorded as made by the
// authenticated caller's own account.
func (s *IAMServer) CancelDeletion(ctx context.Context, req *iampb.CancelDeletionRequest) (*iampb.CancelDeletionResponse, error) {
	s.logger.WithField("deletion_id", req.DeletionId).Info("Processing CancelDeletion request")

	if req.DeletionId == "" {
		return nil, status.Error(codes.InvalidArgument, "deletion_id is required")
	}
	if req.CancelledBy == "" {
		return nil, status.Error(codes.InvalidArgument, "cancelled_by is required")
	}

	// The canceller is the authenticated caller, never the request field.
	callerID, err := s.callerAccountID(ctx)
	if err != nil {
		return nil, err
	}
	err = s.iamService.CancelDeletion(ctx, req.DeletionId, strconv.FormatUint(callerID, 10))
	if err != nil {
		return nil, convertIAMError(err)
	}

	return &iampb.CancelDeletionResponse{Success: true}, nil
}

// ProcessDeletion processes a deletion request.
func (s *IAMServer) ProcessDeletion(ctx context.Context, req *iampb.ProcessDeletionRequest) (*iampb.DeletionSummary, error) {
	s.logger.WithField("deletion_id", req.DeletionId).Info("Processing ProcessDeletion request")

	if req.DeletionId == "" {
		return nil, status.Error(codes.InvalidArgument, "deletion_id is required")
	}

	summary, err := s.iamService.ProcessDeletion(ctx, req.DeletionId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertDeletionSummaryToProto(summary)
}

// GetDeletionStatus retrieves the status of a deletion request.
func (s *IAMServer) GetDeletionStatus(ctx context.Context, req *iampb.GetDeletionStatusRequest) (*iampb.DataDeletionRequest, error) {
	s.logger.WithField("deletion_id", req.DeletionId).Debug("Processing GetDeletionStatus request")

	if req.DeletionId == "" {
		return nil, status.Error(codes.InvalidArgument, "deletion_id is required")
	}

	deletionReq, err := s.iamService.GetDeletionStatus(ctx, req.DeletionId)
	if err != nil {
		return nil, convertIAMError(err)
	}

	return convertDataDeletionRequestToProto(deletionReq)
}

// =============================================================================
// Error Conversion
// =============================================================================

// convertIAMError converts IAM domain errors to gRPC status errors.
func convertIAMError(err error) error {
	if err == nil {
		return nil
	}

	// A refused redirect URI is the caller's error, not the server's (#1463).
	var redirectErr *iam.InvalidRedirectURIError
	if stderrors.As(err, &redirectErr) {
		return status.Error(codes.InvalidArgument, redirectErr.Error())
	}

	// So is an application register or update refused for its metadata,
	// whatever the refusal's own type (#1511).
	var metadataErr *iam.AppMetadataError
	if stderrors.As(err, &metadataErr) {
		return status.Error(codes.InvalidArgument, metadataErr.Error())
	}

	// An error of no known class, or of a class that describes the server,
	// keeps its code but not its text: a store's path or I/O error never
	// reaches the caller (#1511).
	var dErr *errors.QBError
	if !stderrors.As(err, &dErr) {
		return status.Error(codes.Internal, errMsgServerFailure)
	}
	message := dErr.Error()
	if !echoesErrorText(dErr.Code) {
		message = errMsgServerFailure
	}

	// These services report conflict as a failed precondition, not AlreadyExists.
	if dErr.Code == errors.ErrConflict {
		return status.Error(codes.FailedPrecondition, message)
	}
	return status.Error(errorCodeToGRPCCode(dErr.Code), message)
}
