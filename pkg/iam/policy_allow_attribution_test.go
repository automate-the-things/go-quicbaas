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
)

// fixedDecision is an RBACAuthorizer that returns err for every request.
type fixedDecision struct{ err error }

// Authorize returns the fixed decision.
func (d fixedDecision) Authorize(context.Context, *Subject, string, string) error { return d.err }

// fixedDecisionDeniedError is the denial fixedDecision returns.
type fixedDecisionDeniedError struct{}

// Error implements the error interface.
func (fixedDecisionDeniedError) Error() string { return "rbac: denied" }

// recordingAttributor names a fixed policy and rule and counts its calls.
type recordingAttributor struct {
	policy, rule string
	calls        int
}

// AttributeAllow returns the fixed names.
func (a *recordingAttributor) AttributeAllow(context.Context, *CheckRequest) (string, string) {
	a.calls++
	return a.policy, a.rule
}

// TestPolicyEngine_Evaluate_AllowAttribution pins that an allow reports the
// AllowAttributor's policy and rule, that a denial never consults it, and
// that the decision is the RBACAuthorizer's in every case.
func TestPolicyEngine_Evaluate_AllowAttribution(t *testing.T) {
	tests := []struct {
		name        string
		decision    error
		attributor  *recordingAttributor
		wantAllowed bool
		wantPolicy  string
		wantRule    string
		wantCalls   int
	}{
		{name: "an allow names the attributed policy and rule", attributor: &recordingAttributor{policy: "pep-test-policy", rule: "allow-read"},
			wantAllowed: true, wantPolicy: "pep-test-policy", wantRule: "allow-read", wantCalls: 1},
		{name: "an allow no ABAC rule decided names none", attributor: &recordingAttributor{},
			wantAllowed: true, wantCalls: 1},
		{name: "an allow with no attributor names none", wantAllowed: true},
		{name: "a denial never consults the attributor", decision: fixedDecisionDeniedError{},
			attributor: &recordingAttributor{policy: "pep-test-policy", rule: "allow-read"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := PolicyEngineOptions{Storage: NewMemoryStorage(), RBACAuthorizer: fixedDecision{err: tt.decision}}
			if tt.attributor != nil {
				opts.AllowAttributor = tt.attributor
			}
			engine := NewPolicyEngine(opts)

			got, err := engine.Evaluate(context.Background(), &CheckRequest{
				Subject:  Subject{ID: "user123", TenantID: "acme", Authenticated: true},
				Action:   "read",
				Resource: "data/file.txt",
			})
			require.NoError(t, err)
			assert.Equal(t, tt.wantAllowed, got.Allowed)
			assert.Equal(t, tt.wantPolicy, got.MatchedPolicy)
			assert.Equal(t, tt.wantRule, got.MatchedRule)
			if tt.attributor != nil {
				assert.Equal(t, tt.wantCalls, tt.attributor.calls)
			}
		})
	}
}
