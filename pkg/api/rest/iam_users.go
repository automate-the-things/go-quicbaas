//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ListUsers handles GET /api/v1/tenants/{tenant_id}/users - List users in a tenant.
func (h *IAMHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Parse query parameters
	limit := 100
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 1000 {
			limit = l
		}
	}

	offset := 0
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if o, err := strconv.Atoi(offsetStr); err == nil && o >= 0 {
			offset = o
		}
	}

	// Get identity store from service
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return
	}

	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return
	}

	// Validate tenant exists
	_, err = store.GetTenant(tenantctx.WithSystem(ctx), tenantID) // the tenant catalog lives in the system namespace
	if err != nil {
		RespondIAMError(w, r, http.StatusNotFound,
			NewIAMAPIError(ErrNotFound, "tenant not found"))
		return
	}

	// List users
	opts := iam.ListUsersOptions{
		Limit:  limit,
		Offset: offset,
	}

	users, err := store.ListUsers(ctx, tenantID, opts)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Build response
	resp := map[string]interface{}{
		"users":  users,
		"limit":  limit,
		"offset": offset,
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// CreateUser handles POST /api/v1/tenants/{tenant_id}/users - Create a new user.
func (h *IAMHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	// Whether a system caller is issuing into another tenant is read before
	// urlTenant rebinds the request to the URL's tenant.
	systemIssued := false
	if caller, err := tenantctx.FromContext(r.Context(), "rest.IAM"); err == nil {
		systemIssued = tenantctx.IsSystem(caller) && caller != tenantID
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse request
	// There is deliberately no "id": the identity is the Snowflake the store
	// mints, so an id supplied here could only name a record in some other
	// system. A caller that sent one used to get it back and then find nothing
	// under it, because the store minted its own anyway.
	var req struct {
		Email             string            `json:"email"`
		Username          string            `json:"username,omitempty"`
		Name              string            `json:"name,omitempty"`
		Attributes        map[string]string `json:"attributes,omitempty"`
		Enabled           *bool             `json:"enabled,omitempty"`
		AuthMethods       []string          `json:"auth_methods,omitempty"`
		Roles             []string          `json:"roles,omitempty"`
		Lifecycle         iam.Lifecycle     `json:"lifecycle,omitempty"`
		InviteExpiryHours int               `json:"invite_expiry_hours,omitempty"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	// Validate required fields
	if req.Email == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "email is required"))
		return
	}

	// A create that names roles or attributes also needs roles:assign in the
	// target tenant, mirroring go-qrdb's native
	// AuthorizeRoleAssignmentWriteOnCreate; an unwired authorizer is
	// unavailable (503), as main's create check answers it.
	if (len(req.Roles) > 0 || len(req.Attributes) > 0) &&
		!h.server.authorizePermissionInTenant(w, r, tenantID, roleAssignmentResource, roleAssignmentAction) {
		return
	}

	// User quota (max users per tenant) is enforced by qrdb's TenantServicer.
	// qrdb will return a quota-exceeded error if the limit is reached; the
	// service layer propagates that as a 403 Forbidden through the normal error
	// path below. No BaaS-local count is maintained here.
	opts := iam.CreateUserOptions{
		Email:      req.Email,
		Username:   req.Username,
		Name:       req.Name,
		Attributes: req.Attributes,
		// A pointer so an omitted "enabled" means "unspecified", not false.
		// As a plain bool it meant every create without the field explicitly
		// set would have suspended the user the moment CreateUser started
		// honouring it.
		Enabled: req.Enabled,
		// Roles are validated against the tenant's role store by
		// IdentityStore.CreateUser BEFORE the user record is written
		// (validate-before-create), matching the gRPC/Unix adapter contract.
		Roles:       req.Roles,
		AuthMethods: req.AuthMethods,
		Lifecycle:   req.Lifecycle,
	}

	// Get identity store
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return
	}

	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return
	}

	// The system tenant's one user create in another tenant is the first
	// owner invite: a pending account bound to the tenant's administrator
	// role. Anything else is refused, whether or not the tenant has an owner.
	if systemIssued && !isOwnerInvite(ctx, store, tenantID, opts) {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "the system tenant may only invite a tenant's first owner"))
		return
	}

	// A pending account is activated through an invite, so the invite store is
	// resolved before anything is written: failing here leaves nothing behind.
	// An unwired store is passed on as nil: CreateInvitedUser judges the
	// request first, so a malformed one is answered 400 whatever the wiring
	// (#335), and then refuses a well-formed pending create on the nil store
	// with the same Unavailable every other transport reports.
	var inviteStore iam.InviteStore
	if opts.EffectiveLifecycle() == iam.LifecyclePending {
		inviteStore, err = h.lookupInviteStore(ctx)
		if err != nil {
			h.server.handleServiceError(w, r, err)
			return
		}
	}

	// A user with no roles authenticates into an authorization vacuum: every
	// request it makes is denied, and nothing says why. REST refuses it
	// before anything is written rather than accept it silently (#75); a
	// blank name is no role either. The shared field checks run first so a
	// malformed request is still refused for what is malformed about it.
	if err := iam.ValidateCreateUserOptions(tenantID, opts); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if !hasNamedRole(req.Roles) {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "at least one role is required"))
		return
	}

	// The user, its invite and the rollback of a create that cannot complete
	// all live in the service layer, shared with every other transport. The
	// token is minted by go-qrdb and returned exactly once, here.
	inviteExpiry := time.Duration(req.InviteExpiryHours) * time.Hour
	// A system-issued create is a first-owner invite: it rechecks ownership
	// after the write and refuses, spending the token, if an owner activated.
	createInvited := store.CreateInvitedUser
	if systemIssued {
		createInvited = store.CreateFirstOwnerInvite
	}
	user, inviteToken, invite, err := createInvited(ctx, tenantID, opts, inviteStore, inviteExpiry)
	if err != nil {
		var rollbackErr *iam.UserRollbackError
		if errors.As(err, &rollbackErr) {
			h.logAuditEvent(ctx, tenantID, iam.AuditEventUserManagement,
				iam.AuditCategorySecurity, "create.rollback", iam.AuditOutcomeFailure,
				&iam.AuditResource{Type: "user", ID: strconv.FormatUint(rollbackErr.UserID, 10)},
				map[string]interface{}{"error": rollbackErr.Rollback.Error()})
		}
		h.server.handleServiceError(w, r, err)
		return
	}

	// An account that is not pending has nothing to activate, so it gets no
	// invite and the response carries no token.
	if inviteToken == "" {
		h.logAuditEvent(ctx, tenantID,
			iam.AuditEventUserManagement,
			iam.AuditCategoryAdministration,
			"create",
			iam.AuditOutcomeSuccess,
			&iam.AuditResource{Type: "user", ID: strconv.FormatUint(user.ID, 10), Name: user.Email},
			map[string]interface{}{"email": user.Email, "lifecycle": string(user.Lifecycle)},
		)
		RespondJSON(w, r, http.StatusCreated, user)
		return
	}

	// HOST COMES FROM THE REQUEST, so an admin must create invites via the host
	// the invitee will use. WebAuthn refuses a ceremony whose origin does not
	// match the configured RP ID, so an invite minted through 127.0.0.1 yields a
	// link that loads and then fails at the key. The REST layer cannot see the
	// IAM WebAuthn config to override this; until it can, the constraint is
	// stated here rather than left to be discovered at the authenticator.
	scheme := "https"
	if r.TLS == nil {
		scheme = "http"
	}
	host := r.Host
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" {
		host = fwd
	}
	inviteURL := iam.InviteURL(scheme+"://"+host, tenantID, inviteToken)

	// Log audit event
	h.logAuditEvent(ctx, tenantID,
		iam.AuditEventUserManagement,
		iam.AuditCategoryAdministration,
		"create",
		iam.AuditOutcomeSuccess,
		&iam.AuditResource{Type: "user", ID: strconv.FormatUint(user.ID, 10), Name: user.Email},
		// The STORED methods, not the requested ones: an audit line that
		// reports the request cannot be used to answer what the account may
		// actually present.
		map[string]interface{}{"email": user.Email, "auth_methods": user.AuthMethods},
	)

	// Return the canonical user object (matches the shape returned by GetUser/
	// UpdateUser/ListUsers) with the invite appended. The invite fields come
	// from the invite store, which owns them; the user record carries neither.
	RespondJSON(w, r, http.StatusCreated, struct {
		*iam.User
		InviteToken     string    `json:"invite_token,omitempty"`
		InviteExpiresAt time.Time `json:"invite_expires_at,omitempty"`
		InviteURL       string    `json:"invite_url,omitempty"`
	}{
		User:            user,
		InviteToken:     inviteToken,
		InviteExpiresAt: invite.ExpiresAt,
		InviteURL:       inviteURL,
	})
}

// isOwnerInvite reports whether opts describe a first owner invite into
// tenantID: a pending account whose every role is the tenant's own
// administrator role, with at least one role named. Roles are matched by the
// IDs the tenant's administrator roles are stored under, so another tenant's
// role of the same name is refused; IDs that cannot be resolved refuse all.
func isOwnerInvite(ctx context.Context, store *iam.IdentityStore, tenantID string, opts iam.CreateUserOptions) bool {
	if opts.EffectiveLifecycle() != iam.LifecyclePending || len(opts.Roles) == 0 {
		return false
	}
	ownerRoleIDs, err := store.TenantOwnerRoleIDs(ctx, tenantID)
	if err != nil {
		return false
	}
	for _, roleID := range opts.Roles {
		if !slices.Contains(ownerRoleIDs, roleID) {
			return false
		}
	}
	return true
}

// hasNamedRole reports whether roles names at least one role.
func hasNamedRole(roles []string) bool {
	for _, role := range roles {
		if strings.TrimSpace(role) != "" {
			return true
		}
	}
	return false
}

// GetUser handles GET /api/v1/tenants/{tenant_id}/users/{user_id} - Get a specific user.
func (h *IAMHandler) GetUser(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}

	// Get identity store
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return
	}

	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return
	}

	// Get user
	user, err := store.GetUser(ctx, tenantID, userID)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, user)
}

// UpdateUser handles PUT /api/v1/tenants/{tenant_id}/users/{user_id} - Update a user.
func (h *IAMHandler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse request
	var req struct {
		Email       *string            `json:"email,omitempty"`
		Username    *string            `json:"username,omitempty"`
		Name        *string            `json:"name,omitempty"`
		Attributes  *map[string]string `json:"attributes,omitempty"`
		Enabled     *bool              `json:"enabled,omitempty"`
		Roles       *[]string          `json:"roles,omitempty"`
		AuthMethods *[]string          `json:"auth_methods,omitempty"`
		Lifecycle   *iam.Lifecycle     `json:"lifecycle,omitempty"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	// Get identity store
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return
	}

	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return
	}

	// Any explicit roles array is a role assignment, so it needs roles:assign
	// on top of the route's users:update, even when it equals the roles the
	// user holds now: an equality exemption decided on an earlier read would
	// let a concurrent revocation be undone by this write (Codex 8269). The
	// list replaces the user's roles, so it can also remove roles and needs
	// roles:unassign as well; an empty list removes them all.
	if (req.Roles != nil || req.Attributes != nil) &&
		!h.authorizeUserWrite(w, r, tenantID, roleAssignmentResource, roleAssignmentAction) {
		return
	}
	if req.Roles != nil &&
		!h.authorizeUserWrite(w, r, tenantID, roleAssignmentResource, roleUnassignmentAction) {
		return
	}
	// Enabling or disabling the account is a lifecycle change, which gRPC and
	// the approve and reject routes gate on users:enable and users:disable.
	for _, action := range accountStateActions(req.Enabled, req.Lifecycle) {
		if !h.authorizeUserWrite(w, r, tenantID, "users", action) {
			return
		}
	}
	// Changing another user's email, username or sign-in methods is a
	// credential change (the username is the password-login handle and a
	// caller-resolution key), which needs the tenant admin grant; a user may
	// change their own.
	if (req.Email != nil || req.Username != nil || req.AuthMethods != nil) &&
		!h.server.requireSelfOrPermissionInTenant(w, r, tenantID, "user_id", "tenants", "create") {
		return
	}

	// Update user
	opts := iam.UpdateUserOptions{
		Email:      req.Email,
		Username:   req.Username,
		Name:       req.Name,
		Attributes: req.Attributes,
		// A pointer so an omitted "enabled" means "unspecified", not false.
		// As a plain bool it meant every create without the field explicitly
		// set would have suspended the user the moment CreateUser started
		// honouring it.
		Enabled: req.Enabled,
		// Forwarded, so a caller that sends them observes the change. Accepting
		// an account-state field and answering 200 with nothing changed is the
		// fail-open shape: the caller believes the account was disabled.
		AuthMethods: req.AuthMethods,
		Lifecycle:   req.Lifecycle,
		Roles:       req.Roles,
	}

	user, err := store.UpdateUser(ctx, tenantID, userID, opts)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, user)
}

// accountStateActions returns the users permission actions an update that
// sets enabled or lifecycle needs, beyond users:update: "enable" to enable an
// account or make it active, "disable" to disable it or move it to any other
// state. An update that sets neither, or an empty lifecycle, needs none.
func accountStateActions(enabled *bool, lifecycle *iam.Lifecycle) []string {
	var enable, disable bool
	if enabled != nil {
		if *enabled {
			enable = true
		} else {
			disable = true
		}
	}
	if lifecycle != nil && *lifecycle != "" {
		if *lifecycle == iam.LifecycleActive {
			enable = true
		} else {
			disable = true
		}
	}
	var actions []string
	if enable {
		actions = append(actions, "enable")
	}
	if disable {
		actions = append(actions, "disable")
	}
	return actions
}

// Role assignment is the "roles:assign" permission, the one the AssignRole
// route declares.
const (
	roleAssignmentResource = "roles"
	roleAssignmentAction   = "assign"
	roleUnassignmentAction = "unassign"
)

// authorizeUserWrite reports whether the caller holds resource:action in
// tenantID, and answers the request when it does not. A user create or update
// that carries roles or attributes assigns them as surely as AssignRole does,
// so it needs the same roles:assign: without it, a caller holding only
// users:update could write the tenant Admin role into its own account (Codex
// 8243), or the attributes ABAC decides on. An update that enables or
// disables the account needs users:enable or users:disable, as gRPC and the
// approve and reject routes ask. The decision is go-qrdb's RBAC authorizer's,
// the one the route permissions use. It fails closed: no authorizer, or an
// unavailable one, answers 503; no identity answers 401; a denial answers 403.
func (h *IAMHandler) authorizeUserWrite(w http.ResponseWriter, r *http.Request, tenantID, resource, action string) bool {
	return h.server.authorizePermissionInTenant(w, r, tenantID, resource, action)
}

// DeleteUser handles DELETE /api/v1/tenants/{tenant_id}/users/{user_id} - Delete a user.
func (h *IAMHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}

	// Get identity store
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return
	}

	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return
	}

	// Delete user
	if err := store.DeleteUser(ctx, tenantID, userID); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondNoContent(w, r)
}

// AssignRole handles POST /api/v1/tenants/{tenant_id}/users/{user_id}/roles - Assign a role to a user.
func (h *IAMHandler) AssignRole(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse request
	var req struct {
		RoleID string `json:"role_id"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	if req.RoleID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "role_id is required"))
		return
	}

	// Get identity store
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return
	}

	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return
	}

	// The route permission reads the token's claims; recheck the caller's
	// stored grants so a role revoked after the token was minted no longer
	// assigns roles.
	if !h.authorizeUserWrite(w, r, tenantID, roleAssignmentResource, roleAssignmentAction) {
		return
	}

	// Assign role
	if err := store.AssignRole(ctx, tenantID, userID, req.RoleID); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondNoContent(w, r)
}

// RevokeRole handles DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/roles/{role} - Revoke a role from a user.
func (h *IAMHandler) RevokeRole(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}

	roleID := chi.URLParam(r, "role")
	if roleID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "role ID is required"))
		return
	}

	// Get identity store
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return
	}

	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return
	}

	// Recheck the caller's stored grants, as AssignRole does.
	if !h.authorizeUserWrite(w, r, tenantID, roleAssignmentResource, roleUnassignmentAction) {
		return
	}

	// Revoke role
	if err := store.RevokeRole(ctx, tenantID, userID, roleID); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondNoContent(w, r)
}
