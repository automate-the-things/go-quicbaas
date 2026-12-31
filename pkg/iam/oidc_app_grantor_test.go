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

package iam

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// errRBACUnavailable is the RBAC failure the fail-closed test injects.
var errRBACUnavailable = errors.New("rbac unavailable")

// newGrantorRBAC returns the qrdb RBAC double the grantor tests share: each
// role grants the colon permissions listed here.
func newGrantorRBAC() *fakeRBACClient {
	return &fakeRBACClient{permsByRole: map[string][]string{
		"reader":             {"x:read"},
		"x-admin":            {"x:*"},
		"orchestrator-admin": {"orchestrator:agent_heartbeat"},
	}}
}

// grantorContext binds a verified qrdb identity in tenant-1 holding roles.
func grantorContext(roles ...string) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject:  "alice",
		TenantID: "tenant-1",
		Roles:    roles,
	})
}

// newGrantorTestApp registers a client-credentials app in tenant-1 on an
// AppManager whose grantor gate reads resolver.
func newGrantorTestApp(t *testing.T, resolver PermissionResolver) (*AppManager, AppStorage, *Application) {
	t.Helper()
	storage := NewMemoryStorage()
	var opts []AppManagerOption
	if resolver != nil {
		opts = append(opts, WithGrantorPermissions(resolver))
	}
	mgr := NewAppManager(storage, nil, opts...)
	app, err := mgr.RegisterApp(context.Background(), "tenant-1", RegisterAppOptions{
		Name:       "svc",
		GrantTypes: []string{GrantTypeClientCredentials},
	})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	return mgr, storage, app
}

// assertForbidden fails unless err is coded permission denied.
func assertForbidden(t *testing.T, err error) {
	t.Helper()
	var coded *dberrors.QBError
	if !errors.As(err, &coded) || coded.Code != dberrors.ErrForbidden {
		t.Fatalf("err = %v, want a QBError coded %s", err, dberrors.ErrForbidden)
	}
}

// assertAppUnchanged fails unless the stored app still has the given name
// and scopes.
func assertAppUnchanged(t *testing.T, mgr *AppManager, clientID, name string, scopes []string) {
	t.Helper()
	got, err := mgr.GetAppInTenant(context.Background(), "tenant-1", clientID)
	if err != nil {
		t.Fatalf("GetAppInTenant: %v", err)
	}
	if got.Name != name {
		t.Fatalf("Name = %q, want %q (refused update must not land)", got.Name, name)
	}
	if !slices.Equal(got.Scopes, scopes) {
		t.Fatalf("Scopes = %v, want %v (refused update must not land)", got.Scopes, scopes)
	}
}

func TestUpdateAppGrantorGate_GrantedScopesLand(t *testing.T) {
	t.Parallel()
	rbac := newGrantorRBAC()
	mgr, _, app := newGrantorTestApp(t, &fakePermissionResolver{client: rbac})

	scopes := []string{"x:read", "openid"}
	if _, err := mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes}); err != nil {
		t.Fatalf("UpdateAppInTenant: %v", err)
	}
	assertAppUnchanged(t, mgr, app.ClientID, "svc", scopes)
	if rbac.lastIdentity == nil || rbac.lastIdentity.Subject != "alice" {
		t.Fatalf("RBAC resolved %+v, want the caller alice", rbac.lastIdentity)
	}
}

func TestUpdateAppGrantorGate_UncoveredScopeRefused(t *testing.T) {
	t.Parallel()
	mgr, _, app := newGrantorTestApp(t, &fakePermissionResolver{client: newGrantorRBAC()})

	name := "renamed"
	scopes := []string{"x:read", "y:write"}
	_, err := mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID,
		UpdateAppOptions{Name: &name, Scopes: &scopes})

	var notGrantable *ScopeNotGrantableError
	if !errors.As(err, &notGrantable) {
		t.Fatalf("err = %v, want *ScopeNotGrantableError", err)
	}
	if notGrantable.Scope != "y:write" || notGrantable.ClientID != app.ClientID {
		t.Fatalf("refusal = %+v, want scope y:write on %s", notGrantable, app.ClientID)
	}
	if !errors.Is(err, ErrScopeNotGrantable) {
		t.Fatalf("err = %v, want ErrScopeNotGrantable", err)
	}
	assertForbidden(t, err)
	assertAppUnchanged(t, mgr, app.ClientID, "svc", nil)
}

func TestUpdateAppGrantorGate_WildcardHolderGrants(t *testing.T) {
	t.Parallel()
	mgr, _, app := newGrantorTestApp(t, &fakePermissionResolver{client: newGrantorRBAC()})

	scopes := []string{"x:read", "x:write"}
	if _, err := mgr.UpdateAppInTenant(grantorContext("x-admin"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes}); err != nil {
		t.Fatalf("UpdateAppInTenant: %v", err)
	}
	assertAppUnchanged(t, mgr, app.ClientID, "svc", scopes)
}

func TestUpdateAppGrantorGate_SubjectProjectionGrants(t *testing.T) {
	t.Parallel()
	mgr, _, app := newGrantorTestApp(t, &fakePermissionResolver{client: newGrantorRBAC()})

	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID: "bob", TenantID: "tenant-1", Roles: []string{"reader"}, Authenticated: true,
	})
	scopes := []string{"x:read"}
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes}); err != nil {
		t.Fatalf("UpdateAppInTenant: %v", err)
	}
	assertAppUnchanged(t, mgr, app.ClientID, "svc", scopes)
}

func TestUpdateAppGrantorGate_FailsClosed(t *testing.T) {
	t.Parallel()
	failing := newGrantorRBAC()
	failing.err = errRBACUnavailable
	unauthenticated := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID: "bob", TenantID: "tenant-1", Roles: []string{"reader"},
	})

	tests := map[string]struct {
		resolver PermissionResolver
		ctx      context.Context
	}{
		"no identity":               {resolver: &fakePermissionResolver{client: newGrantorRBAC()}, ctx: context.Background()},
		"unauthenticated subject":   {resolver: &fakePermissionResolver{client: newGrantorRBAC()}, ctx: unauthenticated},
		"no permission resolver":    {resolver: nil, ctx: grantorContext("reader")},
		"nil RBAC client":           {resolver: &fakePermissionResolver{}, ctx: grantorContext("reader")},
		"RBAC error":                {resolver: &fakePermissionResolver{client: failing}, ctx: grantorContext("reader")},
		"identity without the role": {resolver: &fakePermissionResolver{client: newGrantorRBAC()}, ctx: grantorContext()},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, _, app := newGrantorTestApp(t, tc.resolver)
			scopes := []string{"x:read"}
			_, err := mgr.UpdateAppInTenant(tc.ctx, "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes})
			if err == nil {
				t.Fatal("update granting x:read succeeded, want a refusal")
			}
			assertForbidden(t, err)
			assertAppUnchanged(t, mgr, app.ClientID, "svc", nil)
		})
	}
}

func TestUpdateAppGrantorGate_RBACErrorIsKept(t *testing.T) {
	t.Parallel()
	failing := newGrantorRBAC()
	failing.err = errRBACUnavailable
	mgr, _, app := newGrantorTestApp(t, &fakePermissionResolver{client: failing})

	scopes := []string{"x:read"}
	_, err := mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes})
	var unresolved *GrantorUnresolvedError
	if !errors.As(err, &unresolved) {
		t.Fatalf("err = %v, want *GrantorUnresolvedError", err)
	}
	if !errors.Is(err, ErrGrantorUnresolved) || !errors.Is(err, errRBACUnavailable) {
		t.Fatalf("err = %v, want ErrGrantorUnresolved wrapping the RBAC error", err)
	}
}

func TestUpdateAppGrantorGate_UngatedUpdates(t *testing.T) {
	t.Parallel()
	// No resolver and no identity: anything that grants no permission passes.
	mgr, _, app := newGrantorTestApp(t, nil)

	name := "renamed"
	if _, err := mgr.UpdateAppInTenant(context.Background(), "tenant-1", app.ClientID, UpdateAppOptions{Name: &name}); err != nil {
		t.Fatalf("scope-free update: %v", err)
	}
	protocolOnly := []string{"openid", "profile"}
	if _, err := mgr.UpdateAppInTenant(context.Background(), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &protocolOnly}); err != nil {
		t.Fatalf("protocol-scope update: %v", err)
	}
	assertAppUnchanged(t, mgr, app.ClientID, "renamed", protocolOnly)
}

// scopedRotationTarget grants scopes to a new app whose secret is known.
func scopedRotationTarget(t *testing.T, resolver PermissionResolver, scopes []string) (*AppManager, *Application) {
	t.Helper()
	mgr, _, app := newGrantorTestApp(t, resolver)
	if _, err := mgr.GrantScopes(context.Background(), "tenant-1", app.ClientID, scopes); err != nil {
		t.Fatalf("GrantScopes: %v", err)
	}
	return mgr, app
}

// assertRotationRefused fails unless the refused rotation returned no
// application and left the original secret valid.
func assertRotationRefused(t *testing.T, mgr *AppManager, app, rotated *Application, err error) {
	t.Helper()
	assertForbidden(t, err)
	if rotated != nil {
		t.Fatal("a refused rotation returned an application")
	}
	if _, err := mgr.ValidateClient(context.Background(), app.ClientID, app.ClientSecret); err != nil {
		t.Fatalf("the original secret must stay valid after a refused rotation: %v", err)
	}
}

// TestRotateSecretGrantorGate_UncoveredScopeRefused pins that a caller cannot
// take over an application more privileged than itself by rotating its secret.
func TestRotateSecretGrantorGate_UncoveredScopeRefused(t *testing.T) {
	t.Parallel()
	mgr, app := scopedRotationTarget(t, &fakePermissionResolver{client: newGrantorRBAC()}, []string{"x:read", "y:write"})

	rotated, err := mgr.RotateSecretInTenant(grantorContext("reader"), "tenant-1", app.ClientID)
	assertRotationRefused(t, mgr, app, rotated, err)
	var notGrantable *ScopeNotGrantableError
	if !errors.As(err, &notGrantable) || notGrantable.Scope != "y:write" || notGrantable.ClientID != app.ClientID {
		t.Fatalf("err = %v, want *ScopeNotGrantableError for y:write on %s", err, app.ClientID)
	}

	// The unscoped lookup takes the same gate.
	rotated, err = mgr.RotateSecret(grantorContext("reader"), app.ClientID)
	assertRotationRefused(t, mgr, app, rotated, err)
}

func TestRotateSecretGrantorGate_CoveredScopesRotate(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		resolver PermissionResolver
		ctx      context.Context
		scopes   []string
	}{
		"held scope":           {&fakePermissionResolver{client: newGrantorRBAC()}, grantorContext("reader"), []string{"x:read", "openid"}},
		"wildcard holder":      {&fakePermissionResolver{client: newGrantorRBAC()}, grantorContext("x-admin"), []string{"x:read", "x:write"}},
		"protocol scopes only": {nil, context.Background(), []string{"openid", "profile"}},
		"no scopes":            {nil, context.Background(), nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, app := scopedRotationTarget(t, tc.resolver, tc.scopes)
			rotated, err := mgr.RotateSecretInTenant(tc.ctx, "tenant-1", app.ClientID)
			if err != nil {
				t.Fatalf("RotateSecretInTenant: %v", err)
			}
			if _, err := mgr.ValidateClient(context.Background(), app.ClientID, rotated.ClientSecret); err != nil {
				t.Fatalf("the new secret must be valid: %v", err)
			}
			if _, err := mgr.ValidateClient(context.Background(), app.ClientID, app.ClientSecret); err == nil {
				t.Fatal("the old secret must stop working")
			}
			assertAppUnchanged(t, mgr, app.ClientID, "svc", tc.scopes)
		})
	}
}

func TestRotateSecretGrantorGate_FailsClosed(t *testing.T) {
	t.Parallel()
	failing := newGrantorRBAC()
	failing.err = errRBACUnavailable
	tests := map[string]struct {
		resolver PermissionResolver
		ctx      context.Context
	}{
		"no identity":            {&fakePermissionResolver{client: newGrantorRBAC()}, context.Background()},
		"no permission resolver": {nil, grantorContext("reader")},
		"nil RBAC client":        {&fakePermissionResolver{}, grantorContext("reader")},
		"RBAC error":             {&fakePermissionResolver{client: failing}, grantorContext("reader")},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, app := scopedRotationTarget(t, tc.resolver, []string{"x:read"})
			rotated, err := mgr.RotateSecretInTenant(tc.ctx, "tenant-1", app.ClientID)
			assertRotationRefused(t, mgr, app, rotated, err)
			if !errors.Is(err, ErrGrantorUnresolved) {
				t.Fatalf("err = %v, want ErrGrantorUnresolved", err)
			}
		})
	}
}

func TestUpdateAppGrantorGate_RemovalIsGated(t *testing.T) {
	t.Parallel()
	mgr, _, app := newGrantorTestApp(t, &fakePermissionResolver{client: newGrantorRBAC()})
	held := []string{"x:read", "y:write"}
	if _, err := mgr.GrantScopes(context.Background(), "tenant-1", app.ClientID, held); err != nil {
		t.Fatalf("GrantScopes: %v", err)
	}

	// Dropping y:write still submits x:read, which a role-less caller cannot grant.
	kept := []string{"x:read"}
	_, err := mgr.UpdateAppInTenant(grantorContext(), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &kept})
	assertForbidden(t, err)
	assertAppUnchanged(t, mgr, app.ClientID, "svc", held)

	// A caller holding x:read may submit the reduced set.
	if _, err := mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &kept}); err != nil {
		t.Fatalf("UpdateAppInTenant: %v", err)
	}
	assertAppUnchanged(t, mgr, app.ClientID, "svc", kept)
}

// TestUpdateAppGrantorGate_TokenCarriesOnlyGrantedScopes pins the end of the
// chain: a refused update leaves nothing a client-credentials token can carry,
// and a granted update is what the token endpoint then honours.
func TestUpdateAppGrantorGate_TokenCarriesOnlyGrantedScopes(t *testing.T) {
	t.Parallel()
	const tenantID = "automatethethings"
	provider, _, storage := newTenantRoutedOIDCProvider(t, tenantID)
	mgr := NewAppManager(storage, nil, WithGrantorPermissions(&fakePermissionResolver{client: newGrantorRBAC()}))
	app, err := mgr.RegisterApp(context.Background(), tenantID, RegisterAppOptions{
		Name:       "svc",
		GrantTypes: []string{GrantTypeClientCredentials},
	})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	caller := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject: "alice", TenantID: tenantID, Roles: []string{"reader"},
	})
	tokenCtx := tenantctx.WithTenant(context.Background(), TenantFromClientID(app.ClientID))
	token := func(scopes ...string) (*TokenResponse, error) {
		return provider.Token(tokenCtx, &TokenRequest{
			GrantType:    GrantTypeClientCredentials,
			ClientID:     app.ClientID,
			ClientSecret: app.ClientSecret,
			Scope:        scopes,
		})
	}

	refused := []string{"x:read", "y:write"}
	if _, err := mgr.UpdateAppInTenant(caller, tenantID, app.ClientID, UpdateAppOptions{Scopes: &refused}); err == nil {
		t.Fatal("update granting y:write succeeded, want a refusal")
	}
	var oauthErr *OAuthError
	if _, err := token("y:write"); !errors.As(err, &oauthErr) || oauthErr.ErrorCode != ErrOAuthInvalidScope {
		t.Fatalf("token for y:write after the refused update: err = %v, want invalid_scope", err)
	}
	resp, err := token()
	if err != nil {
		t.Fatalf("token with no requested scope: %v", err)
	}
	if strings.Contains(resp.Scope, "y:write") {
		t.Fatalf("token scope = %q, carries the refused y:write", resp.Scope)
	}

	granted := []string{"x:read"}
	if _, err := mgr.UpdateAppInTenant(caller, tenantID, app.ClientID, UpdateAppOptions{Scopes: &granted}); err != nil {
		t.Fatalf("granted update: %v", err)
	}
	resp, err = token("x:read")
	if err != nil {
		t.Fatalf("token for the granted x:read: %v", err)
	}
	if !slices.Contains(strings.Fields(resp.Scope), "x:read") {
		t.Fatalf("token scope = %q, want x:read", resp.Scope)
	}
}

// errUserLookup is the user lookup failure the bearer tests inject.
var errUserLookup = errors.New("user lookup unavailable")

// fakeGrantorUsers is a map-backed GrantorUserLookup. A key present with a
// nil user returns (nil, nil); err, when set, is returned for every lookup.
type fakeGrantorUsers struct {
	users map[uint64]*User
	err   error
}

func (f *fakeGrantorUsers) GetUser(_ context.Context, tenantID string, userID uint64) (*User, error) {
	if f.err != nil {
		return nil, f.err
	}
	user, ok := f.users[userID]
	if !ok {
		return nil, ErrUserNotFound
	}
	if user != nil && user.TenantID != tenantID {
		return nil, ErrUserNotFound
	}
	return user, nil
}

// bearerGrantorContext binds a bearer-token identity in tenant-1 for userID:
// no Roles, as the REST and gRPC bearer paths bind it, and the token's own
// ScopePermissions.
func bearerGrantorContext(userID uint64, scopePermissions ...string) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject:          "42",
		TenantID:         "tenant-1",
		ScopePermissions: scopePermissions,
	}, userID))
}

// newBearerGrantorTestApp registers a client-credentials app in tenant-1 on
// an AppManager whose grantor gate reads newGrantorRBAC and, when users is
// not nil, looks bearer callers up through users.
func newBearerGrantorTestApp(t *testing.T, users GrantorUserLookup) (*AppManager, *Application) {
	t.Helper()
	opts := []AppManagerOption{WithGrantorPermissions(&fakePermissionResolver{client: newGrantorRBAC()})}
	if users != nil {
		opts = append(opts, WithGrantorUsers(users))
	}
	mgr := NewAppManager(NewMemoryStorage(), nil, opts...)
	app, err := mgr.RegisterApp(context.Background(), "tenant-1", RegisterAppOptions{
		Name:       "svc",
		GrantTypes: []string{GrantTypeClientCredentials},
	})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	return mgr, app
}

func TestUpdateAppGrantorGate_BearerHoldsStoredRole(t *testing.T) {
	t.Parallel()
	tests := map[string]*User{
		"user roles": {ID: 42, TenantID: "tenant-1", Roles: []string{"reader"}},
		"same-tenant role binding": {ID: 42, TenantID: "tenant-1", RoleBindings: []qrdbsdk.RoleBinding{
			{RoleID: "reader", TenantID: "tenant-1"},
		}},
	}
	for name, user := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, app := newBearerGrantorTestApp(t, &fakeGrantorUsers{users: map[uint64]*User{42: user}})
			scopes := []string{"x:read"}
			if _, err := mgr.UpdateAppInTenant(bearerGrantorContext(42, "x:read"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes}); err != nil {
				t.Fatalf("UpdateAppInTenant: %v", err)
			}
			assertAppUnchanged(t, mgr, app.ClientID, "svc", scopes)
		})
	}
}

func TestUpdateAppGrantorGate_BearerRevokedRoleRefused(t *testing.T) {
	t.Parallel()
	users := &fakeGrantorUsers{users: map[uint64]*User{42: {ID: 42, TenantID: "tenant-1"}}}
	mgr, app := newBearerGrantorTestApp(t, users)

	scopes := []string{"x:read"}
	_, err := mgr.UpdateAppInTenant(bearerGrantorContext(42, "x:read"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes})
	var notGrantable *ScopeNotGrantableError
	if !errors.As(err, &notGrantable) || notGrantable.Scope != "x:read" {
		t.Fatalf("err = %v, want *ScopeNotGrantableError for x:read", err)
	}
	assertForbidden(t, err)
	assertAppUnchanged(t, mgr, app.ClientID, "svc", nil)
}

func TestUpdateAppGrantorGate_BearerNarrowTokenRefused(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		role      string
		tokenPerm []string
		scopes    []string
		refused   string
	}{
		"token lists another scope": {role: "reader", tokenPerm: []string{"y:write"}, scopes: []string{"x:read"}, refused: "x:read"},
		"token lists no scope":      {role: "reader", tokenPerm: nil, scopes: []string{"x:read"}, refused: "x:read"},
		"token carries one of two":  {role: "x-admin", tokenPerm: []string{"x:read"}, scopes: []string{"x:read", "x:write"}, refused: "x:write"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			users := &fakeGrantorUsers{users: map[uint64]*User{42: {ID: 42, TenantID: "tenant-1", Roles: []string{tc.role}}}}
			mgr, app := newBearerGrantorTestApp(t, users)
			scopes := tc.scopes
			_, err := mgr.UpdateAppInTenant(bearerGrantorContext(42, tc.tokenPerm...), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes})
			var notGrantable *ScopeNotGrantableError
			if !errors.As(err, &notGrantable) || notGrantable.Scope != tc.refused {
				t.Fatalf("err = %v, want *ScopeNotGrantableError for %s", err, tc.refused)
			}
			assertForbidden(t, err)
			assertAppUnchanged(t, mgr, app.ClientID, "svc", nil)
		})
	}
}

func TestUpdateAppGrantorGate_BearerUnresolvedUserRefused(t *testing.T) {
	t.Parallel()
	reader := &User{ID: 42, TenantID: "tenant-1", Roles: []string{"reader"}}
	tests := map[string]struct {
		users     GrantorUserLookup
		userID    uint64
		wantCause error
	}{
		"unknown user":    {users: &fakeGrantorUsers{users: map[uint64]*User{7: reader}}, userID: 42, wantCause: ErrUserNotFound},
		"lookup error":    {users: &fakeGrantorUsers{err: errUserLookup}, userID: 42, wantCause: errUserLookup},
		"nil user":        {users: &fakeGrantorUsers{users: map[uint64]*User{42: nil}}, userID: 42},
		"user ID 0":       {users: &fakeGrantorUsers{users: map[uint64]*User{0: reader, 42: reader}}, userID: 0},
		"no lookup wired": {users: nil, userID: 42},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, app := newBearerGrantorTestApp(t, tc.users)
			scopes := []string{"x:read"}
			_, err := mgr.UpdateAppInTenant(bearerGrantorContext(tc.userID, "x:read"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes})
			var unresolved *GrantorUnresolvedError
			if !errors.As(err, &unresolved) {
				t.Fatalf("err = %v, want *GrantorUnresolvedError", err)
			}
			if tc.wantCause != nil && !errors.Is(err, tc.wantCause) {
				t.Fatalf("err = %v, want it to wrap %v", err, tc.wantCause)
			}
			assertForbidden(t, err)
			assertAppUnchanged(t, mgr, app.ClientID, "svc", nil)
		})
	}
}
