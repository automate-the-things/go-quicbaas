//go:build !integration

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

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// wildcardRotationFixture is the application rotation fixture with stored
// policies behind an ABAC sync, and a caller that holds every permission: a
// service token, whose bound is the scopes of its own application. The node
// lists a user's roles as registered permissions only, so no user covers a
// wildcard scope.
type wildcardRotationFixture struct {
	appRotationFixture
	storage *abacTestPolicies
	sync    *qrdbABACSync
	caller  context.Context
	subject string
}

func newWildcardRotationFixture(t *testing.T) wildcardRotationFixture {
	t.Helper()
	f := wildcardRotationFixture{
		appRotationFixture: newAppRotationFixture(t),
		storage:            &abacTestPolicies{byTenant: map[string][]*iam.Policy{}},
	}
	f.sync = newQRDBABACSync(f.s, &abacTestTenants{tenants: []*iam.Tenant{{ID: "acme"}}}, f.storage)
	f.subject = f.registerApp(t, "service", "*:*").ClientID
	f.caller = kvTokenContext(f.subject, 0)
	qrdbsdk.IdentityFromContext(f.caller).ScopePermissions = []string{"*:*"}
	f.loadAllow(t)
	return f
}

// loadAllow makes the caller's allow the node's only policy without a sync, so
// the node allows everything while the published deny rules stay as they are.
func (f wildcardRotationFixture) loadAllow(t *testing.T) {
	t.Helper()
	allow, err := policyToABAC(f.allowCaller())
	require.NoError(t, err)
	require.NoError(t, f.s.qrdbNode.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{allow}))
}

// allowCaller is the policy that grants the fixture's caller everything.
func (f wildcardRotationFixture) allowCaller() *iam.Policy {
	return abacTestPolicy("allow-service", "acme", f.subject, "**", iam.EffectAllow)
}

// denyPolicy denies subject one action on one resource in "acme".
func (f wildcardRotationFixture) denyPolicy(subject, resource, action string) *iam.Policy {
	policy := abacTestPolicy("deny-one", "acme", subject, resource, iam.EffectDeny)
	policy.Spec.Rules[0].Actions = []string{action}
	return policy
}

// syncPolicies stores the caller's allow and extra as the policies of "acme"
// and syncs them into the node.
func (f wildcardRotationFixture) syncPolicies(t *testing.T, extra ...*iam.Policy) {
	t.Helper()
	f.storage.byTenant["acme"] = append([]*iam.Policy{f.allowCaller()}, extra...)
	require.NoError(t, f.sync.Sync(context.Background()))
}

// requireRotates fails unless the caller rotates app's secret.
func (f wildcardRotationFixture) requireRotates(t *testing.T, app *iam.Application) {
	t.Helper()
	rotated, err := f.apps.RotateSecretInTenant(f.caller, "acme", app.ClientID)
	require.NoError(t, err)
	_, err = f.apps.ValidateClient(context.Background(), app.ClientID, rotated.ClientSecret)
	require.NoError(t, err)
}

// TestAppGrantorGate_DenyOnUnregisteredPermission proves a stored policy that
// denies a permission nobody registered refuses the rotation of an application
// whose wildcard scope covers it, for as long as the policy is live. "*:*" is
// only refused here: whether it rotates depends on which permissions the
// process registered (TestAppGrantorGate_ReservedPermissionUnderWildcard).
func TestAppGrantorGate_DenyOnUnregisteredPermission(t *testing.T) {
	for _, scope := range []string{"orders:*", "*:refund", "*:*"} {
		t.Run(scope, func(t *testing.T) {
			f := newWildcardRotationFixture(t)
			app := f.registerApp(t, "wild", scope)

			_, err := f.apps.RotateSecretInTenant(f.caller, "acme", app.ClientID)
			var unresolved *iam.GrantorUnresolvedError
			require.ErrorAs(t, err, &unresolved, "before the first sync")

			f.syncPolicies(t, f.denyPolicy(f.subject, "orders", "refund"))
			_, err = f.apps.RotateSecretInTenant(f.caller, "acme", app.ClientID)
			var refused *iam.ScopeNotGrantableError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, scope, refused.Scope)
			_, err = f.apps.ValidateClient(context.Background(), app.ClientID, app.ClientSecret)
			require.NoError(t, err, "a refused rotation keeps the secret")

			if scope != "*:*" {
				f.syncPolicies(t)
				f.requireRotates(t, app)
			}
		})
	}
}

// TestAppGrantorGate_ReservedPermissionUnderWildcard proves a full wildcard is
// refused once the process registered a permission only the Security Officer
// may use, while every scope that does not cover it still rotates: the order
// in which tests register permissions changes no other test here.
func TestAppGrantorGate_ReservedPermissionUnderWildcard(t *testing.T) {
	permission.Register()
	f := newWildcardRotationFixture(t)
	f.syncPolicies(t)
	_, err := f.apps.RotateSecretInTenant(f.caller, "acme", f.registerApp(t, "all", "*:*").ClientID)
	var refused *iam.ScopeNotGrantableError
	require.ErrorAs(t, err, &refused)
	for _, scope := range []string{"orders:*", "kv:*", "*:get", "*:refund"} {
		f.requireRotates(t, f.registerApp(t, "wild", scope))
	}
}

// TestAppGrantorGate_DenyOnRegisteredPermission proves a literal deny on a
// registered permission leaves a wildcard scope to the authorizer: it refuses
// neither a scope that does not cover the permission nor a caller the policy
// does not select.
func TestAppGrantorGate_DenyOnRegisteredPermission(t *testing.T) {
	f := newWildcardRotationFixture(t)
	orders := f.registerApp(t, "orders", "orders:*")
	gets := f.registerApp(t, "gets", "*:get")

	f.syncPolicies(t, f.denyPolicy(f.subject, "kv", "get"))
	f.requireRotates(t, orders)

	f.syncPolicies(t, f.denyPolicy("mallory", "kv", "get"))
	f.requireRotates(t, orders)
	f.requireRotates(t, gets)
}

// TestAppGrantorGate_WildcardDenyOfAnotherSubject proves the node decides a
// wildcard scope by the caller: a rule that denies every action on a resource
// to another subject refuses nothing, whether the resource has registered
// permissions (kv) or none (orders), and the same rule for the caller refuses.
func TestAppGrantorGate_WildcardDenyOfAnotherSubject(t *testing.T) {
	f := newWildcardRotationFixture(t)
	for _, tc := range []struct{ scope, resource string }{
		{"*:get", "kv"}, {"kv:*", "kv"}, {"*:refund", "orders"}, {"orders:*", "orders"}, {"*:get", "**"}, {"kv:*", "**"},
	} {
		t.Run(tc.scope+" on "+tc.resource, func(t *testing.T) {
			app := f.registerApp(t, "wild", tc.scope)
			f.syncPolicies(t, f.denyPolicy(f.subject, tc.resource, "*"))
			_, err := f.apps.RotateSecretInTenant(f.caller, "acme", app.ClientID)
			if tc.resource == "**" {
				// The rule denies the caller the rotation itself too.
				var refused *iam.RoutePermissionDeniedError
				require.ErrorAs(t, err, &refused)
				assert.Equal(t, iam.RotateSecretPermission, refused.Permission)
			} else {
				var refused *iam.ScopeNotGrantableError
				require.ErrorAs(t, err, &refused)
				assert.Equal(t, tc.scope, refused.Scope)
			}

			f.syncPolicies(t, f.denyPolicy("mallory", tc.resource, "*"))
			f.requireRotates(t, app)
		})
	}
}

// TestAppGrantorGate_OpenDenyRule proves go-qrdb decides which caller an open
// rule selects, one that no list of permissions answers because it reads the
// resource or the action, or because its resource is a pattern: the rule
// refuses the wildcard scope for a caller it selects, and nobody else.
func TestAppGrantorGate_OpenDenyRule(t *testing.T) {
	f := newWildcardRotationFixture(t)
	noClearance := iam.Condition{Expression: "subject.user_attrs.clearance notexists"}
	hasClearance := iam.Condition{Expression: "subject.user_attrs.clearance exists"}
	isGet := iam.Condition{Expression: "action == 'get'"}
	for name, tc := range map[string]struct {
		scope, resource, action string
		when, unless            []iam.Condition
		// selects tells whether the rule's conditions hold for the caller.
		selects bool
	}{
		"condition on the action":              {"kv:*", "kv", "*", []iam.Condition{isGet}, nil, true},
		"exemption by action":                  {"kv:*", "kv", "*", nil, []iam.Condition{isGet}, true},
		"condition on the resource":            {"*:get", "**", "get", []iam.Condition{{Expression: "resource == 'kv'"}}, nil, true},
		"resource glob":                        {"*:get", "k*", "get", nil, nil, true},
		"resource path glob":                   {"*:get", "kv/*", "get", nil, nil, true},
		"resource variable":                    {"*:get", "${name}", "get", nil, nil, true},
		"condition on a missing attribute":     {"kv:*", "kv", "*", []iam.Condition{isGet, noClearance}, nil, true},
		"condition on an attribute":            {"kv:*", "kv", "*", []iam.Condition{isGet, hasClearance}, nil, false},
		"exemption by a missing attribute":     {"*:get", "k*", "get", nil, []iam.Condition{noClearance}, false},
		"condition on the caller, no resource": {"kv:*", "kv", "*", []iam.Condition{hasClearance}, nil, false},
		"the same, missing":                    {"kv:*", "kv", "*", []iam.Condition{noClearance}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			app := f.registerApp(t, "wild", tc.scope)
			deny := func(subject string) *iam.Policy {
				policy := f.denyPolicy(subject, tc.resource, tc.action)
				policy.Spec.Rules[0].When, policy.Spec.Rules[0].Unless = tc.when, tc.unless
				return policy
			}
			f.syncPolicies(t, deny(f.subject))
			if tc.selects {
				_, err := f.apps.RotateSecretInTenant(f.caller, "acme", app.ClientID)
				var refused *iam.ScopeNotGrantableError
				require.ErrorAs(t, err, &refused)
				assert.Equal(t, tc.scope, refused.Scope)
			} else {
				f.requireRotates(t, app)
			}

			f.syncPolicies(t, deny("mallory"))
			f.requireRotates(t, app)
		})
	}
}

// TestAppGrantorGate_SyncDuringDecision proves an ABAC sync in the middle of a
// decision admits nothing that the former and the new policies both refuse:
// the former deny kv:refund, which nobody registered, and the new ones kv:get,
// which the former allowed a moment before.
func TestAppGrantorGate_SyncDuringDecision(t *testing.T) {
	f := newWildcardRotationFixture(t)
	app := f.registerApp(t, "wild", "kv:*")
	f.syncPolicies(t, f.denyPolicy(f.subject, "kv", "refund"))
	synced := false
	authorizer := &syncingAuthorizer{Authorizer: f.s.storedUserNodeAuthorizer(), after: "kv:get", sync: func() {
		f.syncPolicies(t, f.denyPolicy(f.subject, "kv", "get"))
		synced = true
	}}
	iam.WithGrantorAuthorizer(func() qrdbsdk.Authorizer { return authorizer })(f.apps)

	_, err := f.apps.RotateSecretInTenant(f.caller, "acme", app.ClientID)
	var refused *iam.ScopeNotGrantableError
	require.ErrorAs(t, err, &refused)
	require.True(t, synced, "the policies must change during the decision")
	_, err = f.apps.ValidateClient(context.Background(), app.ClientID, app.ClientSecret)
	require.NoError(t, err, "a refused rotation keeps the secret")
}

// TestAppGrantorGate_ConcreteScopeSkipsDenyRules proves an application with
// concrete scopes only rotates before the first sync and beside a deny on
// another permission of the same resource.
func TestAppGrantorGate_ConcreteScopeSkipsDenyRules(t *testing.T) {
	f := newWildcardRotationFixture(t)
	app := f.registerApp(t, "concrete", "orders:read", "kv:get")

	f.requireRotates(t, app)
	f.syncPolicies(t, f.denyPolicy(f.subject, "orders", "refund"))
	f.requireRotates(t, app)
}

// TestQRDBABACSync_Sync_PublishesDenyRules pins when the deny rules change:
// not before a sync, not by a sync that fails, and to an empty set on a node
// that takes no policies.
func TestQRDBABACSync_Sync_PublishesDenyRules(t *testing.T) {
	t.Run("refused reload keeps the former set", func(t *testing.T) {
		f := newWildcardRotationFixture(t)
		require.Nil(t, f.s.liveDenyRules())
		f.syncPolicies(t, f.denyPolicy(f.subject, "orders", "refund"))
		former := f.s.liveDenyRules()
		require.NotNil(t, former)

		invalid := f.denyPolicy(f.subject, "orders", "refund")
		invalid.Spec.Rules[0].Resources = nil
		f.storage.byTenant["acme"] = []*iam.Policy{invalid}
		require.Error(t, f.sync.Sync(context.Background()))
		assert.Same(t, former, f.s.liveDenyRules())
	})

	t.Run("sealed tenant", func(t *testing.T) {
		f := newWildcardRotationFixture(t)
		app := f.registerApp(t, "wild", "orders:*")
		f.storage.errByTenant = map[string]error{"acme": qrdbsdk.ErrTenantSealed}
		require.NoError(t, f.sync.Sync(context.Background()))
		// The node allows the caller again, so only the published rules of
		// the sealed tenant's stand-in can refuse.
		f.loadAllow(t)
		_, err := f.apps.RotateSecretInTenant(f.caller, "acme", app.ClientID)
		var refused *iam.ScopeNotGrantableError
		require.ErrorAs(t, err, &refused)
	})

	t.Run("node without a reloader", func(t *testing.T) {
		s, _ := newABACTestServer(t, false)
		require.Nil(t, s.liveDenyRules())
		require.NoError(t, newQRDBABACSync(s, nil, &abacTestPolicies{}).Sync(context.Background()))
		require.NotNil(t, s.liveDenyRules())
	})
}
