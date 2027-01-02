//go:build !integration || rest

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

package server

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// appRotationFixture is the attribute-deny server with an application manager
// wired as initializeIAMComponents wires it, and one application in "acme"
// that holds kv:get. alice (finance) and bob (eng) both hold a role that
// grants kv:get and the rotation itself; the deny policy selects finance.
type appRotationFixture struct {
	attributeDenyFixture
	apps *iam.AppManager
	app  *iam.Application
}

func newAppRotationFixture(t *testing.T) appRotationFixture {
	t.Helper()
	ctx := context.Background()
	f := newAttributeDenyFixture(t)

	// The node resolves the role's permissions; the store holds who has it.
	role := iam.CreateRoleOptions{ID: "kv-reader", Name: "kv-reader", Permissions: []string{"kv:get", "tenants:update"}}
	nodeRoles := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: iam.NewMemoryStorage(),
		RoleStorage: iam.NewQRDBRoleStorage(newPlatformRoleClientResolver(newNodeBackedShardedClient(f.s.qrdbNode))),
	})
	_, err := nodeRoles.CreateRole(ctx, "acme", role)
	require.NoError(t, err)
	_, err = f.store.CreateRole(ctx, "acme", role)
	require.NoError(t, err)
	for _, id := range []uint64{f.aliceID, f.bobID} {
		require.NoError(t, f.store.AssignRole(ctx, "acme", id, role.ID))
	}

	apps := iam.NewAppManager(iam.NewMemoryStorage(), nil,
		iam.WithGrantorPermissions(&serverPermissionResolver{server: f.s}),
		iam.WithGrantorUsers(f.store),
		iam.WithGrantorAuthorizer(f.s.storedUserNodeAuthorizer),
		iam.WithGrantorDenyRules(f.s.liveDenyRules),
		iam.WithGrantorDenyRuleAuthorizer(f.s.storedUserDenyAuthorizer))
	r := appRotationFixture{attributeDenyFixture: f, apps: apps}
	r.app = r.registerApp(t, "reader", "kv:get")
	return r
}

// registerApp registers a client-credentials application in "acme" that holds
// scopes.
func (f appRotationFixture) registerApp(t *testing.T, name string, scopes ...string) *iam.Application {
	t.Helper()
	ctx := context.Background()
	app, err := f.apps.RegisterApp(ctx, "acme", iam.RegisterAppOptions{
		Name: name, GrantTypes: []string{iam.GrantTypeClientCredentials},
	})
	require.NoError(t, err)
	_, err = f.apps.GrantScopes(ctx, "acme", app.ClientID, scopes)
	require.NoError(t, err)
	return app
}

// requireSecret fails unless secret authenticates the fixture's application.
func (f appRotationFixture) requireSecret(t *testing.T, secret string) {
	t.Helper()
	_, err := f.apps.ValidateClient(context.Background(), f.app.ClientID, secret)
	require.NoError(t, err)
}

var kvTokenScopes = []string{"tenants:update", "kv:get"}

// kvTokenContext binds a bearer token of subject in "acme" whose scope is
// kvTokenScopes, the rotation and kv:get. userID is the account it names, zero
// for a service token.
func kvTokenContext(subject string, userID uint64) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject: subject, TenantID: "acme", ScopePermissions: slices.Clone(kvTokenScopes),
	}, userID))
}

// TestAppGrantorGate_AttributeDenyRefusesRotation proves a policy that denies
// a user a permission by stored attribute also denies the user the secret, and
// the update, of an application that holds it, although the user's role and
// token both grant it. A user the policy does not select rotates.
func TestAppGrantorGate_AttributeDenyRefusesRotation(t *testing.T) {
	f := newAppRotationFixture(t)

	alice := kvTokenContext("alice", f.aliceID)
	_, err := f.apps.RotateSecretInTenant(alice, "acme", f.app.ClientID)
	var refused *iam.ScopeNotGrantableError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "kv:get", refused.Scope)
	f.requireSecret(t, f.app.ClientSecret)

	scopes := []string{"kv:get"}
	refused = nil
	_, err = f.apps.UpdateAppInTenant(alice, "acme", f.app.ClientID, iam.UpdateAppOptions{Scopes: &scopes})
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "kv:get", refused.Scope)

	rotated, err := f.apps.RotateSecretInTenant(kvTokenContext("bob", f.bobID), "acme", f.app.ClientID)
	require.NoError(t, err)
	f.requireSecret(t, rotated.ClientSecret)
}

// TestAppGrantorGate_ServiceTokenOnTheNode proves the node's authorizer admits
// a service token within its application's scopes, and that a policy that
// denies the service the permission refuses it.
func TestAppGrantorGate_ServiceTokenOnTheNode(t *testing.T) {
	f := newAppRotationFixture(t)
	service := kvTokenContext(f.registerApp(t, "service", "kv:get").ClientID, 0)

	rotated, err := f.apps.RotateSecretInTenant(service, "acme", f.app.ClientID)
	require.NoError(t, err)
	f.requireSecret(t, rotated.ClientSecret)

	deny, err := policyToABAC(abacTestPolicy("deny-service", "acme", qrdbsdk.IdentityFromContext(service).Subject, "kv", iam.EffectDeny))
	require.NoError(t, err)
	require.NoError(t, f.s.qrdbNode.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{deny}))
	_, err = f.apps.RotateSecretInTenant(service, "acme", f.app.ClientID)
	require.ErrorIs(t, err, iam.ErrScopeNotGrantable)
	f.requireSecret(t, rotated.ClientSecret)
}

// syncingAuthorizer runs sync once, after it allowed the named permission.
type syncingAuthorizer struct {
	qrdbsdk.Authorizer
	after string
	sync  func()
}

func (a *syncingAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	err := a.Authorizer.Authorize(ctx, identity, resource, action)
	if sync := a.sync; err == nil && sync != nil && resource+":"+action == a.after {
		a.sync = nil
		sync()
	}
	return err
}

// publishPolicies makes policies the live set and publishes their deny rules,
// as an ABAC sync does.
func (f appRotationFixture) publishPolicies(t *testing.T, policies ...*iam.Policy) {
	t.Helper()
	live := make([]*qrdbsdk.ABACPolicy, 0, len(policies))
	for _, policy := range policies {
		converted, err := policyToABAC(policy)
		require.NoError(t, err)
		live = append(live, converted)
	}
	f.s.abacPolicyMu.Lock()
	defer f.s.abacPolicyMu.Unlock()
	require.NoError(t, f.s.qrdbNode.ABACPolicyReloader().Reload(live))
	f.s.abacDenyRules = iam.NewDenyRuleSet(live)
}

// denyMissingAttribute loads one policy that denies subject every kv
// permission when the stored user attribute clearance does not exist.
func (f appRotationFixture) denyMissingAttribute(t *testing.T, subject string) {
	t.Helper()
	policy := abacTestPolicy("deny-no-clearance", "acme", subject, "kv", iam.EffectDeny)
	policy.Spec.Rules[0].When = []iam.Condition{{Expression: "subject.user_attrs.clearance notexists"}}
	deny, err := policyToABAC(policy)
	require.NoError(t, err)
	require.NoError(t, f.s.qrdbNode.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{deny}))
}

// createReader stores an active user in "acme" with attributes and the role
// that grants kv:get.
func (f appRotationFixture) createReader(t *testing.T, name string, attributes map[string]string) uint64 {
	t.Helper()
	ctx := context.Background()
	u, err := f.store.CreateUser(ctx, "acme", iam.CreateUserOptions{
		Username: name, Name: name, Email: name + "@example.test",
		Attributes: attributes, Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	require.NoError(t, f.store.AssignRole(ctx, "acme", u.ID, "kv-reader"))
	return u.ID
}

// TestAppGrantorGate_MissingAttributeDenyRefusesRotation proves a policy that
// denies a caller without a user attribute refuses a user who has no
// attributes at all and a service token, and admits a user who has it.
func TestAppGrantorGate_MissingAttributeDenyRefusesRotation(t *testing.T) {
	f := newAppRotationFixture(t)
	service := f.registerApp(t, "service", "kv:get").ClientID
	for _, tc := range []struct {
		name, subject string
		userID        uint64
	}{
		{"user with an empty attribute map", "dora", f.createReader(t, "dora", map[string]string{})},
		{"user with other attributes only", "bob", f.bobID},
		{"service token", service, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.denyMissingAttribute(t, tc.subject)
			_, err := f.apps.RotateSecretInTenant(kvTokenContext(tc.subject, tc.userID), "acme", f.app.ClientID)
			require.ErrorIs(t, err, iam.ErrScopeNotGrantable)
			f.requireSecret(t, f.app.ClientSecret)
		})
	}

	erin := f.createReader(t, "erin", map[string]string{"clearance": "high"})
	f.denyMissingAttribute(t, "erin")
	rotated, err := f.apps.RotateSecretInTenant(kvTokenContext("erin", erin), "acme", f.app.ClientID)
	require.NoError(t, err)
	f.requireSecret(t, rotated.ClientSecret)
}

// TestGRPCGate_MissingAttributeDenyRefusesToken proves the gRPC gate applies
// the same policy to a user without attributes and to a service token.
func TestGRPCGate_MissingAttributeDenyRefusesToken(t *testing.T) {
	f := newAppRotationFixture(t)
	dora := f.createReader(t, "dora", nil)
	gate := &qrdbGRPCRBACAuthorizer{server: f.s}
	for _, tc := range []struct {
		subject string
		userID  uint64
	}{{"dora", dora}, {"service", 0}} {
		t.Run(tc.subject, func(t *testing.T) {
			f.denyMissingAttribute(t, tc.subject)
			identity := qrdbsdk.IdentityFromContext(kvTokenContext(tc.subject, tc.userID))
			err := gate.Authorize(qrdbsdk.ContextWithTenant(context.Background(), "acme"), identity, "kv", "get")
			assert.True(t, isQRDBDenial(err), "want a denial, got %v", err)
		})
	}
}

// identityRecorder allows every call and keeps the identities it was asked
// about.
type identityRecorder struct{ asked []*qrdbsdk.Identity }

func (r *identityRecorder) Authorize(_ context.Context, identity *qrdbsdk.Identity, _, _ string) error {
	r.asked = append(r.asked, identity)
	return nil
}

// TestAuthorizeTokenAndStoredUser_Identities pins what the authorizer is asked
// with: a user token twice, with its own and with the stored roles, both with
// the stored attributes and the mark; a service token once, with the mark
// only; any other identity unchanged. The caller's identity and the stored
// record are never changed.
func TestAuthorizeTokenAndStoredUser_Identities(t *testing.T) {
	f := newAppRotationFixture(t)
	ctx := context.Background()
	marked := func(attributes map[string]string) map[string]string {
		return auth.WithTokenAttributes(&qrdbsdk.Identity{}, attributes).Attributes
	}

	user := qrdbsdk.IdentityFromContext(kvTokenContext("bob", f.bobID))
	user.Roles = []string{"token-role"}
	user.Attributes = map[string]string{"department": "forged"}
	recorder := &identityRecorder{}
	require.NoError(t, f.s.authorizeTokenAndStoredUser(ctx, recorder, user, "kv", "get"))
	require.Len(t, recorder.asked, 2)
	want := marked(map[string]string{"department": "eng"})
	assert.Equal(t, want, recorder.asked[0].Attributes)
	assert.Equal(t, []string{"token-role"}, recorder.asked[0].Roles)
	assert.Equal(t, kvTokenScopes, recorder.asked[0].ScopePermissions)
	assert.Equal(t, want, recorder.asked[1].Attributes)
	assert.Equal(t, []string{"kv-reader"}, recorder.asked[1].Roles)
	assert.Empty(t, recorder.asked[1].ScopePermissions)
	assert.Equal(t, map[string]string{"department": "forged"}, user.Attributes)
	stored, err := f.store.GetUser(ctx, "acme", f.bobID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"department": "eng"}, stored.Attributes)

	service := qrdbsdk.IdentityFromContext(kvTokenContext("service", 0))
	recorder = &identityRecorder{}
	require.NoError(t, f.s.authorizeTokenAndStoredUser(ctx, recorder, service, "kv", "get"))
	require.Len(t, recorder.asked, 1)
	assert.Equal(t, marked(nil), recorder.asked[0].Attributes)
	assert.Equal(t, kvTokenScopes, recorder.asked[0].ScopePermissions)
	assert.Nil(t, service.Attributes)

	certificate := &qrdbsdk.Identity{Subject: "admin", TenantID: "acme", Roles: []string{"admin"}}
	recorder = &identityRecorder{}
	require.NoError(t, f.s.authorizeTokenAndStoredUser(ctx, recorder, certificate, "kv", "get"))
	require.Len(t, recorder.asked, 1)
	assert.Same(t, certificate, recorder.asked[0])
	assert.Nil(t, certificate.Attributes)
}

// TestNodeAuthorizer_TokenAttributes proves the node's authorizer gives every
// platform token an attribute map, keeps the stored attributes of a user's
// token, drops what a same-named user's record put on a service token, and
// passes any other identity on unchanged.
func TestNodeAuthorizer_TokenAttributes(t *testing.T) {
	ctx := context.Background()
	recorder := &identityRecorder{}
	authorizer := &tokenAttributesAuthorizer{inner: recorder}

	service := qrdbsdk.IdentityFromContext(kvTokenContext("service", 0))
	require.NoError(t, authorizer.Authorize(ctx, service, "kv", "get"))
	assert.NotEmpty(t, recorder.asked[0].Attributes)
	assert.Nil(t, service.Attributes, "the caller's identity is not changed")

	token := qrdbsdk.IdentityFromContext(kvTokenContext("bob", 7))
	token.Roles = []string{"kv-reader"}
	token.Attributes = map[string]string{"department": "eng"}
	require.NoError(t, authorizer.Authorize(ctx, token, "kv", "get"))
	assert.Equal(t, auth.WithTokenAttributes(token, token.Attributes).Attributes, recorder.asked[1].Attributes)
	assert.Equal(t, token.Roles, recorder.asked[1].Roles)

	certificate := &qrdbsdk.Identity{Subject: "admin", TenantID: "acme"}
	require.NoError(t, authorizer.Authorize(ctx, certificate, "kv", "get"))
	assert.Same(t, certificate, recorder.asked[2])
	require.NoError(t, authorizer.Authorize(ctx, nil, "kv", "get"))
	assert.Nil(t, recorder.asked[3])

	// What the record of a user named like the service puts on its token.
	bindings := []qrdbauth.RoleBinding{{RoleID: "admin", TenantID: "acme"}}
	for name, sameName := range map[string]func(*qrdbsdk.Identity){
		"role":         func(id *qrdbsdk.Identity) { id.Roles = []string{"admin"} },
		"role binding": func(id *qrdbsdk.Identity) { id.RoleBindings = slices.Clone(bindings) },
		"attribute":    func(id *qrdbsdk.Identity) { id.Attributes = map[string]string{"clearance": "high"} },
		"all": func(id *qrdbsdk.Identity) {
			id.Roles, id.RoleBindings = []string{"admin"}, slices.Clone(bindings)
			id.Attributes = map[string]string{"clearance": "high"}
		},
	} {
		t.Run("same-named user's "+name, func(t *testing.T) {
			caller := qrdbsdk.IdentityFromContext(kvTokenContext("service", 0))
			sameName(caller)
			before := *caller
			before.Roles = slices.Clone(caller.Roles)
			before.RoleBindings = slices.Clone(caller.RoleBindings)
			before.Attributes = maps.Clone(caller.Attributes)
			before.ScopePermissions = slices.Clone(caller.ScopePermissions)
			require.NoError(t, authorizer.Authorize(ctx, caller, "kv", "get"))
			assert.Equal(t, recorder.asked[0], recorder.asked[len(recorder.asked)-1], "the user's record does not count")
			assert.Equal(t, &before, caller, "the caller's identity is not changed")
		})
	}
}
