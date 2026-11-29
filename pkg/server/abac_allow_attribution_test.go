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
)

// liveABACDecision is an iam.RBACAuthorizer over a qrdb ABAC decorator that
// wraps the deny-all inner authorizer: the decision under test is qrdb's.
type liveABACDecision struct {
	authorizer qrdbsdk.Authorizer
}

// Authorize projects subject the way the live path does and lets qrdb decide.
func (d liveABACDecision) Authorize(ctx context.Context, subject *iam.Subject, resource, action string) error {
	return d.authorizer.Authorize(ctx, subjectToABACIdentity(subject), resource, action)
}

// prioritized returns p with its policy priority set.
func prioritized(p *iam.Policy, priority int) *iam.Policy {
	p.Metadata.Priority = priority
	return p
}

// TestPolicyEngine_Evaluate_NamesTheAllowingPolicy pins the matched policy
// and rule an allowed check reports, alongside qrdb's own decision for the
// same set: the attribution never changes Allowed.
func TestPolicyEngine_Evaluate_NamesTheAllowingPolicy(t *testing.T) {
	stored := []*iam.Policy{
		abacTestPolicy("acme-low", "acme", "alice", "kv/**", iam.EffectAllow),
		prioritized(abacTestPolicy("acme-high", "acme", "alice", "kv/orders", iam.EffectAllow), 10),
		abacTestPolicy("acme-bob", "acme", "bob", "kv/**", iam.EffectAllow),
		abacTestPolicy("acme-block-mallory", "acme", "mallory", "kv/**", iam.EffectDeny),
		abacTestPolicy("acme-mallory", "acme", "mallory", "kv/**", iam.EffectAllow),
		abacTestPolicy("platform-carol", qrdbsdk.SystemTenantID, "carol", "kv/**", iam.EffectAllow),
		abacTestPolicy("platform-bob", qrdbsdk.SystemTenantID, "bob", "kv/**", iam.EffectAllow),
		abacTestPolicy("globex-dave", "globex", "dave", "kv/**", iam.EffectAllow),
	}
	converted, err := policiesToABAC(stored, nil)
	require.NoError(t, err)
	live, err := qrdbsdk.DecorateAuthorizer(denyAllAuthorizer{}, qrdbsdk.ABACWithPolicies(converted))
	require.NoError(t, err)
	attributor := newQRDBAllowAttributor()
	attributor.store(converted)

	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:         iam.NewMemoryStorage(),
		RBACAuthorizer:  liveABACDecision{authorizer: live},
		AllowAttributor: attributor,
	})

	tests := []struct {
		name        string
		tenant      string
		subject     string
		resource    string
		wantAllowed bool
		wantPolicy  string
		wantRule    string
	}{
		{name: "the tenant's allow policy is named", tenant: "acme", subject: "alice", resource: "kv/items",
			wantAllowed: true, wantPolicy: "acme-low", wantRule: "allow-alice"},
		{name: "the higher-priority policy qrdb tries first is named", tenant: "acme", subject: "alice", resource: "kv/orders",
			wantAllowed: true, wantPolicy: "acme-high", wantRule: "allow-alice"},
		{name: "the target tenant's policy is named before a platform-wide one", tenant: "acme", subject: "bob", resource: "kv/items",
			wantAllowed: true, wantPolicy: "acme-bob", wantRule: "allow-bob"},
		{name: "a platform-wide allow is named in any tenant", tenant: "acme", subject: "carol", resource: "kv/items",
			wantAllowed: true, wantPolicy: "platform-carol", wantRule: "allow-carol"},
		{name: "another tenant's policy is never named", tenant: "acme", subject: "dave", resource: "kv/items"},
		{name: "a denial is not attributed to an allow", tenant: "acme", subject: "mallory", resource: "kv/items",
			wantPolicy: "acme-block-mallory", wantRule: "deny-mallory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := qrdbsdk.ContextWithTenant(context.Background(), tt.tenant)
			req := &iam.CheckRequest{
				Subject:  iam.Subject{ID: tt.subject, TenantID: tt.tenant, Authenticated: true},
				Action:   "read",
				Resource: tt.resource,
			}
			liveErr := live.Authorize(ctx, subjectToABACIdentity(&req.Subject), req.Resource, req.Action)
			require.Equal(t, tt.wantAllowed, liveErr == nil, "fixture: qrdb's own decision")

			got, err := engine.Evaluate(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, tt.wantAllowed, got.Allowed, "the decision is qrdb's")
			assert.Equal(t, tt.wantPolicy, got.MatchedPolicy)
			assert.Equal(t, tt.wantRule, got.MatchedRule)
		})
	}
}

// TestQRDBAllowAttributor_AttributeAllow_NoSet proves an attributor with no
// reloaded set, or a nil request, names nothing.
func TestQRDBAllowAttributor_AttributeAllow_NoSet(t *testing.T) {
	req := &iam.CheckRequest{Subject: iam.Subject{ID: "alice", TenantID: "acme"}, Action: "read", Resource: "kv/orders"}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")

	policy, rule := newQRDBAllowAttributor().AttributeAllow(ctx, req)
	assert.Empty(t, policy)
	assert.Empty(t, rule)

	stored := newQRDBAllowAttributor()
	converted, err := policiesToABAC([]*iam.Policy{abacTestPolicy("acme-alice", "acme", "alice", "kv/**", iam.EffectAllow)}, nil)
	require.NoError(t, err)
	stored.store(converted)
	policy, rule = stored.AttributeAllow(ctx, nil)
	assert.Empty(t, policy)
	assert.Empty(t, rule)

	policy, rule = stored.AttributeAllow(ctx, req)
	assert.Equal(t, "acme-alice", policy)
	assert.Equal(t, "allow-alice", rule)
}

// TestBuildAllowRuleIndex_SkipsDenyRules proves deny rules get no probe and
// policies are ordered by descending priority within their tenant.
func TestBuildAllowRuleIndex_SkipsDenyRules(t *testing.T) {
	converted, err := policiesToABAC([]*iam.Policy{
		abacTestPolicy("deny-only", "acme", "alice", "kv/**", iam.EffectDeny),
		abacTestPolicy("low", "acme", "alice", "kv/**", iam.EffectAllow),
		prioritized(abacTestPolicy("high", "acme", "alice", "kv/**", iam.EffectAllow), 5),
	}, nil)
	require.NoError(t, err)

	index := buildAllowRuleIndex(append(converted, nil))
	require.Len(t, index["acme"], 2)
	assert.Equal(t, "high", index["acme"][0].policy)
	assert.Equal(t, "low", index["acme"][1].policy)
}
