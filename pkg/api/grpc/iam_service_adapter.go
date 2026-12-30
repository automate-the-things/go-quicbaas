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
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// MFAServiceAdapter wraps a service.MFAManager to implement the MFAService
// interface for gRPC. The gRPC wire carries user IDs as decimal strings; the
// manager keys users by uint64, so each verb parses the id before delegating.
// Object verbs (complete, cancel, verify-challenge) name no user on the wire;
// their empty id parses to zero, which binds the object to the tenant only.
type MFAServiceAdapter struct {
	mgr service.MFAManager
}

// NewMFAServiceAdapter creates a new MFA service adapter. It returns nil when
// mgr is not a service.MFAManager.
func NewMFAServiceAdapter(mgr interface{}) *MFAServiceAdapter {
	if svc, ok := mgr.(service.MFAManager); ok {
		return &MFAServiceAdapter{mgr: svc}
	}
	return nil
}

func (a *MFAServiceAdapter) BeginEnrollment(ctx context.Context, userID, tenantID string, method iam.MFAMethod) (*iam.MFAEnrollResponse, error) {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return nil, err
	}
	return a.mgr.BeginEnrollment(ctx, uid, tenantID, method)
}

func (a *MFAServiceAdapter) CompleteEnrollment(ctx context.Context, userID, tenantID, enrollmentID, code string) error {
	uid, err := parseOptionalUserID("user_id", userID)
	if err != nil {
		return err
	}
	return a.mgr.CompleteEnrollment(ctx, uid, tenantID, enrollmentID, code)
}

func (a *MFAServiceAdapter) CancelEnrollment(ctx context.Context, userID, tenantID, enrollmentID string) error {
	uid, err := parseOptionalUserID("user_id", userID)
	if err != nil {
		return err
	}
	return a.mgr.CancelEnrollment(ctx, uid, tenantID, enrollmentID)
}

func (a *MFAServiceAdapter) BeginChallenge(ctx context.Context, userID, tenantID, sessionToken string) (*iam.MFAChallenge, error) {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return nil, err
	}
	return a.mgr.BeginChallenge(ctx, uid, tenantID, sessionToken)
}

func (a *MFAServiceAdapter) VerifyChallenge(ctx context.Context, userID, tenantID, challengeID, code string) (*iam.MFAVerifyResponse, error) {
	uid, err := parseOptionalUserID("user_id", userID)
	if err != nil {
		return nil, err
	}
	return a.mgr.VerifyChallenge(ctx, uid, tenantID, challengeID, code)
}

func (a *MFAServiceAdapter) VerifyCode(ctx context.Context, userID, tenantID, code string) error {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return err
	}
	return a.mgr.VerifyCode(ctx, uid, tenantID, code)
}

func (a *MFAServiceAdapter) GetMFAStatus(ctx context.Context, userID, tenantID string) (*iam.MFAStatus, error) {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return nil, err
	}
	return a.mgr.GetMFAStatus(ctx, uid, tenantID)
}

func (a *MFAServiceAdapter) DisableMFA(ctx context.Context, userID, tenantID string) error {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return err
	}
	return a.mgr.DisableMFA(ctx, uid, tenantID)
}

func (a *MFAServiceAdapter) GenerateBackupCodes(ctx context.Context, userID, tenantID string) ([]string, error) {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return nil, err
	}
	return a.mgr.GenerateBackupCodes(ctx, uid, tenantID)
}

func (a *MFAServiceAdapter) VerifyBackupCode(ctx context.Context, userID, tenantID, code string) error {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return err
	}
	return a.mgr.VerifyBackupCode(ctx, uid, tenantID, code)
}

func (a *MFAServiceAdapter) GetBackupCodeStatus(ctx context.Context, userID, tenantID string) (*iam.BackupCodeStatus, error) {
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return nil, err
	}
	return a.mgr.GetBackupCodeStatus(ctx, uid, tenantID)
}

// IAMServiceAdapter adapts IAM components to implement the IAMService interface.
// It bridges between the iam package types and the gRPC service layer.
type IAMServiceAdapter struct {
	tenantManager iam.TenantManager
	identityStore *iam.IdentityStore
	policyEngine  *iam.PolicyEngine
	appManager    *iam.AppManager
	adminManager  *iam.AdminManager
	gdprManager   *iam.GDPRManager

	// webauthnCredentials is the user-scoped WebAuthn credential
	// administration service. Optional and set after construction
	// (SetWebAuthnCredentials) because the WebAuthn manager is built later
	// in the server lifecycle than the IAM components this adapter wraps;
	// nil means the node reports the verbs as unavailable.
	webauthnCredentials service.WebAuthnCredentialService

	// provisioner is the control-plane tenant provisioner. Optional and set
	// after construction (SetTenantProvisioner).
	provisioner service.TenantProvisioner

	// inviteStore issues the activation invite of a user created pending. Set
	// after construction (SetInviteStore); nil means a pending create is
	// refused with iam.ErrInviteStoreUnavailable before anything is written.
	inviteStore iam.InviteStore

	// inviteActivation redeems invites for the public activation verbs. Set
	// after construction (SetInviteActivation); nil means the node reports
	// the verbs as unavailable.
	inviteActivation service.InviteActivationService
}

// SetInviteActivation wires the invite activation service the public gRPC
// activation verbs delegate to — the same service REST and the embedded
// transport use.
func (a *IAMServiceAdapter) SetInviteActivation(svc service.InviteActivationService) {
	a.inviteActivation = svc
}

// InviteActivation implements the optional capability the gRPC IAM server
// probes for (server_iam_invite.go inviteActivationProvider).
func (a *IAMServiceAdapter) InviteActivation() service.InviteActivationService {
	return a.inviteActivation
}

// SetInviteStore wires the invite store CreateUser issues activation invites
// from — the same store REST and the activation endpoints use.
func (a *IAMServiceAdapter) SetInviteStore(store iam.InviteStore) {
	a.inviteStore = store
}

// SetWebAuthnCredentials wires the WebAuthn credential administration service
// the gRPC IAM server exposes. It is a setter rather than a constructor
// parameter so the adapter keeps its signature for callers that predate the
// verbs, matching how the identity store late-binds its own credential cascade.
func (a *IAMServiceAdapter) SetWebAuthnCredentials(svc service.WebAuthnCredentialService) {
	a.webauthnCredentials = svc
}

// WebAuthnCredentials implements the optional capability the gRPC IAM server
// probes for (server_iam_webauthn.go webAuthnCredentialProvider).
func (a *IAMServiceAdapter) WebAuthnCredentials() service.WebAuthnCredentialService {
	return a.webauthnCredentials
}

// NewIAMServiceAdapter creates a new IAM service adapter.
func NewIAMServiceAdapter(
	tenantManager iam.TenantManager,
	identityStore *iam.IdentityStore,
	policyEngine *iam.PolicyEngine,
	appManager *iam.AppManager,
	adminManager *iam.AdminManager,
	gdprManager *iam.GDPRManager,
) *IAMServiceAdapter {
	return &IAMServiceAdapter{
		tenantManager: tenantManager,
		identityStore: identityStore,
		policyEngine:  policyEngine,
		appManager:    appManager,
		adminManager:  adminManager,
		gdprManager:   gdprManager,
	}
}

// =============================================================================
// Tenant Operations
// =============================================================================

// CreateTenant creates a new tenant. It forwards the caller's
// CreateTenantOptions untouched, so the engine-side provisioning knobs
// (isolation strategy, engine quotas, engine entitlements) reach the tenant
// manager exactly as the gRPC caller sent them.
func (a *IAMServiceAdapter) CreateTenant(ctx context.Context, opts iam.CreateTenantOptions) (*iam.Tenant, error) {
	if opts.Name == "" {
		return nil, api.NewNilInputError("iam.grpc.CreateTenant", "name")
	}

	return a.tenantManager.CreateTenant(ctx, opts)
}

// GetTenant retrieves a tenant by ID.
func (a *IAMServiceAdapter) GetTenant(ctx context.Context, id string) (*iam.Tenant, error) {
	return a.tenantManager.GetTenant(ctx, id)
}

// UpdateTenant updates an existing tenant.
func (a *IAMServiceAdapter) UpdateTenant(ctx context.Context, tenant *iam.Tenant) (*iam.Tenant, error) {
	if tenant == nil {
		return nil, api.NewNilInputError("iam.grpc.UpdateTenant", "tenant")
	}

	opts := iam.UpdateTenantOptions{
		Name:     &tenant.Name,
		Settings: &tenant.Settings,
	}

	return a.tenantManager.UpdateTenant(ctx, tenant.ID, opts)
}

// DeleteTenant deletes a tenant.
func (a *IAMServiceAdapter) DeleteTenant(ctx context.Context, id string) error {
	return a.tenantManager.DeleteTenant(ctx, id)
}

// listCountPageSize is the page size countListing reads a listing in. It
// is never 0: a limit of 0 is not "everything" for every storage (qrdb
// answers one page at its own default size).
const listCountPageSize = 500

// countListing returns how many items a listing holds, paging it from
// offset 0 with pageSize until a page comes back shorter than pageSize.
// fetch returns the length of the page at (limit, offset). The first fetch
// error is returned with a count of 0.
func countListing(pageSize int, fetch func(limit, offset int) (int, error)) (int, error) {
	total := 0
	for offset := 0; ; offset += pageSize {
		n, err := fetch(pageSize, offset)
		if err != nil {
			return 0, err
		}
		total += n
		if n != pageSize {
			return total, nil
		}
	}
}

// scanListing pages through a listing from offset 0 until a short page and
// returns every item, so a caller can take both a page and the total from the
// same scan.
func scanListing[T any](pageSize int, fetch func(limit, offset int) ([]T, error)) ([]T, error) {
	var all []T
	for offset := 0; ; offset += pageSize {
		items, err := fetch(pageSize, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if len(items) != pageSize {
			return all, nil
		}
	}
}

// ListTenants lists one page of tenants; total is the number of tenants in
// the whole listing, not the length of the page.
func (a *IAMServiceAdapter) ListTenants(ctx context.Context, limit, offset int) ([]*iam.Tenant, int, error) {
	opts := iam.ListOptions{
		Limit:  limit,
		Offset: offset,
	}

	tenants, err := a.tenantManager.ListTenants(ctx, opts)
	if err != nil {
		return nil, 0, err
	}

	total, err := countListing(listCountPageSize, func(limit, offset int) (int, error) {
		page := opts
		page.Limit, page.Offset = limit, offset
		items, err := a.tenantManager.ListTenants(ctx, page)
		return len(items), err
	})
	if err != nil {
		return nil, 0, err
	}

	return tenants, total, nil
}

// =============================================================================
// User Operations
// =============================================================================

// CreateUser creates a new user.
func (a *IAMServiceAdapter) CreateUser(ctx context.Context, user *iam.User, inviteTTL time.Duration) (*iam.User, string, *iam.InviteRecord, error) {
	if user == nil {
		return nil, "", nil, api.NewNilInputError("iam.grpc.CreateUser", "user")
	}

	// The record's own handle wins; the email's local part is only the
	// default for a caller that sent none, because CreateUser requires one.
	username := strings.TrimSpace(user.Username)
	if username == "" && user.Email != "" {
		// Use the part before @ as username
		if idx := strings.Index(user.Email, "@"); idx > 0 {
			username = user.Email[:idx]
		} else {
			username = user.Email
		}
	}

	// Roles go in with the create, which validates every reference before
	// any write, so a bad role leaves no partial user behind.
	opts := iam.CreateUserOptions{
		Email:       user.Email,
		Username:    username,
		Name:        user.Name,
		Attributes:  user.Attributes,
		AuthMethods: user.AuthMethods,
		Lifecycle:   user.Lifecycle,
		Roles:       user.Roles,
	}

	// The same service-layer path REST uses: a pending user comes back with
	// the one-time invite that activates it, or is not created at all.
	return a.identityStore.CreateInvitedUser(ctx, user.TenantID, opts, a.inviteStore, inviteTTL)
}

// GetUser retrieves a user by ID or email.
// If the userID looks like an email address (contains @), it will attempt
// to look up the user by email first. If that fails or if it's not an email,
// it will fall back to looking up by user ID.
func (a *IAMServiceAdapter) GetUser(ctx context.Context, tenantID, userID string) (*iam.User, error) {
	// An identifier containing "@" is an email address. The lookup is
	// tenant-scoped, so a record in another tenant is never read.
	if strings.Contains(userID, "@") {
		return a.identityStore.GetUserByEmail(ctx, tenantID, userID)
	}

	id, err := parseUserID("user_id", userID)
	if err != nil {
		return nil, err
	}
	return a.identityStore.GetUser(ctx, tenantID, id)
}

// GetUserByUsername looks up a user by username within the tenant, the same
// store call the embedded transport makes for User.FindByUsername.
func (a *IAMServiceAdapter) GetUserByUsername(ctx context.Context, tenantID, username string) (*iam.User, error) {
	return a.identityStore.GetUserByUsername(ctx, tenantID, username)
}

// UpdateUser updates an existing user.
func (a *IAMServiceAdapter) UpdateUser(ctx context.Context, user *iam.User) (*iam.User, error) {
	if user == nil {
		return nil, api.NewNilInputError("iam.grpc.UpdateUser", "user")
	}

	// Only pass non-empty fields for update (partial update support)
	opts := iam.UpdateUserOptions{}
	if user.Email != "" {
		opts.Email = &user.Email
	}
	if user.Name != "" {
		opts.Name = &user.Name
	}
	// Forwarded now that the handle is its own field: it used to be written
	// into Name by UpdateUser's precedence rule, so setting one changed the
	// other.
	if user.Username != "" {
		opts.Username = &user.Username
	}
	if len(user.Attributes) > 0 {
		opts.Attributes = &user.Attributes
	}
	// Presence, not length: an explicitly empty list clears the restriction,
	// which the model defines as "no restriction" and which a length check
	// silently discards.
	if user.AuthMethods != nil {
		opts.AuthMethods = &user.AuthMethods
	}
	if user.Lifecycle != "" {
		opts.Lifecycle = &user.Lifecycle
	}
	// Roles are replaced in the same single write as every other field, the
	// path REST uses. IdentityStore.UpdateUser resolves every requested role
	// before it writes anything, so a nonexistent role fails with the stored
	// roles untouched. A read followed by separate revokes and assigns let two
	// concurrent replacements interleave and leave a union neither asked for.
	// An empty list sends no Roles option: the roles are left as they are.
	if len(user.Roles) > 0 {
		roles := append([]string(nil), user.Roles...)
		opts.Roles = &roles
	}

	// The returned user is the record that was written, so it carries the
	// persisted roles.
	return a.identityStore.UpdateUser(ctx, user.TenantID, user.ID, opts)
}

// ApproveUser moves a pending user to active through the identity store,
// the same call REST's approve route makes.
func (a *IAMServiceAdapter) ApproveUser(ctx context.Context, tenantID string, userID uint64) (*iam.User, error) {
	active := iam.LifecycleActive
	return a.identityStore.UpdateUser(ctx, tenantID, userID, iam.UpdateUserOptions{
		Lifecycle: &active,
	})
}

// DeleteUser deletes a user by ID or email.
// If the userID looks like an email address (contains @), it will attempt
// to resolve the email to a user ID first.
func (a *IAMServiceAdapter) DeleteUser(ctx context.Context, tenantID, userID string) error {
	// An identifier containing "@" is an email address; resolve it to the
	// user's id first.
	if strings.Contains(userID, "@") {
		user, err := a.identityStore.GetUserByEmail(ctx, tenantID, userID)
		if err != nil {
			return err
		}
		return a.identityStore.DeleteUser(ctx, tenantID, user.ID)
	}

	id, err := parseUserID("user_id", userID)
	if err != nil {
		return err
	}
	return a.identityStore.DeleteUser(ctx, tenantID, id)
}

// ListUsers lists one page of users with optional filters; total is the
// number of users matching the filters, not the length of the page.
func (a *IAMServiceAdapter) ListUsers(ctx context.Context, tenantID string, limit, offset int, filters map[string]string) ([]*iam.User, int, error) {
	opts := iam.ListOptions{
		Limit:  limit,
		Offset: offset,
		Filter: make(map[string]interface{}),
	}

	// Add filters
	if email, ok := filters["email"]; ok && email != "" {
		opts.Filter["email"] = email
	}
	if role, ok := filters["role"]; ok && role != "" {
		opts.Filter["role"] = role
	}

	if len(opts.Filter) > 0 {
		return a.listFilteredUsers(ctx, tenantID, opts)
	}

	users, err := a.identityStore.ListUsers(ctx, tenantID, opts)
	if err != nil {
		return nil, 0, err
	}

	total, err := countListing(listCountPageSize, func(limit, offset int) (int, error) {
		page := opts
		page.Limit, page.Offset = limit, offset
		items, err := a.identityStore.ListUsers(ctx, tenantID, page)
		return len(items), err
	})
	if err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

// listFilteredUsers answers a filtered user listing and its total from one
// traversal. The store matches a filter by scanning the whole tenant, so
// paging the count as countListing does would rescan it once per page:
// instead every match is read once (Offset 0, Limit 0 is "all matches" in
// every user storage) and the requested [offset, offset+limit) window is
// cut from it, limit <= 0 meaning the rest.
func (a *IAMServiceAdapter) listFilteredUsers(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.User, int, error) {
	all := opts
	all.Limit, all.Offset = 0, 0
	matches, err := a.identityStore.ListUsers(ctx, tenantID, all)
	if err != nil {
		return nil, 0, err
	}
	start := min(max(opts.Offset, 0), len(matches))
	end := len(matches)
	if opts.Limit > 0 {
		end = min(start+opts.Limit, len(matches))
	}
	return matches[start:end], len(matches), nil
}

// =============================================================================
// Role Operations
// =============================================================================

// CreateRole creates a new role.
func (a *IAMServiceAdapter) CreateRole(ctx context.Context, role *iam.Role) (*iam.Role, error) {
	if role == nil {
		return nil, api.NewNilInputError("iam.grpc.CreateRole", "role")
	}

	opts := iam.CreateRoleOptions{
		ID:          role.ID,
		Name:        role.Name,
		Description: role.Description,
		Permissions: role.Permissions,
	}

	return a.identityStore.CreateRole(ctx, role.TenantID, opts)
}

// GetRole retrieves a role by ID.
func (a *IAMServiceAdapter) GetRole(ctx context.Context, tenantID, roleID string) (*iam.Role, error) {
	return a.identityStore.GetRole(ctx, tenantID, roleID)
}

// UpdateRole updates an existing role.
func (a *IAMServiceAdapter) UpdateRole(ctx context.Context, role *iam.Role) (*iam.Role, error) {
	if role == nil {
		return nil, api.NewNilInputError("iam.grpc.UpdateRole", "role")
	}

	opts := iam.UpdateRoleOptions{
		Name:        &role.Name,
		Description: &role.Description,
		Permissions: &role.Permissions,
	}

	return a.identityStore.UpdateRole(ctx, role.TenantID, role.ID, opts)
}

// DeleteRole deletes a role.
func (a *IAMServiceAdapter) DeleteRole(ctx context.Context, tenantID, roleID string) error {
	return a.identityStore.DeleteRole(ctx, tenantID, roleID)
}

// ListRoles lists one page of roles; total is the number of roles in the
// tenant, not the length of the page.
func (a *IAMServiceAdapter) ListRoles(ctx context.Context, tenantID string, limit, offset int) ([]*iam.Role, int, error) {
	opts := iam.ListOptions{
		Limit:  limit,
		Offset: offset,
	}

	roles, err := a.identityStore.ListRoles(ctx, tenantID, opts)
	if err != nil {
		return nil, 0, err
	}

	total, err := countListing(listCountPageSize, func(limit, offset int) (int, error) {
		page := opts
		page.Limit, page.Offset = limit, offset
		items, err := a.identityStore.ListRoles(ctx, tenantID, page)
		return len(items), err
	})
	if err != nil {
		return nil, 0, err
	}

	return roles, total, nil
}

// AssignRole assigns a role to a user.
func (a *IAMServiceAdapter) AssignRole(ctx context.Context, tenantID string, userID uint64, role string) error {
	return a.identityStore.AssignRole(ctx, tenantID, userID, role)
}

// RevokeRole revokes a role from a user.
func (a *IAMServiceAdapter) RevokeRole(ctx context.Context, tenantID string, userID uint64, role string) error {
	return a.identityStore.RevokeRole(ctx, tenantID, userID, role)
}

// ListUserRoleBindings returns the user's go-qrdb role bindings.
func (a *IAMServiceAdapter) ListUserRoleBindings(ctx context.Context, tenantID string, userID uint64) ([]qrdbsdk.RoleBinding, error) {
	return a.identityStore.ListUserRoleBindings(ctx, tenantID, userID)
}

// AddUserRoleBinding binds b to the user.
func (a *IAMServiceAdapter) AddUserRoleBinding(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
	return a.identityStore.AddUserRoleBinding(ctx, tenantID, userID, b)
}

// AssignRoleBounded assigns roleID to the user when check allows granting it,
// deciding inside the write (iam.IdentityStore.AssignRoleBounded).
func (a *IAMServiceAdapter) AssignRoleBounded(ctx context.Context, tenantID string, userID uint64, roleID string, check iam.RoleGrantCheck) error {
	return a.identityStore.AssignRoleBounded(ctx, tenantID, userID, roleID, check)
}

// AddUserRoleBindingBounded binds b to the user when check allows granting
// the bound role, deciding inside the write
// (iam.IdentityStore.AddUserRoleBindingBounded).
func (a *IAMServiceAdapter) AddUserRoleBindingBounded(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding, check iam.RoleGrantCheck) error {
	return a.identityStore.AddUserRoleBindingBounded(ctx, tenantID, userID, b, check)
}

// RemoveUserRoleBinding unbinds b from the user.
func (a *IAMServiceAdapter) RemoveUserRoleBinding(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
	return a.identityStore.RemoveUserRoleBinding(ctx, tenantID, userID, b)
}

// ReconcileBuiltInRoles converges a tenant's stored built-in roles onto the
// definitions the running build carries.
func (a *IAMServiceAdapter) ReconcileBuiltInRoles(ctx context.Context, tenantID string) (*iam.RoleReconcileReport, error) {
	return a.identityStore.ReconcileBuiltInRoles(ctx, tenantID)
}

// =============================================================================
// Application Operations
// =============================================================================

// RegisterApp registers a new OAuth application.
func (a *IAMServiceAdapter) RegisterApp(ctx context.Context, app *iam.Application) (*iam.Application, error) {
	if app == nil {
		return nil, api.NewNilInputError("iam.grpc.RegisterApp", "application")
	}

	opts := iam.RegisterAppOptions{
		Name:                    app.Name,
		RedirectURIs:            app.RedirectURIs,
		ResourcePrefix:          app.ResourcePrefix,
		GrantTypes:              app.GrantTypes,
		ResponseTypes:           app.ResponseTypes,
		TokenEndpointAuthMethod: app.TokenEndpointAuthMethod,
	}

	return a.appManager.RegisterApp(ctx, app.TenantID, opts)
}

// GetApp retrieves an application by client ID inside tenantID. The app
// verbs below are tenant scoped so a client id from another tenant answers
// not-found, the same as a missing client.
func (a *IAMServiceAdapter) GetApp(ctx context.Context, tenantID, clientID string) (*iam.Application, error) {
	return a.appManager.GetAppInTenant(ctx, tenantID, clientID)
}

// UpdateApp updates an existing application.
func (a *IAMServiceAdapter) UpdateApp(ctx context.Context, tenantID, clientID string, opts iam.UpdateAppOptions) (*iam.Application, error) {
	return a.appManager.UpdateAppInTenant(ctx, tenantID, clientID, opts)
}

// DeleteApp deletes an application.
func (a *IAMServiceAdapter) DeleteApp(ctx context.Context, tenantID, clientID string) error {
	return a.appManager.DeleteAppInTenant(ctx, tenantID, clientID)
}

// ListApps lists one page of applications; total is the number of
// applications in the tenant, not the length of the page.
func (a *IAMServiceAdapter) ListApps(ctx context.Context, tenantID string, limit, offset int) ([]*iam.Application, int, error) {
	// One scan gives both the page and the total, so they agree and a
	// listing costs one storage scan instead of two.
	all, err := scanListing(listCountPageSize, func(limit, offset int) ([]*iam.Application, error) {
		return a.appManager.ListApps(ctx, tenantID, iam.ListOptions{Limit: limit, Offset: offset})
	})
	if err != nil {
		return nil, 0, err
	}
	total := len(all)

	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return []*iam.Application{}, total, nil
	}
	end := total
	if limit > 0 && offset+limit < total {
		end = offset + limit
	}
	return all[offset:end], total, nil
}

// RotateAppSecret rotates an application's client secret.
func (a *IAMServiceAdapter) RotateAppSecret(ctx context.Context, tenantID, clientID string) (*iam.Application, error) {
	return a.appManager.RotateSecretInTenant(ctx, tenantID, clientID)
}

// =============================================================================
// Policy Operations
// =============================================================================

// CreatePolicy creates a new policy.
func (a *IAMServiceAdapter) CreatePolicy(ctx context.Context, policy *iam.Policy) (*iam.Policy, error) {
	if policy == nil {
		return nil, api.NewNilInputError("iam.grpc.CreatePolicy", "policy")
	}

	// PolicyEngine.CreatePolicy needs tenantID explicitly
	err := a.policyEngine.CreatePolicy(ctx, policy.Metadata.Tenant, policy)
	if err != nil {
		return nil, service.PolicyCreateError("iam.grpc.CreatePolicy", err)
	}

	// Return what was stored, not the caller's input.
	return a.policyEngine.GetPolicy(ctx, policy.Metadata.Tenant, policy.Metadata.Name)
}

// GetPolicy retrieves a policy by name.
func (a *IAMServiceAdapter) GetPolicy(ctx context.Context, tenantID, policyName string) (*iam.Policy, error) {
	return a.policyEngine.GetPolicy(ctx, tenantID, policyName)
}

// UpdatePolicy updates an existing policy.
func (a *IAMServiceAdapter) UpdatePolicy(ctx context.Context, policy *iam.Policy) (*iam.Policy, error) {
	if policy == nil {
		return nil, api.NewNilInputError("iam.grpc.UpdatePolicy", "policy")
	}

	// PolicyEngine.UpdatePolicy needs tenantID explicitly
	err := a.policyEngine.UpdatePolicy(ctx, policy.Metadata.Tenant, policy)
	if err != nil {
		return nil, err
	}

	// Return what was stored, not the caller's input.
	return a.policyEngine.GetPolicy(ctx, policy.Metadata.Tenant, policy.Metadata.Name)
}

// DeletePolicy deletes a policy.
func (a *IAMServiceAdapter) DeletePolicy(ctx context.Context, tenantID, policyName string) error {
	return a.policyEngine.DeletePolicy(ctx, tenantID, policyName)
}

// ListPolicies lists one page of policies; total is the number of policies
// in the tenant, not the length of the page.
func (a *IAMServiceAdapter) ListPolicies(ctx context.Context, tenantID string, limit, offset int) ([]*iam.Policy, int, error) {
	opts := iam.ListOptions{
		Limit:  limit,
		Offset: offset,
	}

	policies, err := a.policyEngine.ListPolicies(ctx, tenantID, opts)
	if err != nil {
		return nil, 0, err
	}

	total, err := countListing(listCountPageSize, func(limit, offset int) (int, error) {
		page := opts
		page.Limit, page.Offset = limit, offset
		items, err := a.policyEngine.ListPolicies(ctx, tenantID, page)
		return len(items), err
	})
	if err != nil {
		return nil, 0, err
	}

	return policies, total, nil
}

// ValidatePolicy validates a policy YAML without creating it.
func (a *IAMServiceAdapter) ValidatePolicy(ctx context.Context, tenantID, name string, specYAML []byte) (bool, []string, error) {
	// Parse with the strict decoder CreatePolicy uses, so a document this
	// reports valid is one CreatePolicy accepts.
	policy, err := iam.ParsePolicyYAML(specYAML, iam.PolicyMetadata{Tenant: tenantID})
	if err != nil {
		return false, []string{err.Error()}, nil
	}

	// Check the document against the name it will be stored under; an
	// empty name checks nothing.
	if err := iam.CheckPolicyName(policy, name); err != nil {
		return false, []string{err.Error()}, nil
	}

	if err := a.policyEngine.ValidatePolicy(policy); err != nil {
		return false, []string{err.Error()}, nil
	}

	return true, nil, nil
}

// TestPolicy tests a policy against a specific request.
func (a *IAMServiceAdapter) TestPolicy(ctx context.Context, tenantID string, req *iam.CheckRequest) (*iam.CheckResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("iam.grpc.TestPolicy", "check request")
	}

	// Ensure tenant ID is set in the request
	req.Subject.TenantID = tenantID

	// PolicyEngine has an Evaluate method for checking requests
	return a.policyEngine.Evaluate(ctx, req)
}

// =============================================================================
// Delegated Administration Operations
// =============================================================================

// CreateAdminAssignment creates a new admin assignment. The admin
// assignment calls go through the AdminManager's caller-scoped methods, so the
// caller's tenant is checked under the same lock as the write (#2745).
func (a *IAMServiceAdapter) CreateAdminAssignment(ctx context.Context, opts iam.CreateAdminAssignmentOptions) (*iam.AdminAssignment, error) {
	if a.adminManager == nil {
		return nil, api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.CreateAssignmentForCaller(ctx, opts)
}

// GetAdminAssignment retrieves an admin assignment by ID.
func (a *IAMServiceAdapter) GetAdminAssignment(ctx context.Context, id string) (*iam.AdminAssignment, error) {
	if a.adminManager == nil {
		return nil, api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.GetAssignmentForCaller(ctx, id)
}

// UpdateAdminAssignment updates an existing admin assignment.
func (a *IAMServiceAdapter) UpdateAdminAssignment(ctx context.Context, id string, opts iam.UpdateAdminAssignmentOptions) (*iam.AdminAssignment, error) {
	if a.adminManager == nil {
		return nil, api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.UpdateAssignmentForCaller(ctx, id, opts)
}

// DeleteAdminAssignment deletes an admin assignment.
func (a *IAMServiceAdapter) DeleteAdminAssignment(ctx context.Context, id string) error {
	if a.adminManager == nil {
		return api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.DeleteAssignmentForCaller(ctx, id)
}

// ListAdminAssignments lists admin assignments with filters.
func (a *IAMServiceAdapter) ListAdminAssignments(ctx context.Context, opts iam.ListAdminAssignmentsOptions) ([]*iam.AdminAssignment, error) {
	if a.adminManager == nil {
		return nil, api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.ListAssignmentsForCaller(ctx, opts)
}

// CheckAdminPermission checks if an admin has a specific permission.
func (a *IAMServiceAdapter) CheckAdminPermission(ctx context.Context, req *iam.AdminCheckRequest) (*iam.AdminCheckResponse, error) {
	if a.adminManager == nil {
		return nil, api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.CheckPermission(ctx, req)
}

// StartImpersonation starts an impersonation session.
func (a *IAMServiceAdapter) StartImpersonation(ctx context.Context, opts *iam.StartImpersonationOptions) (*iam.ImpersonationSession, error) {
	if a.adminManager == nil {
		return nil, api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.StartImpersonation(ctx, opts)
}

// EndImpersonation ends an impersonation session.
func (a *IAMServiceAdapter) EndImpersonation(ctx context.Context, sessionID string) error {
	if a.adminManager == nil {
		return api.NewServiceNotConfiguredError("admin manager")
	}
	// EndImpersonation answers not-found for a session in another tenant,
	// checked under the manager lock with the end itself (#2745).
	return a.adminManager.EndImpersonation(ctx, sessionID)
}

// GetActiveImpersonations retrieves active impersonation sessions.
func (a *IAMServiceAdapter) GetActiveImpersonations(ctx context.Context, adminUserID uint64) ([]*iam.ImpersonationSession, error) {
	if a.adminManager == nil {
		return nil, api.NewServiceNotConfiguredError("admin manager")
	}
	return a.adminManager.GetActiveImpersonations(ctx, adminUserID)
}

// =============================================================================
// GDPR Consent Operations
// =============================================================================

// GrantConsent grants consent for a specific purpose.
func (a *IAMServiceAdapter) GrantConsent(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose, version string, expiresAt *time.Time, ipAddress, userAgent string) (*iam.Consent, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.GrantConsent(ctx, tenantID, userID, purpose, version, expiresAt, ipAddress, userAgent)
}

// WithdrawConsent withdraws a previously granted consent.
func (a *IAMServiceAdapter) WithdrawConsent(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose, ipAddress, userAgent string) error {
	if a.gdprManager == nil {
		return api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.WithdrawConsent(ctx, tenantID, userID, purpose, ipAddress, userAgent)
}

// GetConsent retrieves a specific consent.
func (a *IAMServiceAdapter) GetConsent(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose) (*iam.Consent, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.GetConsent(ctx, tenantID, userID, purpose)
}

// ListUserConsents lists all consents for a user.
func (a *IAMServiceAdapter) ListUserConsents(ctx context.Context, tenantID string, userID uint64) ([]*iam.Consent, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.ListUserConsents(ctx, tenantID, userID)
}

// =============================================================================
// GDPR Data Export Operations
// =============================================================================

// RequestExport creates a new data export request.
func (a *IAMServiceAdapter) RequestExport(ctx context.Context, tenantID string, userID, requestedBy uint64, format iam.DataExportFormat, includeCategories, excludeCategories []string) (*iam.DataExportRequest, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.RequestExport(ctx, tenantID, userID, requestedBy, format, includeCategories, excludeCategories)
}

// GetExportStatus retrieves the status of an export request.
func (a *IAMServiceAdapter) GetExportStatus(ctx context.Context, exportID string) (*iam.DataExportRequest, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.GetExportStatus(ctx, exportID)
}

// GenerateExport generates a user data export.
func (a *IAMServiceAdapter) GenerateExport(ctx context.Context, exportID string) (*iam.UserDataExport, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.GenerateExport(ctx, exportID)
}

// =============================================================================
// GDPR Data Deletion Operations
// =============================================================================

// RequestDeletion creates a new data deletion request.
func (a *IAMServiceAdapter) RequestDeletion(ctx context.Context, tenantID string, userID, requestedBy uint64, reason string, deleteCategories, preserveCategories []string, gracePeriodDays int) (*iam.DataDeletionRequest, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.RequestDeletion(ctx, tenantID, userID, requestedBy, reason, deleteCategories, preserveCategories, gracePeriodDays)
}

// CancelDeletion cancels a pending deletion request.
func (a *IAMServiceAdapter) CancelDeletion(ctx context.Context, deletionID, cancelledBy string) error {
	if a.gdprManager == nil {
		return api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.CancelDeletion(ctx, deletionID, cancelledBy)
}

// ProcessDeletion processes a deletion request.
func (a *IAMServiceAdapter) ProcessDeletion(ctx context.Context, deletionID string) (*iam.DeletionSummary, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.ProcessDeletion(ctx, deletionID)
}

// GetDeletionStatus retrieves the status of a deletion request.
func (a *IAMServiceAdapter) GetDeletionStatus(ctx context.Context, deletionID string) (*iam.DataDeletionRequest, error) {
	if a.gdprManager == nil {
		return nil, api.NewServiceNotConfiguredError("GDPR manager")
	}
	return a.gdprManager.GetDeletionStatus(ctx, deletionID)
}
