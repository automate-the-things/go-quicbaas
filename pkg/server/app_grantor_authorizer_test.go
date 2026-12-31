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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// appRotationFixture is the attribute-deny server with an application manager
// wired as initializeIAMComponents wires it, and one application in "acme"
// that holds kv:get. alice (finance) and bob (eng) both hold a role that
// grants kv:get; the deny policy selects finance.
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
	role := iam.CreateRoleOptions{ID: "kv-reader", Name: "kv-reader", Permissions: []string{"kv:get"}}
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
		iam.WithGrantorAuthorizer(f.s.storedUserNodeAuthorizer))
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

// kvTokenContext binds a bearer token of subject in "acme" with kv:get in its
// scope. userID is the account it names, zero for a service token.
func kvTokenContext(subject string, userID uint64) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject: subject, TenantID: "acme", ScopePermissions: []string{"kv:get"},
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
