//go:build !integration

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

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// The PEP check names the policy that decided it on every path: an allow
// by policy P names P, a deny by policy Q names Q, and a default deny names
// no policy.
func TestPEPCheck_NamesTheDecidingPolicy(t *testing.T) {
	s, _ := newABACTestServer(t, true)
	const tenant = "acme"
	storage := &abacTestPolicies{byTenant: map[string][]*iam.Policy{
		tenant: {
			abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow),
			abacTestPolicy("block-mallory", tenant, "mallory", "kv/**", iam.EffectDeny),
		},
	}}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: tenant}}}
	require.NoError(t, newQRDBABACSync(s, tenants, storage).Sync(context.Background()))

	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: newQRDBPEPRBACAuthorizer(s),
	})

	tests := []struct {
		name        string
		subject     string
		wantAllowed bool
		wantPolicy  string
	}{
		{name: "allow by policy", subject: "alice", wantAllowed: true, wantPolicy: "grant-alice"},
		{name: "deny by policy", subject: "mallory", wantPolicy: "block-mallory"},
		{name: "default deny", subject: "bob"},
	}
	ctx := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.Background(), tenant),
		&qrdbsdk.Identity{Subject: "resolver", TenantID: tenant})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := engine.Evaluate(ctx, &iam.CheckRequest{
				Subject:  iam.Subject{ID: tt.subject, TenantID: tenant, Authenticated: true},
				Resource: "kv/orders",
				Action:   "read",
			})
			require.NoError(t, err)
			assert.Equal(t, tt.wantAllowed, resp.Allowed)
			assert.Equal(t, tt.wantPolicy, resp.MatchedPolicy)
		})
	}
}

// Before any ABAC sync, an allow names no policy.
func TestQRDBPEPRBACAuthorizer_AllowedBy_NoSync(t *testing.T) {
	policy, rule := newQRDBPEPRBACAuthorizer(&Server{}).AllowedBy(context.Background(),
		&iam.Subject{ID: "alice"}, "kv/orders", "read")
	assert.Empty(t, policy)
	assert.Empty(t, rule)
}

// attributionTestRule is an allow rule granting every action on kv/**.
func attributionTestRule(name string, priority int) iam.Rule {
	return iam.Rule{
		Name:      name,
		Effect:    iam.EffectAllow,
		Priority:  priority,
		Actions:   []string{"*"},
		Resources: []string{"kv/**"},
	}
}

// attributionTestPolicy is a policy of tenant, for user alice, holding rules.
func attributionTestPolicy(name, tenant string, priority int, rules ...iam.Rule) *iam.Policy {
	return &iam.Policy{
		APIVersion: "abac.qrdb.io/v1",
		Kind:       "Policy",
		Metadata:   iam.PolicyMetadata{Name: name, Tenant: tenant, Priority: priority},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{Users: []string{"alice"}},
			Rules:    rules,
		},
	}
}

// TestABACAllowAttribution_EvaluatorOrder checks that when several allow
// rules grant a request, the attribution names the one qrdb's evaluator
// picks rather than the first in storage order.
func TestABACAllowAttribution_EvaluatorOrder(t *testing.T) {
	const tenant = "acme"
	tests := []struct {
		name       string
		policies   []*iam.Policy
		wantPolicy string
		wantRule   string
	}{
		{
			name: "higher policy priority wins over storage order",
			policies: []*iam.Policy{
				attributionTestPolicy("low", tenant, 1, attributionTestRule("low-rule", 0)),
				attributionTestPolicy("high", tenant, 10, attributionTestRule("high-rule", 0)),
			},
			wantPolicy: "high",
			wantRule:   "high-rule",
		},
		{
			name: "tenant policy wins over system policy",
			policies: []*iam.Policy{
				attributionTestPolicy("platform", qrdbsdk.SystemTenantID, 100, attributionTestRule("platform-rule", 100)),
				attributionTestPolicy("own", tenant, 0, attributionTestRule("own-rule", 0)),
			},
			wantPolicy: "own",
			wantRule:   "own-rule",
		},
		{
			name: "higher rule priority wins within a policy",
			policies: []*iam.Policy{
				attributionTestPolicy("single", tenant, 0,
					attributionTestRule("low-rule", 1),
					attributionTestRule("high-rule", 5)),
			},
			wantPolicy: "single",
			wantRule:   "high-rule",
		},
		{
			name: "rule priority does not reorder policies of equal priority",
			policies: []*iam.Policy{
				attributionTestPolicy("first", tenant, 0, attributionTestRule("first-rule", 0)),
				attributionTestPolicy("second", tenant, 0, attributionTestRule("second-rule", 9)),
			},
			wantPolicy: "first",
			wantRule:   "first-rule",
		},
	}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenant)
	identity := &qrdbsdk.Identity{Subject: "alice", TenantID: tenant}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			converted := make([]*qrdbsdk.ABACPolicy, 0, len(tt.policies))
			for _, p := range tt.policies {
				c, err := policyToABAC(p)
				require.NoError(t, err)
				converted = append(converted, c)
			}
			policy, rule := newABACAllowAttribution(converted).allowedBy(ctx, identity, "kv/orders", "read")
			assert.Equal(t, tt.wantPolicy, policy)
			assert.Equal(t, tt.wantRule, rule)
		})
	}
}

// attributionVisibilityServer syncs a system-tenant grant for alice and an
// acme grant for bob, both on kv/**, with tenants acme and globex.
func attributionVisibilityServer(t *testing.T) *Server {
	t.Helper()
	s, _ := newABACTestServer(t, true)
	storage := &abacTestPolicies{byTenant: map[string][]*iam.Policy{
		qrdbsdk.SystemTenantID: {abacTestPolicy("platform-grant", qrdbsdk.SystemTenantID, "alice", "kv/**", iam.EffectAllow)},
		"acme":                 {abacTestPolicy("acme-grant", "acme", "bob", "kv/**", iam.EffectAllow)},
	}}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: "acme"}, {ID: "globex"}}}
	require.NoError(t, newQRDBABACSync(s, tenants, storage).Sync(context.Background()))
	return s
}

// A tenant caller allowed by a system-tenant policy learns that a system
// policy granted the request, not that policy's or rule's name (#2944).
func TestPEPCheck_TenantCallerAllowedBySystemPolicy_NamesWithheld(t *testing.T) {
	s := attributionVisibilityServer(t)
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: newQRDBPEPRBACAuthorizer(s),
	})
	ctx := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.Background(), "acme"),
		&qrdbsdk.Identity{Subject: "resolver", TenantID: "acme"})

	resp, err := engine.Evaluate(ctx, &iam.CheckRequest{
		Subject:  iam.Subject{ID: "alice", TenantID: "acme", Authenticated: true},
		Resource: "kv/orders",
		Action:   "read",
	})
	require.NoError(t, err)
	require.True(t, resp.Allowed, "the system-tenant policy grants alice")
	assert.Equal(t, systemPolicyAttribution, resp.MatchedPolicy)
	assert.Empty(t, resp.MatchedRule)
	assert.NotContains(t, resp.Reason, "platform-grant")

	// The tenant's own policy is still named to its own caller.
	resp, err = engine.Evaluate(ctx, &iam.CheckRequest{
		Subject:  iam.Subject{ID: "bob", TenantID: "acme", Authenticated: true},
		Resource: "kv/orders",
		Action:   "read",
	})
	require.NoError(t, err)
	require.True(t, resp.Allowed)
	assert.Equal(t, "acme-grant", resp.MatchedPolicy)
	assert.Equal(t, "allow-bob", resp.MatchedRule)
}

// A tenant caller that names a system-tenant subject in its check request
// sees no system policy's names. The transports refuse such a request
// (#2745), and the engine withholds the names on its own as well:
// disclosure follows the authenticated caller, not the subject the request
// names (#2944).
func TestPEPCheck_TenantCallerNamingSystemSubject_NamesWithheld(t *testing.T) {
	s := attributionVisibilityServer(t)
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: newQRDBPEPRBACAuthorizer(s),
	})
	ctx := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.Background(), "acme"),
		&qrdbsdk.Identity{Subject: "resolver", TenantID: "acme"})

	resp, err := engine.Evaluate(ctx, &iam.CheckRequest{
		Subject:  iam.Subject{ID: "alice", TenantID: qrdbsdk.SystemTenantID, Authenticated: true},
		Resource: "kv/orders",
		Action:   "read",
	})
	require.NoError(t, err)
	require.True(t, resp.Allowed, "the system-tenant policy grants alice")
	assert.Equal(t, systemPolicyAttribution, resp.MatchedPolicy)
	assert.Empty(t, resp.MatchedRule)
	assert.NotContains(t, resp.Reason, "platform-grant")
	assert.NotContains(t, resp.Reason, "allow-alice")
}

// AllowedBy names a policy only to an authenticated caller of the policy's
// tenant or of the system tenant; every other caller, and a context with no
// authenticated caller, gets a fixed label and no rule. The subject's own
// tenant never widens what the caller sees.
func TestQRDBPEPRBACAuthorizer_AllowedBy_TenantVisibility(t *testing.T) {
	pep := newQRDBPEPRBACAuthorizer(attributionVisibilityServer(t))
	base := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	as := func(tenant string) context.Context {
		return qrdbsdk.WithIdentity(base, &qrdbsdk.Identity{Subject: "resolver", TenantID: tenant})
	}
	tests := []struct {
		name       string
		ctx        context.Context
		subject    *iam.Subject
		wantPolicy string
		wantRule   string
	}{
		{name: "tenant caller, system policy", ctx: as("acme"), subject: &iam.Subject{ID: "alice", TenantID: "acme"},
			wantPolicy: systemPolicyAttribution},
		{name: "tenant caller naming a system subject, system policy", ctx: as("acme"),
			subject:    &iam.Subject{ID: "alice", TenantID: qrdbsdk.SystemTenantID},
			wantPolicy: systemPolicyAttribution},
		{name: "tenant caller naming a system subject by legacy alias", ctx: as("acme"),
			subject:    &iam.Subject{ID: "alice", Tenant: qrdbsdk.SystemTenantID},
			wantPolicy: systemPolicyAttribution},
		{name: "no authenticated caller, system subject", ctx: base,
			subject:    &iam.Subject{ID: "alice", TenantID: qrdbsdk.SystemTenantID},
			wantPolicy: systemPolicyAttribution},
		{name: "caller bound to no tenant, system subject", ctx: as(""),
			subject:    &iam.Subject{ID: "alice", TenantID: qrdbsdk.SystemTenantID},
			wantPolicy: systemPolicyAttribution},
		{name: "no authenticated caller, acme policy", ctx: base, subject: &iam.Subject{ID: "bob", TenantID: "acme"},
			wantPolicy: foreignPolicyAttribution},
		{name: "system caller, system policy", ctx: as(qrdbsdk.SystemTenantID), subject: &iam.Subject{ID: "alice", TenantID: "acme"},
			wantPolicy: "platform-grant", wantRule: "allow-alice"},
		{name: "own tenant caller, own policy", ctx: as("acme"), subject: &iam.Subject{ID: "bob", TenantID: "acme"},
			wantPolicy: "acme-grant", wantRule: "allow-bob"},
		{name: "other tenant caller naming an acme subject", ctx: as("globex"), subject: &iam.Subject{ID: "bob", TenantID: "acme"},
			wantPolicy: foreignPolicyAttribution},
		{name: "system caller, acme policy", ctx: as(qrdbsdk.SystemTenantID), subject: &iam.Subject{ID: "bob", TenantID: "acme"},
			wantPolicy: "acme-grant", wantRule: "allow-bob"},
		{name: "no grant names nothing", ctx: as("acme"), subject: &iam.Subject{ID: "carol", TenantID: "acme"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy, rule := pep.AllowedBy(tt.ctx, tt.subject, "kv/orders", "read")
			assert.Equal(t, tt.wantPolicy, policy)
			assert.Equal(t, tt.wantRule, rule)
		})
	}
}
