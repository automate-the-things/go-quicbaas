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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/abac"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// attributionPolicy returns a qrdb ABAC policy in tenantID whose single rule
// applies effect to action on resource for every authenticated subject.
func attributionPolicy(name, tenantID, ruleName string, effect abac.Effect, resource, action string) *abac.Policy {
	return &abac.Policy{
		APIVersion: "v1", Kind: abac.PolicyKind,
		Metadata: abac.PolicyMetadata{Name: name, Tenant: tenantID},
		Spec: abac.PolicySpec{
			Subjects: abac.SubjectSelector{Any: true},
			Rules: []abac.Rule{{
				Name: ruleName, Effect: effect,
				Actions: []string{action}, Resources: []string{resource},
			}},
		},
	}
}

// TestPolicyEngine_Evaluate_NamesTheDenyingPolicy proves Evaluate reports
// the policy and rule qrdb's ABAC decorator names on an explicit deny, and
// names none for a denial no ABAC rule decided. The decision is qrdb's in
// every case; only the attribution is under test.
func TestPolicyEngine_Evaluate_NamesTheDenyingPolicy(t *testing.T) {
	decorated, err := abac.Decorate(
		rbac.New(&pepTestRoleServicer{perms: map[string][]permission.Permission{}}),
		abac.WithLiveReload())
	require.NoError(t, err)
	reloader, ok := decorated.(abac.PolicyReloader)
	require.True(t, ok, "abac.WithLiveReload must return a reloadable decorator")
	require.NoError(t, reloader.Reload([]*abac.Policy{
		attributionPolicy("tenant-a-allow", "tenant-a", "allow-read", abac.EffectAllow, "data/**", "read"),
		attributionPolicy("tenant-a-allow-all", "tenant-a", "allow-all", abac.EffectAllow, "**", "*"),
		attributionPolicy("tenant-a-deny-secret", "tenant-a", "deny-secret", abac.EffectDeny, "secret/**", "*"),
		attributionPolicy("tenant-b-deny", "tenant-b", "deny-read", abac.EffectDeny, "data/**", "read"),
	}))

	engine := NewPolicyEngine(PolicyEngineOptions{
		Storage:        NewMemoryStorage(),
		RBACAuthorizer: &qrdbBackedRBACAuthorizer{inner: decorated},
	})

	tests := []struct {
		name        string
		tenantID    string
		resource    string
		action      string
		wantAllowed bool
		wantPolicy  string
		wantRule    string
	}{
		{
			name:     "deny overrides an allow in another policy of the tenant",
			tenantID: "tenant-a", resource: "secret/password.txt", action: "read",
			wantPolicy: "tenant-a-deny-secret", wantRule: "deny-secret",
		},
		{
			name:     "the tenant's own deny policy decides",
			tenantID: "tenant-b", resource: "data/file.txt", action: "read",
			wantPolicy: "tenant-b-deny", wantRule: "deny-read",
		},
		{
			name:     "another tenant's deny policy does not apply",
			tenantID: "tenant-a", resource: "data/file.txt", action: "read",
			wantAllowed: true,
		},
		{
			name:     "a denial no ABAC rule decided names no policy",
			tenantID: "tenant-b", resource: "other/file.txt", action: "read",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tenant.WithTenantID(context.Background(), tt.tenantID)
			resp, err := engine.Evaluate(ctx, &CheckRequest{
				Subject:  Subject{ID: "user-" + tt.tenantID, TenantID: tt.tenantID, Authenticated: true},
				Resource: tt.resource,
				Action:   tt.action,
			})
			require.NoError(t, err)
			assert.Equal(t, tt.wantAllowed, resp.Allowed)
			if tt.wantAllowed {
				return
			}
			assert.Equal(t, tt.wantPolicy, resp.MatchedPolicy)
			assert.Equal(t, tt.wantRule, resp.MatchedRule)
			assert.NotEmpty(t, resp.Reason)
		})
	}
}

// wrappingDenialError wraps an authorizer error the way a decorating layer
// between Evaluate and qrdb's decorator may.
type wrappingDenialError struct {
	err error
}

// Error implements the error interface.
func (e *wrappingDenialError) Error() string { return "wrapped: " + e.err.Error() }

// Unwrap returns the wrapped error.
func (e *wrappingDenialError) Unwrap() error { return e.err }

// errorAuthorizer is an RBACAuthorizer that refuses every request with err.
type errorAuthorizer struct {
	err error
}

// Authorize returns the configured error.
func (a errorAuthorizer) Authorize(_ context.Context, _ *Subject, _, _ string) error {
	return a.err
}

// TestDeniedCheckResponse covers the attribution of each denial shape: a
// policy denial (bare or wrapped) names its policy and rule, and any other
// error names none. Every shape is a denial.
func TestDeniedCheckResponse(t *testing.T) {
	policyDenial := &qrdbsdk.ABACPolicyDeniedError{
		Policy: "high-priority-deny", Rule: "deny-secret",
		Subject: "user123", Resource: "secret/password.txt", Action: "read", TenantID: "tenant-a",
	}
	tests := []struct {
		name       string
		err        error
		wantPolicy string
		wantRule   string
	}{
		{name: "policy denial", err: policyDenial, wantPolicy: "high-priority-deny", wantRule: "deny-secret"},
		{name: "wrapped policy denial", err: &wrappingDenialError{err: policyDenial}, wantPolicy: "high-priority-deny", wantRule: "deny-secret"},
		{name: "non-policy denial", err: &rbacDenialStubError{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := NewPolicyEngine(PolicyEngineOptions{
				Storage:        NewMemoryStorage(),
				RBACAuthorizer: errorAuthorizer{err: tt.err},
			})
			resp, err := engine.Evaluate(context.Background(), &CheckRequest{
				Subject:  Subject{ID: "user123", TenantID: "tenant-a"},
				Resource: "secret/password.txt",
				Action:   "read",
			})
			require.NoError(t, err)
			assert.False(t, resp.Allowed, "an authorizer error must always deny")
			assert.Equal(t, tt.wantPolicy, resp.MatchedPolicy)
			assert.Equal(t, tt.wantRule, resp.MatchedRule)
			assert.Equal(t, "denied: "+tt.err.Error(), resp.Reason)
		})
	}
}

// rbacDenialStubError is a denial that names no policy.
type rbacDenialStubError struct{}

// Error implements the error interface.
func (e *rbacDenialStubError) Error() string { return "rbac: permission denied" }
