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
	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenant)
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
