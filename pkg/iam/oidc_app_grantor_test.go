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
	"fmt"
	"slices"
	"strings"
	"sync"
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

// policyAuthorizer is a qrdb authorizer double that allows every permission
// but those in denied, whose error it returns, and records what it was asked.
type policyAuthorizer struct {
	denied map[string]error

	mu         sync.Mutex
	asked      []string
	tenants    []string
	identities []*qrdbsdk.Identity
}

func (a *policyAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	name := resource + ":" + action
	a.asked = append(a.asked, name)
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.tenants = append(a.tenants, tenant)
	a.identities = append(a.identities, identity)
	return a.denied[name]
}

// withAuthorizer sets a as the authorizer the grantor gate asks.
func withAuthorizer(a qrdbsdk.Authorizer) AppManagerOption {
	return WithGrantorAuthorizer(func() qrdbsdk.Authorizer { return a })
}

// withDenyRules sets rules as the live deny rules; nil is a set that was never
// published.
func withDenyRules(rules *DenyRuleSet) AppManagerOption {
	return WithGrantorDenyRules(func() *DenyRuleSet { return rules })
}

// newGrantorTestApp registers a client-credentials app in tenant-1 on an
// AppManager whose grantor gate reads resolver and asks an authorizer that
// allows. extra options apply last, so they can replace that authorizer.
func newGrantorTestApp(t *testing.T, resolver PermissionResolver, extra ...AppManagerOption) (*AppManager, AppStorage, *Application) {
	t.Helper()
	storage := NewMemoryStorage()
	opts := []AppManagerOption{withAuthorizer(&policyAuthorizer{}), withDenyRules(NewDenyRuleSet(nil))}
	if resolver != nil {
		opts = append(opts, WithGrantorPermissions(resolver))
	}
	mgr := NewAppManager(storage, nil, append(opts, extra...)...)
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
func scopedRotationTarget(t *testing.T, resolver PermissionResolver, scopes []string, extra ...AppManagerOption) (*AppManager, *Application) {
	t.Helper()
	mgr, _, app := newGrantorTestApp(t, resolver, extra...)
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

// TestAppGrantorGate_BlanksAroundScopes: token issuance trims a stored scope
// and drops an empty one, so the gate decides on the same names. Blanks
// neither refuse a caller that holds the scope nor get past a policy that
// denies it, and the stored scopes stay as they are.
func TestAppGrantorGate_BlanksAroundScopes(t *testing.T) {
	t.Parallel()
	stored := []string{" x:read\t", "", "  ", " openid "}
	resolver := func() PermissionResolver { return &fakePermissionResolver{client: newGrantorRBAC()} }

	t.Run("holder rotates and updates", func(t *testing.T) {
		t.Parallel()
		asked := &policyAuthorizer{}
		mgr, app := scopedRotationTarget(t, resolver(), stored, withAuthorizer(asked))
		if _, err := mgr.RotateSecretInTenant(grantorContext("reader"), "tenant-1", app.ClientID); err != nil {
			t.Fatalf("RotateSecretInTenant: %v", err)
		}
		if _, err := mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &stored}); err != nil {
			t.Fatalf("UpdateAppInTenant: %v", err)
		}
		if want := []string{"x:read", "x:read"}; !slices.Equal(asked.asked, want) {
			t.Fatalf("authorizer asked %q, want %q", asked.asked, want)
		}
		assertAppUnchanged(t, mgr, app.ClientID, "svc", stored)
	})
	t.Run("protocol and empty scopes confer nothing", func(t *testing.T) {
		t.Parallel()
		mgr, app := scopedRotationTarget(t, nil, stored[1:])
		if _, err := mgr.RotateSecretInTenant(context.Background(), "tenant-1", app.ClientID); err != nil {
			t.Fatalf("RotateSecretInTenant: %v", err)
		}
	})
	t.Run("caller without the scope is refused", func(t *testing.T) {
		t.Parallel()
		mgr, app := scopedRotationTarget(t, resolver(), stored)
		rotated, err := mgr.RotateSecretInTenant(grantorContext("orchestrator-admin"), "tenant-1", app.ClientID)
		assertRotationRefused(t, mgr, app, rotated, err)
	})
	t.Run("policy denies the scope", func(t *testing.T) {
		t.Parallel()
		denied := &policyAuthorizer{denied: map[string]error{"x:read": &qrdbsdk.ABACPolicyDeniedError{}}}
		mgr, app := scopedRotationTarget(t, resolver(), stored, withAuthorizer(denied))
		rotated, err := mgr.RotateSecretInTenant(grantorContext("x-admin"), "tenant-1", app.ClientID)
		assertRotationRefused(t, mgr, app, rotated, err)
	})
	t.Run("service application and its token", func(t *testing.T) {
		t.Parallel()
		f := newServiceRotation(t, stored, GrantTypeClientCredentials)
		for _, carried := range []string{"x:read", " x:read "} {
			ctx := serviceTokenContext("tenant-1", f.service.ClientID, carried)
			if _, err := f.mgr.RotateSecretInTenant(ctx, "tenant-1", f.target.ClientID); err != nil {
				t.Fatalf("RotateSecretInTenant with token scope %q: %v", carried, err)
			}
		}
	})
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
	mgr := NewAppManager(storage, nil,
		WithGrantorPermissions(&fakePermissionResolver{client: newGrantorRBAC()}),
		withAuthorizer(&policyAuthorizer{}))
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
	opts := []AppManagerOption{
		WithGrantorPermissions(&fakePermissionResolver{client: newGrantorRBAC()}),
		withAuthorizer(&policyAuthorizer{}),
	}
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

// errAuthorizerDown is the authorizer outage the gate tests inject.
var errAuthorizerDown = errors.New("authorizer unavailable")

// TestAppGrantorGate_AuthorizerDecides pins that the gate asks the authorizer
// after the permission lists cover every scope, for a rotation and for an
// update alike: a role or policy denial, an outage and a missing authorizer
// each refuse the request, and the application keeps its secret and scopes.
func TestAppGrantorGate_AuthorizerDecides(t *testing.T) {
	t.Parallel()
	denying := func(permission string, err error) AppManagerOption {
		return withAuthorizer(&policyAuthorizer{denied: map[string]error{permission: err}})
	}
	tests := map[string]struct {
		authorizer AppManagerOption
		role       string
		scopes     []string
		// refused is the scope a denial names; empty means unresolved.
		refused string
		reason  string
		cause   error
	}{
		"role denial": {
			authorizer: denying("x:read", &qrdbsdk.PermissionDeniedError{}),
			role:       "reader", scopes: []string{"x:read", "openid"}, refused: "x:read",
		},
		"policy denial": {
			authorizer: denying("x:read", &qrdbsdk.ABACPolicyDeniedError{}),
			role:       "reader", scopes: []string{"x:read"}, refused: "x:read",
		},
		"wrapped policy denial of the second scope": {
			authorizer: denying("x:write", fmt.Errorf("node: %w", &qrdbsdk.ABACPolicyDeniedError{})),
			role:       "x-admin", scopes: []string{"x:read", "x:write"}, refused: "x:write",
		},
		"wildcard scope with one denied member": {
			authorizer: denying("kv:delete", &qrdbsdk.ABACPolicyDeniedError{}),
			role:       "kv-admin", scopes: []string{"kv:*"}, refused: "kv:*",
		},
		"wildcard scope no registered permission matches": {
			authorizer: denying("x:*", &qrdbsdk.PermissionDeniedError{}),
			role:       "x-admin", scopes: []string{"x:*"}, refused: "x:*",
		},
		"outage": {
			authorizer: denying("x:read", errAuthorizerDown),
			role:       "reader", scopes: []string{"x:read"}, reason: "authorization failed", cause: errAuthorizerDown,
		},
		"no resolver": {
			authorizer: WithGrantorAuthorizer(nil),
			role:       "reader", scopes: []string{"x:read"}, reason: "no authorizer",
		},
		"nil authorizer": {
			authorizer: withAuthorizer(nil),
			role:       "reader", scopes: []string{"x:read"}, reason: "no authorizer",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rbac := newGrantorRBAC()
			rbac.permsByRole["kv-admin"] = []string{"kv:*"}
			mgr, app := scopedRotationTarget(t, &fakePermissionResolver{client: rbac}, tc.scopes, tc.authorizer)
			ctx := grantorContext(tc.role)
			assertRefusal := func(err error) {
				t.Helper()
				assertForbidden(t, err)
				if tc.refused != "" {
					var notGrantable *ScopeNotGrantableError
					if !errors.As(err, &notGrantable) || notGrantable.Scope != tc.refused || notGrantable.ClientID != app.ClientID {
						t.Fatalf("err = %v, want *ScopeNotGrantableError for %s on %s", err, tc.refused, app.ClientID)
					}
					return
				}
				var unresolved *GrantorUnresolvedError
				if !errors.As(err, &unresolved) || unresolved.Reason != tc.reason {
					t.Fatalf("err = %v, want *GrantorUnresolvedError with reason %q", err, tc.reason)
				}
				if tc.cause != nil && !errors.Is(err, tc.cause) {
					t.Fatalf("err = %v, want it to wrap %v", err, tc.cause)
				}
			}

			rotated, err := mgr.RotateSecretInTenant(ctx, "tenant-1", app.ClientID)
			assertRotationRefused(t, mgr, app, rotated, err)
			assertRefusal(err)

			renamed := "renamed"
			_, err = mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{Name: &renamed, Scopes: &tc.scopes})
			assertRefusal(err)
			assertAppUnchanged(t, mgr, app.ClientID, "svc", tc.scopes)
		})
	}
}

// TestAppGrantorGate_AuthorizerRequest pins what the gate asks: each scope,
// a wildcard as its registered members, in the application's tenant, with the
// identity the transport bound and not the one carrying the stored roles.
func TestAppGrantorGate_AuthorizerRequest(t *testing.T) {
	t.Parallel()
	newResolver := func() PermissionResolver {
		rbac := newGrantorRBAC()
		rbac.permsByRole["kv-admin"] = []string{"kv:*"}
		return &fakePermissionResolver{client: rbac}
	}

	t.Run("wildcard members", func(t *testing.T) {
		t.Parallel()
		authorizer := &policyAuthorizer{}
		mgr, app := scopedRotationTarget(t, newResolver(), []string{"kv:*", "openid"}, withAuthorizer(authorizer))
		if _, err := mgr.RotateSecretInTenant(grantorContext("kv-admin"), "tenant-1", app.ClientID); err != nil {
			t.Fatalf("RotateSecretInTenant: %v", err)
		}
		if want := expandPermissionGrant("kv:*", qrdbsdk.AllPermissions()); len(want) < 2 || !slices.Equal(authorizer.asked, want) {
			t.Fatalf("asked %v, want the registered members %v", authorizer.asked, want)
		}
		for _, tenant := range authorizer.tenants {
			if tenant != "tenant-1" {
				t.Fatalf("asked in tenant %q, want tenant-1", tenant)
			}
		}
	})

	t.Run("bearer identity as presented", func(t *testing.T) {
		t.Parallel()
		authorizer := &policyAuthorizer{}
		users := &fakeGrantorUsers{users: map[uint64]*User{42: {ID: 42, TenantID: "tenant-1", Roles: []string{"reader"}}}}
		mgr, app := scopedRotationTarget(t, newResolver(), []string{"x:read"}, withAuthorizer(authorizer), WithGrantorUsers(users))
		ctx := bearerGrantorContext(42, "x:read")
		if _, err := mgr.RotateSecretInTenant(ctx, "tenant-1", app.ClientID); err != nil {
			t.Fatalf("RotateSecretInTenant: %v", err)
		}
		if len(authorizer.identities) != 1 {
			t.Fatalf("asked %d times, want once", len(authorizer.identities))
		}
		got := authorizer.identities[0]
		if len(got.Roles) != 0 || !slices.Equal(got.ScopePermissions, []string{"x:read"}) || !auth.IsTokenSubject(got) {
			t.Fatalf("asked with %+v, want the token identity as presented", got)
		}
	})

	t.Run("projected subject", func(t *testing.T) {
		t.Parallel()
		authorizer := &policyAuthorizer{}
		mgr, app := scopedRotationTarget(t, newResolver(), []string{"x:read"}, withAuthorizer(authorizer))
		ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
			ID: "bob", TenantID: "tenant-1", Roles: []string{"reader"}, Authenticated: true,
		})
		if _, err := mgr.RotateSecretInTenant(ctx, "tenant-1", app.ClientID); err != nil {
			t.Fatalf("RotateSecretInTenant: %v", err)
		}
		if len(authorizer.identities) != 1 || authorizer.identities[0].Subject != "bob" || !slices.Equal(authorizer.identities[0].Roles, []string{"reader"}) {
			t.Fatalf("asked with %+v, want bob with the reader role", authorizer.identities)
		}
	})

	t.Run("no permission scope asks nothing", func(t *testing.T) {
		t.Parallel()
		authorizer := &policyAuthorizer{}
		mgr, app := scopedRotationTarget(t, nil, []string{"openid"}, withAuthorizer(authorizer))
		if _, err := mgr.RotateSecretInTenant(context.Background(), "tenant-1", app.ClientID); err != nil {
			t.Fatalf("RotateSecretInTenant: %v", err)
		}
		if len(authorizer.asked) != 0 {
			t.Fatalf("asked %v, want nothing", authorizer.asked)
		}
	})
}

// failingAppStorage fails every tenant-scoped read of one client ID.
type failingAppStorage struct {
	AppStorage
	clientID string
}

// errAppStore is the application store outage failingAppStorage returns.
var errAppStore = errors.New("application store unavailable")

func (s *failingAppStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	if clientID == s.clientID {
		return nil, errAppStore
	}
	return s.AppStorage.GetAppByTenant(ctx, tenantID, clientID)
}

// serviceRotation is a target application that holds x:read, and a service
// application whose client_credentials token calls the gate.
type serviceRotation struct {
	storage AppStorage
	mgr     *AppManager
	target  *Application
	service *Application
}

func newServiceRotation(t *testing.T, serviceScopes []string, grantTypes ...string) *serviceRotation {
	t.Helper()
	// No permission resolver: a service holds no roles, so none is asked.
	mgr, storage, target := newGrantorTestApp(t, nil)
	service, err := mgr.RegisterApp(context.Background(), "tenant-1", RegisterAppOptions{
		Name: "caller", GrantTypes: grantTypes, RedirectURIs: []string{"https://caller.example/callback"},
	})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	for clientID, scopes := range map[string][]string{target.ClientID: {"x:read"}, service.ClientID: serviceScopes} {
		if _, err := mgr.GrantScopes(context.Background(), "tenant-1", clientID, scopes); err != nil {
			t.Fatalf("GrantScopes: %v", err)
		}
	}
	return &serviceRotation{storage: storage, mgr: mgr, target: target, service: service}
}

// serviceTokenContext binds a token with no user ID, as a client_credentials
// token is bound: its subject is the client ID.
func serviceTokenContext(tenantID, clientID string, scopePermissions ...string) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject: clientID, TenantID: tenantID, ScopePermissions: scopePermissions,
	}, 0))
}

func TestAppGrantorGate_ServiceTokenRotates(t *testing.T) {
	t.Parallel()
	for name, held := range map[string][]string{"exact scope": {"x:read"}, "wildcard scope": {"x:*"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newServiceRotation(t, held, GrantTypeClientCredentials)
			ctx := serviceTokenContext("tenant-1", f.service.ClientID, held...)
			rotated, err := f.mgr.RotateSecretInTenant(ctx, "tenant-1", f.target.ClientID)
			if err != nil {
				t.Fatalf("RotateSecretInTenant: %v", err)
			}
			if _, err := f.mgr.ValidateClient(context.Background(), f.target.ClientID, rotated.ClientSecret); err != nil {
				t.Fatalf("the new secret must be valid: %v", err)
			}
		})
	}
}

// TestAppGrantorGate_ServiceTokenRefused pins the bounds of a service token:
// its own application's current scopes, its own scopes, and a subject that
// names a client_credentials application of the token's tenant.
func TestAppGrantorGate_ServiceTokenRefused(t *testing.T) {
	t.Parallel()
	token := func(f *serviceRotation) context.Context {
		return serviceTokenContext("tenant-1", f.service.ClientID, "x:read")
	}
	tests := map[string]struct {
		grantType string
		// arrange changes the fixture after the token was issued.
		arrange func(t *testing.T, f *serviceRotation)
		ctx     func(f *serviceRotation) context.Context
		// reason is the unresolved reason; empty means x:read is refused.
		reason string
		cause  error
	}{
		"scope missing in the token": {
			ctx: func(f *serviceRotation) context.Context {
				return serviceTokenContext("tenant-1", f.service.ClientID, "y:write")
			},
		},
		"scope since taken from the service": {
			arrange: func(t *testing.T, f *serviceRotation) {
				t.Helper()
				stored, err := f.storage.GetAppByTenant(context.Background(), "tenant-1", f.service.ClientID)
				if err != nil {
					t.Fatalf("GetAppByTenant: %v", err)
				}
				stored.Scopes = []string{"openid"}
				if err := f.storage.UpdateApp(context.Background(), stored); err != nil {
					t.Fatalf("UpdateApp: %v", err)
				}
			},
			ctx: token,
		},
		"policy denies the service": {
			arrange: func(_ *testing.T, f *serviceRotation) {
				withAuthorizer(&policyAuthorizer{denied: map[string]error{"x:read": &qrdbsdk.ABACPolicyDeniedError{}}})(f.mgr)
			},
			ctx: token,
		},
		"unknown subject": {
			ctx: func(*serviceRotation) context.Context {
				return serviceTokenContext("tenant-1", "no-such-client", "x:read")
			},
			reason: "no service application",
		},
		"application without client_credentials": {
			grantType: GrantTypeAuthorizationCode, ctx: token, reason: "no service application",
		},
		"same client ID in another tenant": {
			ctx: func(f *serviceRotation) context.Context {
				return serviceTokenContext("tenant-2", f.service.ClientID, "x:read")
			},
			reason: "no service application",
		},
		"lookup error": {
			arrange: func(_ *testing.T, f *serviceRotation) {
				f.mgr.storage = &failingAppStorage{AppStorage: f.storage, clientID: f.service.ClientID}
			},
			ctx: token, reason: "service application lookup failed", cause: errAppStore,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			grantType := tc.grantType
			if grantType == "" {
				grantType = GrantTypeClientCredentials
			}
			f := newServiceRotation(t, []string{"x:read"}, grantType)
			if tc.arrange != nil {
				tc.arrange(t, f)
			}
			rotated, err := f.mgr.RotateSecretInTenant(tc.ctx(f), "tenant-1", f.target.ClientID)
			assertRotationRefused(t, f.mgr, f.target, rotated, err)
			if tc.reason == "" {
				var notGrantable *ScopeNotGrantableError
				if !errors.As(err, &notGrantable) || notGrantable.Scope != "x:read" || notGrantable.ClientID != f.target.ClientID {
					t.Fatalf("err = %v, want *ScopeNotGrantableError for x:read on %s", err, f.target.ClientID)
				}
				return
			}
			var unresolved *GrantorUnresolvedError
			if !errors.As(err, &unresolved) || unresolved.Reason != tc.reason {
				t.Fatalf("err = %v, want *GrantorUnresolvedError with reason %q", err, tc.reason)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatalf("err = %v, want it to wrap %v", err, tc.cause)
			}
		})
	}
}

// TestRotateSecretEmbedded_NeedsIdentityAndTenantOnly pins the in-process
// rotation: any identity rotates a scoped application of the named tenant, and
// no identity, no tenant or another tenant is refused.
func TestRotateSecretEmbedded_NeedsIdentityAndTenantOnly(t *testing.T) {
	t.Parallel()
	refused := map[string]struct {
		ctx      context.Context
		tenantID string
		scopes   []string
		code     dberrors.ErrorCode
	}{
		"no identity":             {context.Background(), "tenant-1", []string{"x:read"}, dberrors.ErrForbidden},
		"no identity, no scopes":  {context.Background(), "tenant-1", nil, dberrors.ErrForbidden},
		"no tenant":               {grantorContext(), "", []string{"x:read"}, dberrors.ErrInvalidInput},
		"application of tenant-1": {grantorContext(), "tenant-2", []string{"x:read"}, dberrors.ErrNotFound},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, app := scopedRotationTarget(t, nil, tc.scopes, WithGrantorAuthorizer(nil))
			rotated, err := mgr.RotateSecretEmbedded(tc.ctx, tc.tenantID, app.ClientID)
			var coded *dberrors.QBError
			if !errors.As(err, &coded) || coded.Code != tc.code || rotated != nil {
				t.Fatalf("rotated = %v, err = %v, want a refusal coded %s", rotated != nil, err, tc.code)
			}
			if _, err := mgr.ValidateClient(context.Background(), app.ClientID, app.ClientSecret); err != nil {
				t.Fatalf("the original secret must stay valid: %v", err)
			}
		})
	}
	t.Run("identity without permissions", func(t *testing.T) {
		t.Parallel()
		mgr, app := scopedRotationTarget(t, nil, []string{"x:read"}, WithGrantorAuthorizer(nil))
		rotated, err := mgr.RotateSecretEmbedded(grantorContext(), "tenant-1", app.ClientID)
		if err != nil {
			t.Fatalf("RotateSecretEmbedded: %v", err)
		}
		if _, err := mgr.ValidateClient(context.Background(), app.ClientID, rotated.ClientSecret); err != nil {
			t.Fatalf("the new secret must be valid: %v", err)
		}
	})
}

// TestUpdateAppEmbedded_NeedsIdentityAndTenantOnly builds the manager without
// resolver and authorizer: an identity of the tenant updates scopes, while no
// identity, no tenant or another tenant is refused, whatever is submitted.
func TestUpdateAppEmbedded_NeedsIdentityAndTenantOnly(t *testing.T) {
	t.Parallel()
	name, scopes, badURI := "renamed", []string{"x:write"}, []string{"not a uri"}
	both := UpdateAppOptions{Name: &name, Scopes: &scopes}
	refused := map[string]struct {
		ctx      context.Context
		tenantID string
		opts     UpdateAppOptions
		code     dberrors.ErrorCode
	}{
		"no identity":             {context.Background(), "tenant-1", both, dberrors.ErrForbidden},
		"no identity, no scopes":  {context.Background(), "tenant-1", UpdateAppOptions{Name: &name}, dberrors.ErrForbidden},
		"no tenant":               {grantorContext(), "", both, dberrors.ErrInvalidInput},
		"application of tenant-1": {grantorContext(), "tenant-2", both, dberrors.ErrNotFound},
	}
	for title, tc := range refused {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			mgr, app := scopedRotationTarget(t, nil, []string{"x:read"}, WithGrantorAuthorizer(nil))
			updated, err := mgr.UpdateAppEmbedded(tc.ctx, tc.tenantID, app.ClientID, tc.opts)
			var coded *dberrors.QBError
			if !errors.As(err, &coded) || coded.Code != tc.code || updated != nil {
				t.Fatalf("updated = %v, err = %v, want a refusal coded %s", updated != nil, err, tc.code)
			}
			assertAppUnchanged(t, mgr, app.ClientID, "svc", []string{"x:read"})
		})
	}
	t.Run("identity without permissions", func(t *testing.T) {
		t.Parallel()
		mgr, app := scopedRotationTarget(t, nil, []string{"x:read"}, WithGrantorAuthorizer(nil))
		if _, err := mgr.UpdateAppEmbedded(grantorContext(), "tenant-1", app.ClientID, both); err != nil {
			t.Fatalf("UpdateAppEmbedded: %v", err)
		}
		assertAppUnchanged(t, mgr, app.ClientID, name, scopes)
	})
	t.Run("other checks stay", func(t *testing.T) {
		t.Parallel()
		mgr, app := scopedRotationTarget(t, nil, []string{"x:read"}, WithGrantorAuthorizer(nil))
		var invalid *AppMetadataError
		for field, opts := range map[string]UpdateAppOptions{
			"redirect URI":   {Scopes: &scopes, RedirectURIs: &badURI},
			"unstored field": {Scopes: &scopes, LogoURI: &name},
		} {
			if _, err := mgr.UpdateAppEmbedded(grantorContext(), "tenant-1", app.ClientID, opts); !errors.As(err, &invalid) {
				t.Errorf("%s: err = %v, want *AppMetadataError", field, err)
			}
		}
		assertAppUnchanged(t, mgr, app.ClientID, "svc", []string{"x:read"})
	})
}

// denyPolicy returns a policy of tenant with one rule of effect for the
// actions on the resources.
func denyPolicy(tenant string, effect qrdbsdk.ABACEffect, actions, resources []string) *qrdbsdk.ABACPolicy {
	return &qrdbsdk.ABACPolicy{
		Metadata: qrdbsdk.ABACPolicyMetadata{Name: "p", Tenant: tenant},
		Spec:     qrdbsdk.ABACPolicySpec{Rules: []qrdbsdk.ABACRule{{Name: "r", Effect: effect, Actions: actions, Resources: resources}}},
	}
}

// TestDenyRuleSet_DeniesUnregistered covers every form of action and resource
// a rule can have, against a wildcard on either side of the scope.
func TestDenyRuleSet_DeniesUnregistered(t *testing.T) {
	t.Parallel()
	registered := []qrdbsdk.Permission{"orders:read", "orders:list", "kv:read", "stock:*"}
	list := func(names ...string) []string { return names }
	tests := map[string]struct {
		scope     string
		actions   []string
		resources []string
		want      bool
	}{
		"literal unregistered pair":                {"orders:*", list("refund"), list("orders"), true},
		"literal unregistered pair, every scope":   {"*:*", list("refund"), list("orders"), true},
		"literal unregistered pair, action scope":  {"*:refund", list("refund"), list("orders"), true},
		"literal registered pair":                  {"orders:*", list("read"), list("orders"), false},
		"literal registered pair, every scope":     {"*:*", list("read"), list("orders"), false},
		"literal registered pair, action scope":    {"*:read", list("read"), list("orders"), false},
		"registered pairs only":                    {"orders:*", list("read", "list"), list("orders"), false},
		"one pair of the product is unregistered":  {"*:*", list("read", "list"), list("orders", "kv"), true},
		"unregistered pair of another resource":    {"orders:*", list("refund"), list("kv"), false},
		"unregistered pair of another action":      {"*:read", list("refund"), list("orders"), false},
		"any action":                               {"orders:*", list("*"), list("orders"), true},
		"any action, action scope, registered":     {"*:read", list("*"), list("orders"), true},
		"any action of another resource":           {"orders:*", list("*"), list("kv"), false},
		"action prefix":                            {"orders:*", list("ref*"), list("orders"), true},
		"action prefix covers the scope's action":  {"*:refund", list("ref*"), list("kv"), true},
		"action prefix misses the scope's action":  {"*:read", list("ref*"), list("kv"), false},
		"star inside an action is a literal":       {"*:read", list("r*d"), list("orders"), false},
		"any resource":                             {"orders:*", list("refund"), list("*"), true},
		"any path":                                 {"orders:*", list("read"), list("**"), true},
		"resource glob counts as every resource":   {"orders:*", list("read"), list("kv/*"), true},
		"resource variable":                        {"orders:*", list("read"), list("${tenant}"), true},
		"resource variable in braces":              {"orders:*", list("read"), list("{name}"), true},
		"resource variable after a colon":          {"orders:*", list("read"), list(":name"), true},
		"resource variable in a later segment":     {"orders:*", list("read"), list("kv/:name"), true},
		"any resource, another action":             {"*:read", list("refund"), list("**"), false},
		"literal path below the resource":          {"orders:*", list("refund"), list("orders/eu"), false},
		"literal resource with outer slashes":      {"orders:*", list("refund"), list("/orders/"), true},
		"registered resource with outer slashes":   {"orders:*", list("read"), list("/orders/"), false},
		"registered wildcard is no concrete match": {"stock:*", list("*"), list("stock"), true},
		"no resource matches nothing":              {"*:*", list("*"), nil, false},
		"no action matches nothing":                {"*:*", nil, list("**"), false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			set := NewDenyRuleSet([]*qrdbsdk.ABACPolicy{denyPolicy("tenant-1", qrdbsdk.ABACEffectDeny, tc.actions, tc.resources)})
			if got := set.deniesUnregistered("tenant-1", tc.scope, registered); got != tc.want {
				t.Fatalf("deny %v on %v against %s = %v, want %v", tc.actions, tc.resources, tc.scope, got, tc.want)
			}
			allow := NewDenyRuleSet([]*qrdbsdk.ABACPolicy{nil, denyPolicy("tenant-1", qrdbsdk.ABACEffectAllow, tc.actions, tc.resources)})
			if allow.deniesUnregistered("tenant-1", tc.scope, registered) {
				t.Fatal("an allow rule counted as a deny")
			}
		})
	}
}

// TestDenyRuleSet_Tenants pins whose policies count: those of the app's tenant
// and of the system tenant, and a policy that names no tenant.
func TestDenyRuleSet_Tenants(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		policyTenant, tenantID string
		want                   bool
	}{
		"own tenant":                       {"tenant-1", "tenant-1", true},
		"system tenant":                    {qrdbsdk.SystemTenantID, "tenant-1", true},
		"another tenant":                   {"tenant-2", "tenant-1", false},
		"no tenant":                        {"", "tenant-1", true},
		"system app, system policy":        {qrdbsdk.SystemTenantID, "", true},
		"system app, policy of one tenant": {"tenant-1", qrdbsdk.SystemTenantID, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			set := NewDenyRuleSet([]*qrdbsdk.ABACPolicy{denyPolicy(tc.policyTenant, qrdbsdk.ABACEffectDeny, []string{"refund"}, []string{"orders"})})
			if got := set.deniesUnregistered(tc.tenantID, "orders:*", nil); got != tc.want {
				t.Fatalf("policy of %q in %q = %v, want %v", tc.policyTenant, tc.tenantID, got, tc.want)
			}
		})
	}
}

// TestAppGrantorGate_WildcardDenyRules proves the gate checks a wildcard scope
// against the live deny rules, on a rotation and on an update that submits it,
// refuses it while they are not known, and does not apply them to a concrete
// scope.
func TestAppGrantorGate_WildcardDenyRules(t *testing.T) {
	t.Parallel()
	refund := NewDenyRuleSet([]*qrdbsdk.ABACPolicy{denyPolicy("tenant-1", qrdbsdk.ABACEffectDeny, []string{"refund"}, []string{"orders"})})
	for name, tc := range map[string]struct {
		scope string
		opt   AppManagerOption
		want  error
	}{
		"denied under the resource wildcard": {"orders:*", withDenyRules(refund), ErrScopeNotGrantable},
		"denied under the full wildcard":     {"*:*", withDenyRules(refund), ErrScopeNotGrantable},
		"deny on another resource":           {"invoices:*", withDenyRules(refund), nil},
		"no deny rules":                      {"orders:*", withDenyRules(NewDenyRuleSet(nil)), nil},
		"rules never published":              {"orders:*", withDenyRules(nil), ErrGrantorUnresolved},
		"no option":                          {"orders:*", WithGrantorDenyRules(nil), ErrGrantorUnresolved},
		"concrete scope":                     {"orders:read", withDenyRules(refund), nil},
		"concrete scope, never published":    {"orders:read", withDenyRules(nil), nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rbac := newGrantorRBAC()
			rbac.permsByRole["super"] = []string{"*:*"}
			mgr, app := scopedRotationTarget(t, &fakePermissionResolver{client: rbac}, []string{tc.scope}, tc.opt)

			scopes := []string{tc.scope}
			_, err := mgr.UpdateAppInTenant(grantorContext("super"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes})
			checkDenyRulesOutcome(t, "update", err, tc.want, tc.scope)
			_, err = mgr.RotateSecretInTenant(grantorContext("super"), "tenant-1", app.ClientID)
			checkDenyRulesOutcome(t, "rotation", err, tc.want, tc.scope)

			if _, err = mgr.ValidateClient(context.Background(), app.ClientID, app.ClientSecret); (err == nil) != (tc.want != nil) {
				t.Fatalf("former secret: err = %v, want it to hold only after a refusal", err)
			}
		})
	}
}

// checkDenyRulesOutcome fails unless err is want, and names scope when it is a
// refusal of the scope.
func checkDenyRulesOutcome(t *testing.T, call string, err, want error, scope string) {
	t.Helper()
	var refused *ScopeNotGrantableError
	var unresolved *GrantorUnresolvedError
	isRefused, isUnresolved := errors.As(err, &refused), errors.As(err, &unresolved)
	// The two sentinels share a code and match each other, so the types decide.
	if (err == nil) != (want == nil) || isRefused != (want == ErrScopeNotGrantable) || isUnresolved != (want == ErrGrantorUnresolved) {
		t.Fatalf("%s err = %v, want %v", call, err, want)
	}
	if isRefused && refused.Scope != scope {
		t.Fatalf("%s refused scope %q, want %q", call, refused.Scope, scope)
	}
}
