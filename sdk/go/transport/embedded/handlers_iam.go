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

package embedded

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/tenantsettings"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// IAM dispatch — accessors
// =============================================================================
//
// service.QuicBaaS does not declare IAM accessor methods directly on the
// public interface; the concrete *quicBaaS implementation exposes
// GetTenantManager / GetIdentityStore / GetPolicyEngine / GetAppManager via
// structural type assertions used elsewhere in QuicBaaS (see
// pkg/api/rest/iam_*.go for the same pattern). The embedded transport
// uses identical structural assertions so callers do not need to depend on
// concrete types.

type tenantManagerProvider interface {
	GetTenantManager(ctx context.Context) (iam.TenantManager, error)
}

type identityStoreProvider interface {
	GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
}

type inviteStoreProvider interface {
	GetInviteStore(ctx context.Context) (iam.InviteStore, error)
}

func tenantManagerFor(ctx context.Context, svc service.QuicBaaS) (iam.TenantManager, error) {
	p, ok := svc.(tenantManagerProvider)
	if !ok {
		return nil, NewServiceNotConfiguredError("IAM.Tenant")
	}
	mgr, err := p.GetTenantManager(ctx)
	if err != nil {
		return nil, err
	}
	if mgr == nil {
		return nil, NewServiceNotConfiguredError("IAM.Tenant")
	}
	return mgr, nil
}

func identityStoreFor(ctx context.Context, svc service.QuicBaaS) (*iam.IdentityStore, error) {
	p, ok := svc.(identityStoreProvider)
	if !ok {
		return nil, NewServiceNotConfiguredError("IAM.Identity")
	}
	store, err := p.GetIdentityStore(ctx)
	if err != nil {
		return nil, err
	}
	if store == nil {
		return nil, NewServiceNotConfiguredError("IAM.Identity")
	}
	return store, nil
}

// requestPath returns the value of the Path field on req via reflection.
// Several SDK request types are unexported; this avoids compile-time
// coupling to those types while still extracting the data we need.
func iamRequestField(req interface{}, name string) (string, bool) {
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return "", false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return "", false
	}
	f := v.FieldByName(name)
	if !f.IsValid() || f.Kind() != reflect.String {
		return "", false
	}
	return f.String(), true
}

// iamRequestPayload extracts the *T an SDK sub-client wraps inside its
// transport request. Several of those wrapper structs are unexported (e.g.
// iam.createAdminAssignmentRequest), so the embedded transport cannot name
// their type — but their fields are exported, so reflection reaches the
// payload without the SDK having to widen its API surface. name is the field
// (or embedded type) holding the payload; a request that is already a *T is
// returned as-is, which is the shape the tenant handlers receive.
func iamRequestPayload[T any](req interface{}, name string) (*T, bool) {
	if typed, ok := req.(*T); ok {
		return typed, typed != nil
	}
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return nil, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil, false
	}
	f := v.FieldByName(name)
	if !f.IsValid() || !f.CanInterface() {
		return nil, false
	}
	typed, ok := f.Interface().(*T)
	if !ok || typed == nil {
		return nil, false
	}
	return typed, true
}

// =============================================================================
// Tenant handlers (quicbaas.IAM.Tenant/*)
// =============================================================================

func handleIAMTenantCreate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := tenantManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	r, ok := req.(*iamsdk.CreateTenantRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Tenant", "Create",
			"*iam.CreateTenantRequest", typeNameOf(req))
	}
	if err := iam.CheckTenantFieldsStored(r.Description != "", len(r.Metadata) > 0, false); err != nil {
		return nil, err
	}
	id, err := newTenantID(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	values, err := tenantsettings.Parse(r.DisplayName, r.Settings)
	if err != nil {
		return nil, err
	}
	// EngineQuotas is the limits-only create-time view; Quotas() widens it to
	// the engine struct with every usage counter left at zero, which is what
	// the tenant manager expects.
	t, err := mgr.CreateTenant(ctx, iam.CreateTenantOptions{
		ID:                 id,
		Name:               r.Name,
		Settings:           newTenantSettings(values),
		IsolationType:      r.IsolationType,
		EngineQuotas:       r.EngineQuotas.Quotas(),
		EngineEntitlements: r.EngineEntitlements,
	})
	if err != nil {
		return nil, err
	}
	return tenantToSDK(t), nil
}

func handleIAMTenantGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := tenantManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	id, ok := iamRequestField(req, "TenantID")
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Tenant", "Get",
			"struct with TenantID field", typeNameOf(req))
	}
	if _, _, err := tenantctx.AdminTarget(ctx, embeddedTenantOp, id); err != nil {
		return nil, err
	}
	t, err := mgr.GetTenant(ctx, id)
	if err != nil {
		return nil, err
	}
	return tenantToSDK(t), nil
}

func handleIAMTenantUpdate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := tenantManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	innerField := v.FieldByName("Request")
	var sdkReq *iamsdk.UpdateTenantRequest
	if innerField.IsValid() && !innerField.IsNil() {
		if r, ok := innerField.Interface().(*iamsdk.UpdateTenantRequest); ok {
			sdkReq = r
		}
	}
	if sdkReq == nil {
		// Direct *iamsdk.UpdateTenantRequest call (rare).
		if r, ok := req.(*iamsdk.UpdateTenantRequest); ok {
			sdkReq = r
		}
	}
	if sdkReq == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Tenant", "Update",
			"*iam.UpdateTenantRequest", typeNameOf(req))
	}
	if err := iam.CheckTenantFieldsStored(sdkReq.Description != "", len(sdkReq.Metadata) > 0, sdkReq.Status != nil); err != nil {
		return nil, err
	}
	if _, _, err := tenantctx.AdminTarget(ctx, embeddedTenantOp, tenantID); err != nil {
		return nil, err
	}
	values, err := tenantsettings.Parse(sdkReq.DisplayName, sdkReq.Settings)
	if err != nil {
		return nil, err
	}
	// A setting the request does not name keeps its stored value, and so does
	// the tenant's Name.
	t, err := mgr.UpdateTenant(ctx, tenantID, iam.UpdateTenantOptions{
		SettingsUpdate: tenantSettingsUpdate(values),
	})
	if err != nil {
		return nil, err
	}
	return tenantToSDK(t), nil
}

// embeddedTenantOp names the tenant verbs in a refusal of their target.
const embeddedTenantOp = "embedded.iam.tenant"

// newTenantID returns the ID of the tenant a create stores. A tenant caller
// names only its own tenant. A system caller names any tenant, or none: the
// tenant manager then generates the ID.
func newTenantID(ctx context.Context, requested string) (string, error) {
	_, target, err := tenantctx.AdminTarget(ctx, embeddedTenantOp, requested)
	if err != nil {
		return "", err
	}
	if tenantctx.IsSystem(target) {
		return requested, nil
	}
	return target, nil
}

// newTenantSettings returns the settings of a new tenant, or nil when the
// request sets none.
func newTenantSettings(values tenantsettings.Values) *iam.TenantSettings {
	if values.IsZero() {
		return nil
	}
	settings := &iam.TenantSettings{NamedNetworks: tenantNetworks(values)}
	if values.MaxUsers != nil {
		settings.MaxUsers = int(*values.MaxUsers)
	}
	if values.MFARequired != nil {
		settings.MFAPolicy = &iam.MFAPolicy{Required: *values.MFARequired}
	}
	if values.DisplayName != nil {
		settings.DisplayName = *values.DisplayName
	}
	return settings
}

// tenantSettingsUpdate returns the update of the settings a request names, or
// nil when it names none.
func tenantSettingsUpdate(values tenantsettings.Values) *iam.TenantSettingsUpdate {
	if values.IsZero() {
		return nil
	}
	update := &iam.TenantSettingsUpdate{
		MFARequired:   values.MFARequired,
		DisplayName:   values.DisplayName,
		NamedNetworks: tenantNetworks(values),
	}
	if values.MaxUsers != nil {
		maxUsers := int(*values.MaxUsers)
		update.MaxUsers = &maxUsers
	}
	return update
}

// tenantNetworks returns the named networks of a request in the form a tenant
// stores, one CIDR block for each name as on gRPC, or nil when it has none.
func tenantNetworks(values tenantsettings.Values) map[string][]string {
	if values.NamedNetworks == nil {
		return nil
	}
	networks := make(map[string][]string, len(values.NamedNetworks))
	for name, cidr := range values.NamedNetworks {
		networks[name] = []string{cidr}
	}
	return networks
}

func handleIAMTenantDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := tenantManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	id, ok := iamRequestField(req, "TenantID")
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Tenant", "Delete",
			"struct with TenantID field", typeNameOf(req))
	}
	if _, _, err := tenantctx.AdminTarget(ctx, embeddedTenantOp, id); err != nil {
		return nil, err
	}
	if err := mgr.DeleteTenant(ctx, id); err != nil {
		return nil, err
	}
	// SDK transport returns the unexported deleteTenantResponse{} sentinel.
	return nil, nil
}

// visibleTenants returns the tenants the caller may list: a system caller lists
// every tenant, a tenant caller its own. The caller's tenant is resolved before
// the page is cut, so a page never counts a tenant the caller cannot see.
func visibleTenants(ctx context.Context, mgr iam.TenantManager, pageSize int) ([]*iam.Tenant, error) {
	_, target, err := tenantctx.AdminTarget(ctx, embeddedTenantOp, "")
	if err != nil {
		return nil, err
	}
	if tenantctx.IsSystem(target) {
		return mgr.ListTenants(ctx, iam.ListOptions{Limit: pageSize})
	}
	own, err := mgr.GetTenant(ctx, target)
	if iam.IsTenantNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []*iam.Tenant{own}, nil
}

func handleIAMTenantList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := tenantManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	pageSize := 0
	if r, ok := req.(*iamsdk.ListTenantsRequest); ok {
		pageSize = r.PageSize
	}
	tenants, err := visibleTenants(ctx, mgr, pageSize)
	if err != nil {
		return nil, err
	}
	out := &iamsdk.ListTenantsResponse{Tenants: make([]iamsdk.Tenant, 0, len(tenants))}
	for _, t := range tenants {
		out.Tenants = append(out.Tenants, *tenantToSDK(t))
	}
	return out, nil
}

// iamServiceProvider is satisfied by the server's QuicBaaS, which exposes the
// IAM service layer that owns tenant provisioning.
type iamServiceProvider interface {
	IAM() service.IAMService
}

// handleIAMTenantProvision creates a tenant and its first admin through the
// IAM service, the same service-layer path the REST and gRPC handlers use.
func handleIAMTenantProvision(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	p, ok := svc.(iamServiceProvider)
	if !ok || p.IAM() == nil {
		return nil, NewServiceNotConfiguredError("IAM.Tenant")
	}
	r, ok := req.(*iamsdk.ProvisionTenantRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Tenant", "Provision",
			"*iam.ProvisionTenantRequest", typeNameOf(req))
	}
	res, err := p.IAM().ProvisionTenant(ctx, &service.IAMProvisionTenantRequest{
		TenantID:          r.TenantID,
		Name:              r.Name,
		IsolationType:     r.IsolationType,
		AdminUsername:     r.AdminUsername,
		AdminEnrollment:   service.IAMTenantAdminEnrollment(r.AdminEnrollment),
		AdminCSRPEM:       r.AdminCSRPEM,
		InviteExpiryHours: r.InviteExpiryHours,
	})
	if err != nil {
		return nil, err
	}
	return &iamsdk.ProvisionTenantResponse{
		TenantID:            res.TenantID,
		AdminUserID:         strconv.FormatUint(res.AdminUserID, 10),
		AdminUsername:       res.AdminUsername,
		AdminRoleID:         res.AdminRoleID,
		AdminPending:        res.AdminPending,
		AdminCertPEM:        res.AdminCertPEM,
		AdminCertThumbprint: res.AdminCertThumbprint,
		InviteToken:         res.InviteToken,
		InviteExpiresAt:     res.InviteExpiresAt,
		Timestamp:           res.Timestamp,
	}, nil
}

func tenantToSDK(t *iam.Tenant) *iamsdk.Tenant {
	if t == nil {
		return nil
	}
	// As on gRPC, a network is reported with its first CIDR block.
	networks := make(map[string]string, len(t.Settings.NamedNetworks))
	for name, cidrs := range t.Settings.NamedNetworks {
		if len(cidrs) > 0 {
			networks[name] = cidrs[0]
		}
	}
	return &iamsdk.Tenant{
		ID:          t.ID,
		Name:        t.Name,
		DisplayName: t.Settings.DisplayName,
		Settings:    tenantsettings.Format(t.Settings.MaxUsers, t.Settings.RequiresMFA(), networks),
		CreatedAt:   t.Created,
		UpdatedAt:   t.Updated,
	}
}

// =============================================================================
// User handlers (quicbaas.IAM.User/*)
// =============================================================================

func handleIAMUserCreate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	var sdkReq *iamsdk.CreateUserRequest
	if inner := v.FieldByName("Request"); inner.IsValid() && !inner.IsNil() {
		if r, ok := inner.Interface().(*iamsdk.CreateUserRequest); ok {
			sdkReq = r
		}
	}
	if sdkReq == nil {
		if r, ok := req.(*iamsdk.CreateUserRequest); ok {
			sdkReq = r
		}
	}
	if sdkReq == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.User", "Create",
			"*iam.CreateUserRequest", typeNameOf(req))
	}
	// Creating a user with roles assigns them, and metadata becomes the
	// user's ABAC attributes, which feed policy decisions just as roles do:
	// a bound caller needs roles:assign for either, as on REST, gRPC and MCP
	// (go-quicbaas#2068). An unbound context is the host process itself, as
	// for every embedded IAM handler.
	if len(sdkReq.Roles) > 0 || len(sdkReq.Metadata) > 0 {
		// roles:assign is checked in the requested tenant: a tenant-scoped
		// subject naming another tenant is refused here.
		permTenant, err := requireSubjectTenant(ctx, "Create", tenantID)
		if err != nil {
			return nil, err
		}
		permCtx := ctx
		if permTenant != "" {
			permCtx = tenantctx.WithTenant(ctx, permTenant)
		}
		if err := requireSubjectPermission(permCtx, svc, "quicbaas.IAM.User", "Create",
			adminResourceRoles, adminActionAssign); err != nil {
			return nil, err
		}
	}
	opts := iam.CreateUserOptions{
		Email:       sdkReq.Email,
		Username:    sdkReq.Username,
		Name:        sdkReq.DisplayName,
		AuthMethods: sdkReq.AuthMethods,
		Attributes:  metadataToAttributes(sdkReq.Metadata),
		// Roles are validated against the tenant's role store by
		// IdentityStore.CreateUser BEFORE the user record is written
		// (validate-before-create), matching the gRPC/Unix adapter contract.
		Roles: sdkReq.Roles,
		// Enabled is left unset: nil means enabled, so saying so adds nothing.
		Lifecycle: iam.Lifecycle(sdkReq.Lifecycle),
	}
	// A create that names no role is refused before anything is written, as
	// on every transport (#75). The shared field checks run first, so a
	// malformed request is refused for what is malformed about it.
	if err := iam.ValidateCreateUserOptions(tenantID, opts); err != nil {
		return nil, err
	}
	if err := iam.RequireNamedRole(opts.Roles); err != nil {
		return nil, err
	}
	// A service without an invite store leaves invites nil, which
	// CreateInvitedUser refuses for a pending user before writing.
	var invites iam.InviteStore
	if p, ok := svc.(inviteStoreProvider); ok && opts.EffectiveLifecycle() == iam.LifecyclePending {
		if invites, err = p.GetInviteStore(ctx); err != nil {
			return nil, err
		}
	}
	inviteTTL := time.Duration(sdkReq.InviteExpiryHours) * time.Hour
	user, token, invite, err := store.CreateInvitedUser(ctx, tenantID, opts, invites, inviteTTL)
	if err != nil {
		return nil, err
	}
	resp := userToSDK(user)
	if token != "" {
		// In process there is no origin to build an activation link under;
		// the caller has the token and builds its own.
		resp.InviteToken = token
		resp.InviteExpiresAt = &invite.ExpiresAt
	}
	return resp, nil
}

// metadataToAttributes copies the SDK's metadata map into the identity store's
// attribute map. Both are map[string]string now, so this is a copy that cannot
// drop a value it was unable to represent. A nil or empty input yields nil so a
// user created without metadata matches one created without attributes.
func metadataToAttributes(metadata map[string]string) map[string]string {
	if len(metadata) == 0 {
		return nil
	}
	attributes := make(map[string]string, len(metadata))
	for k, v := range metadata {
		attributes[k] = v
	}
	return attributes
}

func handleIAMUserGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	userID, _ := iamRequestField(req, "UserID")
	if userID == "" {
		userID, _ = iamRequestField(req, "ID")
	}
	if tenantID == "" || userID == "" {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.User", "Get",
			"struct with TenantID + UserID/ID fields", typeNameOf(req))
	}
	id, err := parseIAMUserID("quicbaas.IAM.User", "Get", userID)
	if err != nil {
		return nil, err
	}
	u, err := store.GetUser(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	return userToSDK(u), nil
}

func handleIAMUserDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	userID, _ := iamRequestField(req, "UserID")
	if userID == "" {
		userID, _ = iamRequestField(req, "ID")
	}
	id, err := parseIAMUserID("quicbaas.IAM.User", "Delete", userID)
	if err != nil {
		return nil, err
	}
	if err := store.DeleteUser(ctx, tenantID, id); err != nil {
		return nil, err
	}
	// SDK isUserSuccessResponse accepts map[string]bool with success=true
	// or unexported delete response types; return the map shape since the
	// concrete delete struct is unexported.
	return map[string]bool{"success": true}, nil
}

// defaultIAMUserPageSize matches the identity store's default page of users.
const defaultIAMUserPageSize = 100

// maxIAMUserPageSize caps a requested page of users, so the storage layer
// never sees a limit large enough to overflow its offset arithmetic.
const maxIAMUserPageSize = 1000

func handleIAMUserList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	r, ok := iamRequestPayload[iamsdk.ListUsersRequest](req, "Request")
	if !ok {
		r = &iamsdk.ListUsersRequest{}
	}
	pageSize := r.PageSize
	if pageSize <= 0 {
		pageSize = defaultIAMUserPageSize
	}
	if pageSize > maxIAMUserPageSize {
		pageSize = maxIAMUserPageSize
	}
	offset := 0
	if r.PageToken != "" {
		offset, err = strconv.Atoi(r.PageToken)
		if err != nil || offset < 0 {
			return nil, &InvalidPageTokenError{Service: iamUserService, Method: "List", Value: r.PageToken}
		}
	}
	users, err := store.ListUsers(ctx, tenantID, iam.ListOptions{Limit: pageSize, Offset: offset})
	if err != nil {
		return nil, err
	}
	out := &iamsdk.ListUsersResponse{Users: make([]iamsdk.User, 0, len(users))}
	for _, u := range users {
		out.Users = append(out.Users, *userToSDK(u))
	}
	out.Pagination.PageSize = pageSize
	if len(users) == pageSize {
		out.Pagination.NextPageToken = strconv.Itoa(offset + len(users))
		out.Pagination.HasMore = true
	}
	return out, nil
}

func userToSDK(u *iam.User) *iamsdk.User {
	if u == nil {
		return nil
	}
	return &iamsdk.User{
		ID:          strconv.FormatUint(u.ID, 10),
		TenantID:    u.TenantID,
		Email:       u.Email,
		Username:    u.Username,
		DisplayName: u.Name,
		Roles:       u.Roles,
		AuthMethods: u.AuthMethods,
		Lifecycle:   string(u.Lifecycle),
		CreatedAt:   u.Created,
		UpdatedAt:   u.Updated,
	}
}

func handleIAMUserUpdate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	userID, _ := iamRequestField(req, "UserID")
	if userID == "" {
		userID, _ = iamRequestField(req, "ID")
	}
	var sdkReq *iamsdk.UpdateUserRequest
	if r := iamRequestStructPtr(req, "Request"); r != nil {
		if ur, ok := r.(*iamsdk.UpdateUserRequest); ok {
			sdkReq = ur
		}
	}
	opts := iam.UpdateUserOptions{}
	if sdkReq != nil {
		if sdkReq.Email != "" {
			e := sdkReq.Email
			opts.Email = &e
		}
		if sdkReq.Username != "" {
			u := sdkReq.Username
			opts.Username = &u
		}
		if sdkReq.DisplayName != "" {
			n := sdkReq.DisplayName
			opts.Name = &n
		}
		// Presence, not emptiness: an explicitly empty list clears the
		// restriction, which is a different request from not mentioning it.
		if sdkReq.AuthMethods != nil {
			methods := append([]string(nil), *sdkReq.AuthMethods...)
			opts.AuthMethods = &methods
		}
		if sdkReq.Lifecycle != "" {
			state := iam.Lifecycle(sdkReq.Lifecycle)
			opts.Lifecycle = &state
		}
	}
	id, err := parseIAMUserID("quicbaas.IAM.User", "Update", userID)
	if err != nil {
		return nil, err
	}
	u, err := store.UpdateUser(ctx, tenantID, id, opts)
	if err != nil {
		return nil, err
	}
	return userToSDK(u), nil
}

// =============================================================================
// Role handlers (quicbaas.IAM.Role/*)
// =============================================================================

func handleIAMRoleList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	sdkReq, _ := iamRequestStructPtr(req, "Request").(*iamsdk.ListRolesRequest)
	if sdkReq == nil {
		sdkReq, _ = req.(*iamsdk.ListRolesRequest)
	}
	var pageSize int
	var pageToken string
	if sdkReq != nil {
		pageSize, pageToken = sdkReq.PageSize, sdkReq.PageToken
	}
	pg, err := newIAMListPage("quicbaas.IAM.Role", pageSize, pageToken)
	if err != nil {
		return nil, err
	}
	roles, err := store.ListRoles(ctx, tenantID, pg.options())
	if err != nil {
		return nil, err
	}
	roles, pagination := trimIAMListPage(pg, roles)
	out := &iamsdk.ListRolesResponse{Roles: make([]iamsdk.Role, 0, len(roles)), Pagination: pagination}
	for _, r := range roles {
		out.Roles = append(out.Roles, iamsdk.Role{
			ID:                 r.ID,
			Name:               r.Name,
			TenantID:           r.TenantID,
			Description:        r.Description,
			Permissions:        r.Permissions,
			RetiredPermissions: r.RetiredPermissions,
			CreatedAt:          r.Created,
			UpdatedAt:          r.Updated,
		})
	}
	return out, nil
}

func handleIAMRoleCreate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	var sdkReq *iamsdk.CreateRoleRequest
	if r := iamRequestStructPtr(req, "Request"); r != nil {
		if cr, ok := r.(*iamsdk.CreateRoleRequest); ok {
			sdkReq = cr
		}
	}
	if sdkReq == nil {
		if r, ok := req.(*iamsdk.CreateRoleRequest); ok {
			sdkReq = r
		}
	}
	if sdkReq == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Role", "Create",
			"*iam.CreateRoleRequest", typeNameOf(req))
	}
	r, err := store.CreateRole(ctx, tenantID, iam.CreateRoleOptions{
		ID:          sdkReq.ID,
		Name:        sdkReq.Name,
		Description: sdkReq.Description,
		Permissions: sdkReq.Permissions,
	})
	if err != nil {
		return nil, err
	}
	return &iamsdk.Role{
		ID:                 r.ID,
		Name:               r.Name,
		TenantID:           r.TenantID,
		Description:        r.Description,
		Permissions:        r.Permissions,
		RetiredPermissions: r.RetiredPermissions,
		CreatedAt:          r.Created,
		UpdatedAt:          r.Updated,
	}, nil
}

func handleIAMRoleUpdate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	roleID, _ := iamRequestField(req, "RoleID")
	var sdkReq *iamsdk.UpdateRoleRequest
	if r := iamRequestStructPtr(req, "Request"); r != nil {
		if ur, ok := r.(*iamsdk.UpdateRoleRequest); ok {
			sdkReq = ur
		}
	}
	opts := iam.UpdateRoleOptions{}
	if sdkReq != nil {
		if sdkReq.Name != "" {
			n := sdkReq.Name
			opts.Name = &n
		}
		if sdkReq.Description != "" {
			d := sdkReq.Description
			opts.Description = &d
		}
		if len(sdkReq.Permissions) > 0 {
			p := sdkReq.Permissions
			opts.Permissions = &p
		}
	}
	r, err := store.UpdateRole(ctx, tenantID, roleID, opts)
	if err != nil {
		return nil, err
	}
	return &iamsdk.Role{
		ID:                 r.ID,
		Name:               r.Name,
		TenantID:           r.TenantID,
		Description:        r.Description,
		Permissions:        r.Permissions,
		RetiredPermissions: r.RetiredPermissions,
		CreatedAt:          r.Created,
		UpdatedAt:          r.Updated,
	}, nil
}

func handleIAMRoleDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	roleID, _ := iamRequestField(req, "RoleID")
	if err := store.DeleteRole(ctx, tenantID, roleID); err != nil {
		return nil, err
	}
	return nil, nil
}

func handleIAMRoleGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	roleID, _ := iamRequestField(req, "RoleID")
	if roleID == "" {
		roleID, _ = iamRequestField(req, "ID")
	}
	r, err := store.GetRole(ctx, tenantID, roleID)
	if err != nil {
		return nil, err
	}
	return &iamsdk.Role{
		ID:                 r.ID,
		Name:               r.Name,
		TenantID:           r.TenantID,
		Description:        r.Description,
		Permissions:        r.Permissions,
		RetiredPermissions: r.RetiredPermissions,
		CreatedAt:          r.Created,
		UpdatedAt:          r.Updated,
	}, nil
}

// handleIAMRoleReconcile converges the tenant's built-in roles onto the
// definitions the running build carries. It is the only path that can
// re-permission a built-in role: UpdateRole refuses a system role, so a
// tenant seeded by an older build stays on that build's permissions until
// this runs.
func handleIAMRoleReconcile(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	report, err := store.ReconcileBuiltInRoles(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := &iamsdk.ReconcileRolesResponse{
		TenantID: report.TenantID,
		Roles:    make([]iamsdk.RoleReconcileResult, 0, len(report.Roles)),
		Changed:  iam.RoleReconcileChanged(report),
	}
	for _, r := range report.Roles {
		out.Roles = append(out.Roles, iamsdk.RoleReconcileResult{
			RoleID:  r.RoleID,
			Name:    r.Name,
			Created: r.Created,
			Added:   r.Added,
			Removed: r.Removed,
		})
	}
	return out, nil
}

// =============================================================================
// Policy handlers (quicbaas.IAM.Policy/*)
// =============================================================================
//
// The SDK PolicyClient internal request types are unexported, so handlers
// extract TenantID / PolicyName / Request via reflection — same pattern
// the Tenant/User/Role handlers above use. The underlying
// *iam.PolicyEngine is shared with REST/CLI/gRPC; this just gives the
// embedded transport access to the same engine.

type policyEngineProvider interface {
	GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
}

func policyEngineFor(ctx context.Context, svc service.QuicBaaS) (*iam.PolicyEngine, error) {
	p, ok := svc.(policyEngineProvider)
	if !ok {
		return nil, NewServiceNotConfiguredError("IAM.Policy")
	}
	pe, err := p.GetPolicyEngine(ctx)
	if err != nil {
		return nil, err
	}
	if pe == nil {
		return nil, NewServiceNotConfiguredError("IAM.Policy")
	}
	return pe, nil
}

// iamRequestStructPtr extracts a *Type from req's "Request" field when the
// underlying value is a *Type matching the supplied target. Returns nil
// when the field is missing, nil, or of the wrong type. The target lets
// the caller specify the expected concrete pointer-to-struct type via a
// zero-value pointer (e.g. (*iamsdk.ListPoliciesRequest)(nil)).
func iamRequestStructPtr(req interface{}, fieldName string) interface{} {
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	f := v.FieldByName(fieldName)
	if !f.IsValid() {
		return nil
	}
	if f.Kind() == reflect.Ptr && f.IsNil() {
		return nil
	}
	return f.Interface()
}

// iamListPage is one page of an IAM User or Role list: the client's page
// size and the offset its page token names.
type iamListPage struct {
	size   int
	offset int
}

// newIAMListPage reads the client's page size and page token. The token is
// the decimal offset of the page's first item, as the handler hands it back
// in NextPageToken; anything else is refused.
func newIAMListPage(service string, pageSize int, pageToken string) (iamListPage, error) {
	pg := iamListPage{size: pageSize}
	if pageSize < 0 {
		pg.size = 0
	}
	if pageToken != "" {
		offset, err := strconv.Atoi(pageToken)
		if err != nil || offset < 0 {
			return iamListPage{}, &InvalidPageTokenError{Service: service, Method: "List", Value: pageToken}
		}
		pg.offset = offset
	}
	return pg, nil
}

// options asks the store for one item more than the page holds, so the
// handler knows whether a next page exists without returning an empty one.
func (pg iamListPage) options() iam.ListOptions {
	opts := iam.ListOptions{Offset: pg.offset}
	if pg.size > 0 {
		opts.Limit = pg.size + 1
	}
	return opts
}

// trimIAMListPage cuts the store's result to the page and reports whether
// more items follow, with the token that names the next page.
func trimIAMListPage[T any](pg iamListPage, items []T) ([]T, iamsdk.PaginationInfo) {
	info := iamsdk.PaginationInfo{PageSize: pg.size}
	if pg.size > 0 && len(items) > pg.size {
		items = items[:pg.size]
		info.HasMore = true
		info.NextPageToken = strconv.Itoa(pg.offset + pg.size)
	}
	return items, info
}

// sdkPolicyFromInternal converts the internal iam.Policy (apiVersion + spec
// shape) to the SDK Policy DTO. SpecYAML is the complete stored policy, as
// gRPC returns it: variables and subjects are only there, because the SDK
// Rule has no field for them. Rules is a summary of the rules, with their
// when and unless conditions, for callers that render them. A record that failed
// to load is marshalled too, so its stored form stays readable.
func sdkPolicyFromInternal(p *iam.Policy) (iamsdk.Policy, error) {
	specYAML, err := yaml.Marshal(p)
	if err != nil {
		return iamsdk.Policy{}, errors.NewInternal("embedded.quicbaas.IAM.Policy",
			"spec_yaml: "+err.Error())
	}
	out := iamsdk.Policy{
		SpecYAML:    specYAML,
		Name:        p.Metadata.Name,
		TenantID:    p.Metadata.Tenant,
		Description: p.Metadata.Description,
		Priority:    p.Metadata.Priority,
		CreatedAt:   p.Metadata.Created,
		UpdatedAt:   p.Metadata.Updated,
		Labels:      p.Metadata.Labels,
		Rules:       sdkRulesFromInternal(p.Spec.Rules),
		// The engine stores no enabled flag: a policy that loaded is in
		// force, as the other transports report.
		Enabled: p.LoadError == nil,
	}
	if p.LoadError != nil {
		out.LoadError = &iamsdk.PolicyLoadError{
			Reason:      p.LoadError.Reason,
			UnknownKeys: p.LoadError.UnknownKeys,
		}
	}
	return out, nil
}

func handleIAMPolicyList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	pe, err := policyEngineFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	limit := 0
	if r := iamRequestStructPtr(req, "Request"); r != nil {
		if lr, ok := r.(*iamsdk.ListPoliciesRequest); ok && lr != nil {
			limit = lr.Limit
		}
	}
	policies, err := pe.ListPolicies(ctx, tenantID, iam.ListOptions{Limit: limit})
	if err != nil {
		return nil, err
	}
	out := &iamsdk.ListPoliciesResponse{Policies: make([]iamsdk.Policy, 0, len(policies))}
	for _, p := range policies {
		sp, err := sdkPolicyFromInternal(p)
		if err != nil {
			return nil, err
		}
		out.Policies = append(out.Policies, sp)
	}
	return out, nil
}

func handleIAMPolicyGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	pe, err := policyEngineFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	policyName, _ := iamRequestField(req, "PolicyName")
	p, err := pe.GetPolicy(ctx, tenantID, policyName)
	if err != nil {
		return nil, err
	}
	out, err := sdkPolicyFromInternal(p)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func handleIAMPolicyCreate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	pe, err := policyEngineFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	var sdkReq *iamsdk.CreatePolicyRequest
	if r := iamRequestStructPtr(req, "Request"); r != nil {
		if cr, ok := r.(*iamsdk.CreatePolicyRequest); ok {
			sdkReq = cr
		}
	}
	if sdkReq == nil {
		if r, ok := req.(*iamsdk.CreatePolicyRequest); ok {
			sdkReq = r
		}
	}
	if sdkReq == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Policy", "Create",
			"*iam.CreatePolicyRequest", typeNameOf(req))
	}
	// Structured conditions, targets and rule subjects have no
	// translation into the engine's policy. Refuse them: storing the
	// policy without them would grant more than the caller asked for.
	if err := checkNoUntranslatableFields(sdkReq); err != nil {
		return nil, err
	}
	meta := iam.PolicyMetadata{
		Name:        sdkReq.Name,
		Tenant:      tenantID,
		Description: sdkReq.Description,
		Priority:    sdkReq.Priority,
		Labels:      sdkReq.Labels,
	}
	// SpecYAML takes precedence over the individual fields, as on REST
	// and gRPC.
	var policy *iam.Policy
	if len(sdkReq.SpecYAML) > 0 {
		// Parse without the request's name so a full document keeps its
		// own metadata.name; the document may not name another policy.
		docMeta := meta
		docMeta.Name = ""
		policy, err = iam.ParsePolicyYAML(sdkReq.SpecYAML, docMeta)
		if err != nil {
			return nil, err
		}
		if err := iam.CheckPolicyName(policy, sdkReq.Name); err != nil {
			return nil, err
		}
	} else {
		policy = &iam.Policy{
			APIVersion: "v1",
			Kind:       "Policy",
			Metadata:   meta,
			Spec:       iam.PolicySpec{Rules: iamRulesFromSDK(sdkReq.Rules)},
		}
	}
	if err := pe.CreatePolicy(ctx, tenantID, policy); err != nil {
		return nil, err
	}
	out, err := sdkPolicyFromInternal(policy)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// checkNoUntranslatableFields refuses a create request that sets an SDK
// field the engine's policy has no equivalent for: structured conditions
// (policy or rule level), policy targets, or rule-level subjects. The
// engine selects subjects once per policy (spec.subjects), so a per-rule
// subject list cannot be carried over without changing who a rule covers.
func checkNoUntranslatableFields(req *iamsdk.CreatePolicyRequest) error {
	refuse := func(field string) error {
		return &UnsupportedPolicyFieldError{
			Service: "quicbaas.IAM.Policy", Method: "Create", Field: field,
		}
	}
	// The engine's policy has no policy-level effect: stored policies
	// deny by default, so a requested allow would be silently dropped.
	// This matches policyfields.Refuse on gRPC and MCP. Enabled is a plain
	// bool here, so false is indistinguishable from unset and true is the
	// stored state: there is nothing to refuse.
	if req.Effect != iamsdk.EffectDeny {
		return refuse("effect")
	}
	if len(req.Conditions) > 0 {
		return refuse("conditions")
	}
	if len(req.Targets) > 0 {
		return refuse("targets")
	}
	if field := untranslatableRuleField(req.Rules); field != "" {
		return refuse(field)
	}
	return nil
}

// untranslatableRuleField names the first rule field the engine's policy
// cannot store, or returns "" when every rule translates. iamRulesFromSDK
// keeps only a rule's name, effect, priority, action patterns, resource
// patterns and when and unless conditions, so any other field would be
// dropped silently: a dropped Negate would turn "every action except X" into
// "X". A nested condition and one that sets nothing are refused too. REST, gRPC and MCP
// refuse the same fields.
func untranslatableRuleField(rules []iamsdk.Rule) string {
	for i, r := range rules {
		prefix := "rules[" + strconv.Itoa(i) + "]."
		if r.Description != "" {
			return prefix + "description"
		}
		if len(r.Conditions) > 0 {
			return prefix + "conditions"
		}
		if len(r.Subjects) > 0 {
			return prefix + "subjects"
		}
		for j, a := range r.Actions {
			if a.Negate {
				return prefix + "actions[" + strconv.Itoa(j) + "].negate"
			}
		}
		for j, res := range r.Resources {
			at := prefix + "resources[" + strconv.Itoa(j) + "]."
			if res.Negate {
				return at + "negate"
			}
			if res.Type != "" {
				return at + "type"
			}
			if len(res.Attributes) > 0 {
				return at + "attributes"
			}
		}
		if field := untranslatableCondition(prefix+"when", r.When); field != "" {
			return field
		}
		if field := untranslatableCondition(prefix+"unless", r.Unless); field != "" {
			return field
		}
	}
	return ""
}

// untranslatableCondition names the first condition of list the engine cannot
// store, or returns "": one that nests And, Or or Not, which the engine
// refuses too, or one that sets nothing. It never follows a nested condition:
// a caller passes Go values, so one may point back to itself.
func untranslatableCondition(list string, conditions []iamsdk.RuleCondition) string {
	for i, c := range conditions {
		at := list + "[" + strconv.Itoa(i) + "]"
		switch {
		case len(c.And) > 0:
			return at + ".and"
		case len(c.Or) > 0:
			return at + ".or"
		case c.Not != nil:
			return at + ".not"
		case strings.TrimSpace(c.Expression) == "":
			return at
		}
	}
	return ""
}

// sdkRulesFromInternal maps the engine's stored rules to the SDK model, as
// the REST, gRPC and MCP transports read them back: name, effect, priority,
// the action and resource patterns and the when and unless conditions. It
// returns nil for no rules.
func sdkRulesFromInternal(rules []iam.Rule) []iamsdk.Rule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]iamsdk.Rule, 0, len(rules))
	for _, r := range rules {
		rule := iamsdk.Rule{Name: r.Name, Priority: r.Priority, Effect: iamsdk.EffectDeny}
		if r.Effect == iam.EffectAllow {
			rule.Effect = iamsdk.EffectAllow
		}
		for _, a := range r.Actions {
			rule.Actions = append(rule.Actions, iamsdk.ActionMatcher{Pattern: a})
		}
		for _, res := range r.Resources {
			rule.Resources = append(rule.Resources, iamsdk.ResourceMatcher{Pattern: res})
		}
		rule.When = sdkConditionsFromInternal(r.When)
		rule.Unless = sdkConditionsFromInternal(r.Unless)
		out = append(out, rule)
	}
	return out
}

// sdkConditionsFromInternal maps a stored rule's conditions to the SDK model.
func sdkConditionsFromInternal(conditions []iam.Condition) []iamsdk.RuleCondition {
	if len(conditions) == 0 {
		return nil
	}
	out := make([]iamsdk.RuleCondition, 0, len(conditions))
	for _, c := range conditions {
		sdk := iamsdk.RuleCondition{
			Expression: c.Expression,
			And:        sdkConditionsFromInternal(c.And),
			Or:         sdkConditionsFromInternal(c.Or),
		}
		if c.Not != nil {
			sdk.Not = &sdkConditionsFromInternal([]iam.Condition{*c.Not})[0]
		}
		out = append(out, sdk)
	}
	return out
}

// iamConditionsFromSDK copies the expressions of an SDK rule's conditions into
// the engine's. untranslatableRuleField has already refused a nested condition.
func iamConditionsFromSDK(conditions []iamsdk.RuleCondition) []iam.Condition {
	if len(conditions) == 0 {
		return nil
	}
	out := make([]iam.Condition, 0, len(conditions))
	for _, c := range conditions {
		out = append(out, iam.Condition{Expression: c.Expression})
	}
	return out
}

// iamRulesFromSDK maps SDK rules into the engine's rules: the SDK matcher
// objects become the engine's flat pattern slices.
func iamRulesFromSDK(sdkRules []iamsdk.Rule) []iam.Rule {
	rules := make([]iam.Rule, 0, len(sdkRules))
	for _, r := range sdkRules {
		actions := make([]string, 0, len(r.Actions))
		for _, a := range r.Actions {
			actions = append(actions, a.Pattern)
		}
		resources := make([]string, 0, len(r.Resources))
		for _, res := range r.Resources {
			resources = append(resources, res.Pattern)
		}
		// SDK Effect is an int enum (0=Deny, 1=Allow); the engine
		// expects the lowercase string literal. Translate explicitly.
		var effect iam.Effect
		switch r.Effect {
		case iamsdk.EffectAllow:
			effect = iam.EffectAllow
		case iamsdk.EffectDeny:
			effect = iam.EffectDeny
		default:
			effect = iam.EffectAllow
		}
		rules = append(rules, iam.Rule{
			Name:      r.Name,
			Effect:    effect,
			Priority:  r.Priority,
			Actions:   actions,
			Resources: resources,
			When:      iamConditionsFromSDK(r.When),
			Unless:    iamConditionsFromSDK(r.Unless),
		})
	}
	return rules
}

func handleIAMPolicyDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	pe, err := policyEngineFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	policyName, _ := iamRequestField(req, "PolicyName")
	if err := pe.DeletePolicy(ctx, tenantID, policyName); err != nil {
		return nil, err
	}
	return nil, nil
}

// =============================================================================
// App handlers (quicbaas.IAM.App/*)
// =============================================================================
//
// AppManager covers OIDC/OAuth2 client registration. The dashboard's
// /iam/apps page calls List; future passes can add Register/Update/Rotate
// once the WebUI grows the corresponding screens.

type appManagerProvider interface {
	GetAppManager(ctx context.Context) (*iam.AppManager, error)
}

func appManagerFor(ctx context.Context, svc service.QuicBaaS) (*iam.AppManager, error) {
	p, ok := svc.(appManagerProvider)
	if !ok {
		return nil, NewServiceNotConfiguredError("IAM.App")
	}
	mgr, err := p.GetAppManager(ctx)
	if err != nil {
		return nil, err
	}
	if mgr == nil {
		return nil, NewServiceNotConfiguredError("IAM.App")
	}
	return mgr, nil
}

func sdkAppFromInternal(a *iam.Application) iamsdk.Application {
	grants := make([]iamsdk.GrantType, 0, len(a.GrantTypes))
	for _, g := range a.GrantTypes {
		grants = append(grants, iamsdk.ParseGrantType(g))
	}
	return iamsdk.Application{
		ClientID:                a.ClientID,
		TenantID:                a.TenantID,
		Name:                    a.Name,
		RedirectURIs:            a.RedirectURIs,
		ResourcePrefix:          a.ResourcePrefix,
		GrantTypes:              grants,
		ResponseTypes:           a.ResponseTypes,
		Scopes:                  a.Scopes,
		TokenEndpointAuthMethod: iamsdk.ParseTokenEndpointAuthMethod(a.TokenEndpointAuthMethod),
		JWKSURI:                 a.JWKSURI,
		JWKS:                    a.JWKS,
		MTLSCertThumbprint:      a.MTLSCertThumbprint,
		MTLSSubjectDN:           a.MTLSSubjectDN,
		MTLSSANDNS:              a.MTLSSANDNS,
		CreatedAt:               a.Created,
		UpdatedAt:               a.Updated,
	}
}

// grantTypeToString maps the SDK's iota-based GrantType into the
// internal AppManager's string representation.
func grantTypeToString(g iamsdk.GrantType) string {
	switch g {
	case iamsdk.GrantTypeAuthorizationCode:
		return "authorization_code"
	case iamsdk.GrantTypeClientCredentials:
		return "client_credentials"
	case iamsdk.GrantTypeRefreshToken:
		return "refresh_token"
	case iamsdk.GrantTypeDeviceCode:
		return "urn:ietf:params:oauth:grant-type:device_code"
	case iamsdk.GrantTypeImplicit:
		return "implicit"
	case iamsdk.GrantTypePassword:
		return "password"
	default:
		return "authorization_code"
	}
}

// appTenant resolves the tenant an embedded app verb acts in: the tenant the
// call is bound to. A request naming another tenant is refused, and the
// system tenant gets no lift (go-quicbaas#1312).
func appTenant(ctx context.Context, method string, req interface{}) (string, error) {
	requested, _ := iamRequestField(req, "TenantID")
	return tenantctx.Target(ctx, "quicbaas.IAM.App/"+method, requested)
}

func handleIAMAppRegister(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := appManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, err := appTenant(ctx, "Register", req)
	if err != nil {
		return nil, err
	}
	var sdkReq *iamsdk.RegisterAppRequest
	if r := iamRequestStructPtr(req, "App"); r != nil {
		if rr, ok := r.(*iamsdk.RegisterAppRequest); ok {
			sdkReq = rr
		}
	}
	if sdkReq == nil {
		if r, ok := req.(*iamsdk.RegisterAppRequest); ok {
			sdkReq = r
		}
	}
	if sdkReq == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.App", "Register",
			"*iam.RegisterAppRequest", typeNameOf(req))
	}
	grants := make([]string, 0, len(sdkReq.GrantTypes))
	for _, g := range sdkReq.GrantTypes {
		grants = append(grants, grantTypeToString(g))
	}
	a, err := mgr.RegisterApp(ctx, tenantID, iam.RegisterAppOptions{
		Name:                    sdkReq.Name,
		RedirectURIs:            sdkReq.RedirectURIs,
		GrantTypes:              grants,
		ResponseTypes:           sdkReq.ResponseTypes,
		ResourcePrefix:          sdkReq.ResourcePrefix,
		TokenEndpointAuthMethod: sdkReq.TokenEndpointAuthMethod.String(),
		JWKSURI:                 sdkReq.JWKSURI,
		JWKS:                    sdkReq.JWKS,
	})
	if err != nil {
		return nil, err
	}
	out := sdkAppFromInternal(a)
	// The app manager returns the newly issued secret in plaintext on the
	// registered copy only (its stored form is a hash); this is the one
	// response that carries it, so the caller can keep it. sdkAppFromInternal
	// never copies the field, so Get, List and Update never expose the hash.
	out.ClientSecret = a.ClientSecret
	return &out, nil
}

func handleIAMAppList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := appManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, err := appTenant(ctx, "List", req)
	if err != nil {
		return nil, err
	}
	apps, err := mgr.ListApps(ctx, tenantID, iam.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := &iamsdk.ListAppsResponse{
		Applications: make([]iamsdk.Application, 0, len(apps)),
		TotalCount:   len(apps),
	}
	for _, a := range apps {
		out.Applications = append(out.Applications, sdkAppFromInternal(a))
	}
	return out, nil
}

func handleIAMAppGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := appManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, err := appTenant(ctx, "Get", req)
	if err != nil {
		return nil, err
	}
	clientID, _ := iamRequestField(req, "ClientID")
	a, err := mgr.GetAppInTenant(ctx, tenantID, clientID)
	if err != nil {
		return nil, err
	}
	out := sdkAppFromInternal(a)
	return &out, nil
}

func handleIAMAppDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	mgr, err := appManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, err := appTenant(ctx, "Delete", req)
	if err != nil {
		return nil, err
	}
	clientID, _ := iamRequestField(req, "ClientID")
	if err := mgr.DeleteAppInTenant(ctx, tenantID, clientID); err != nil {
		return nil, err
	}
	return nil, nil
}

func handleIAMAppUpdate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	sdkReq, ok := iamRequestStructPtr(req, "App").(*iamsdk.UpdateAppRequest)
	if !ok || sdkReq == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.App", "Update",
			"*iam.updateAppRequest", typeNameOf(req))
	}
	clientID, ok := iamRequestField(req, "ClientID")
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.App", "Update",
			"*iam.updateAppRequest", typeNameOf(req))
	}
	mgr, err := appManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, err := appTenant(ctx, "Update", req)
	if err != nil {
		return nil, err
	}
	opts, err := updateAppOptionsFromSDK(sdkReq)
	if err != nil {
		return nil, err
	}
	a, err := mgr.UpdateAppInTenant(ctx, tenantID, clientID, opts)
	if err != nil {
		return nil, err
	}
	out := sdkAppFromInternal(a)
	return &out, nil
}

// updateAppOptionsFromSDK maps every field of the SDK request to the IAM
// update options through the request's wire form, the same decoding the MCP
// transport applies, so an omitted field stays nil (unchanged) and every set
// field reaches the app manager, which applies it or refuses it.
func updateAppOptionsFromSDK(sdkReq *iamsdk.UpdateAppRequest) (iam.UpdateAppOptions, error) {
	data, err := json.Marshal(sdkReq)
	if err != nil {
		return iam.UpdateAppOptions{}, &AppUpdateDecodeError{Cause: err}
	}
	var req service.UpdateAppRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return iam.UpdateAppOptions{}, &AppUpdateDecodeError{Cause: err}
	}
	return req.Options(), nil
}

func handleIAMAppRotateSecret(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	clientID, ok := iamRequestField(req, "ClientID")
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.App", "RotateSecret",
			"*iam.rotateSecretRequest", typeNameOf(req))
	}
	mgr, err := appManagerFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, err := appTenant(ctx, "RotateSecret", req)
	if err != nil {
		return nil, err
	}
	a, err := mgr.RotateSecretInTenant(ctx, tenantID, clientID)
	if err != nil {
		return nil, err
	}
	return &iamsdk.RotateSecretResponse{
		ClientID:     a.ClientID,
		ClientSecret: a.ClientSecret,
	}, nil
}

// =============================================================================
// WebAuthn credential administration
// =============================================================================

// webAuthnCredentialsProvider is the structural accessor for the shared
// user-scoped WebAuthn credential administration service. It is satisfied by
// the concrete *quicBaaS, matching how the IAM accessors above reach the
// identity store and tenant manager.
type webAuthnCredentialsProvider interface {
	WebAuthnCredentials() service.WebAuthnCredentialService
}

// webAuthnCredentialsFor resolves the credential administration service. The
// embedded transport deliberately does NOT re-derive the user-id-to-email
// translation the verbs need: that lives once in pkg/service so every
// transport addresses the same account for the same request.
func webAuthnCredentialsFor(svc service.QuicBaaS) (service.WebAuthnCredentialService, error) {
	p, ok := svc.(webAuthnCredentialsProvider)
	if !ok {
		return nil, NewServiceNotConfiguredError("IAM.WebAuthn")
	}
	creds := p.WebAuthnCredentials()
	if creds == nil {
		return nil, NewServiceNotConfiguredError("IAM.WebAuthn")
	}
	return creds, nil
}

func handleIAMWebAuthnCredentialsList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	creds, err := webAuthnCredentialsFor(svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	userID, _ := iamRequestField(req, "UserID")
	id, err := parseIAMUserID("quicbaas.IAM.WebAuthn", "ListCredentials", userID)
	if err != nil {
		return nil, err
	}
	list, err := creds.ListCredentials(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	// The SDK client decodes {"credentials": [...], "total": n}; return that
	// shape so the embedded transport and REST agree on the wire contract.
	out := make([]map[string]interface{}, 0, len(list))
	for _, c := range list {
		out = append(out, webAuthnCredentialToMap(c))
	}
	return map[string]interface{}{"credentials": out, "total": len(out)}, nil
}

func handleIAMWebAuthnCredentialDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	creds, err := webAuthnCredentialsFor(svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	userID, _ := iamRequestField(req, "UserID")
	credentialID, _ := iamRequestField(req, "CredentialID")
	id, err := parseIAMUserID("quicbaas.IAM.WebAuthn", "DeleteCredential", userID)
	if err != nil {
		return nil, err
	}
	if err := creds.DeleteCredential(ctx, tenantID, id, credentialID); err != nil {
		return nil, err
	}
	return map[string]bool{"success": true}, nil
}

func handleIAMWebAuthnCredentialsDeleteAll(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	creds, err := webAuthnCredentialsFor(svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	userID, _ := iamRequestField(req, "UserID")
	id, err := parseIAMUserID("quicbaas.IAM.WebAuthn", "DeleteCredentials", userID)
	if err != nil {
		return nil, err
	}
	deleted, err := creds.DeleteCredentials(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"deleted": deleted}, nil
}

// webAuthnCredentialToMap projects a credential summary onto the JSON shape the
// SDK client decodes. The field names are the summary type's own json tags.
func webAuthnCredentialToMap(c iam.WebAuthnCredentialSummary) map[string]interface{} {
	m := map[string]interface{}{
		"id":              c.ID,
		"sign_count":      c.SignCount,
		"backup_eligible": c.BackupEligible,
		"backup_state":    c.BackupState,
		"clone_warning":   c.CloneWarning,
	}
	if c.AAGUID != "" {
		m["aaguid"] = c.AAGUID
	}
	if c.AttestationType != "" {
		m["attestation_type"] = c.AttestationType
	}
	if len(c.Transports) > 0 {
		m["transports"] = c.Transports
	}
	return m
}
