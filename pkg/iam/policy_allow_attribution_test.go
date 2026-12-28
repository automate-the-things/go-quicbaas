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

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// attributingAuthorizer decides by subject: allowed subjects map to the
// policy that grants them ("" for an RBAC grant), denied subjects to the
// error that denies them.
type attributingAuthorizer struct {
	allowedBy map[string][2]string
	deniedBy  map[string]error
	asked     int
}

func (a *attributingAuthorizer) Authorize(_ context.Context, subject *Subject, _, _ string) error {
	if _, ok := a.allowedBy[subject.ID]; ok {
		return nil
	}
	if err, ok := a.deniedBy[subject.ID]; ok {
		return err
	}
	return &rbacDenialStubError{}
}

func (a *attributingAuthorizer) AllowedBy(_ context.Context, subject *Subject, _, _ string) (string, string) {
	a.asked++
	names := a.allowedBy[subject.ID]
	return names[0], names[1]
}

func TestPolicyEngine_Evaluate_NamesTheDecidingPolicy(t *testing.T) {
	authorizer := &attributingAuthorizer{
		allowedBy: map[string][2]string{
			"alice": {"policy-p", "allow-read"},
			"admin": {"", ""},
		},
		deniedBy: map[string]error{
			"mallory": &qrdbsdk.ABACPolicyDeniedError{Policy: "policy-q", Rule: "deny-all"},
		},
	}
	engine := NewPolicyEngine(PolicyEngineOptions{
		Storage:        NewMemoryStorage(),
		RBACAuthorizer: authorizer,
	})

	tests := []struct {
		name        string
		subject     string
		wantAllowed bool
		wantPolicy  string
		wantRule    string
	}{
		{name: "an allow by policy P names P", subject: "alice", wantAllowed: true, wantPolicy: "policy-p", wantRule: "allow-read"},
		{name: "a deny by policy Q names Q", subject: "mallory", wantPolicy: "policy-q", wantRule: "deny-all"},
		{name: "a default deny names no policy", subject: "bob"},
		{name: "an allow no policy grants names no policy", subject: "admin", wantAllowed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := engine.Evaluate(context.Background(), &CheckRequest{
				Subject:  Subject{ID: tt.subject, Authenticated: true},
				Resource: "data/file.txt",
				Action:   "read",
			})
			require.NoError(t, err)
			assert.Equal(t, tt.wantAllowed, resp.Allowed)
			assert.Equal(t, tt.wantPolicy, resp.MatchedPolicy)
			assert.Equal(t, tt.wantRule, resp.MatchedRule)
			assert.NotEmpty(t, resp.Reason)
		})
	}
	assert.Equal(t, 2, authorizer.asked, "only an allow asks who granted it")
}

// oneStepAuthorizer decides and attributes in one call. Its two-step
// methods answer differently, so a test can tell which path Evaluate took.
type oneStepAuthorizer struct {
	attributingAuthorizer
	oneStep int
}

func (a *oneStepAuthorizer) AuthorizeAttributed(_ context.Context, subject *Subject, _, _ string) (string, string, error) {
	a.oneStep++
	if subject.ID == "mallory" {
		return "", "", &qrdbsdk.ABACPolicyDeniedError{Policy: "policy-q", Rule: "deny-all"}
	}
	return "policy-same-set", "allow-read", nil
}

func TestPolicyEngine_Evaluate_PrefersAuthorizeAttributed(t *testing.T) {
	authorizer := &oneStepAuthorizer{attributingAuthorizer: attributingAuthorizer{
		allowedBy: map[string][2]string{"alice": {"policy-other-set", "other"}},
	}}
	engine := NewPolicyEngine(PolicyEngineOptions{
		Storage:        NewMemoryStorage(),
		RBACAuthorizer: authorizer,
	})

	resp, err := engine.Evaluate(context.Background(), &CheckRequest{
		Subject:  Subject{ID: "alice", Authenticated: true},
		Resource: "data/file.txt",
		Action:   "read",
	})
	require.NoError(t, err)
	assert.True(t, resp.Allowed)
	assert.Equal(t, "policy-same-set", resp.MatchedPolicy)
	assert.Equal(t, "allow-read", resp.MatchedRule)
	assert.Equal(t, "allowed by policy 'policy-same-set'", resp.Reason)

	resp, err = engine.Evaluate(context.Background(), &CheckRequest{
		Subject:  Subject{ID: "mallory", Authenticated: true},
		Resource: "data/file.txt",
		Action:   "read",
	})
	require.NoError(t, err)
	assert.False(t, resp.Allowed)
	assert.Equal(t, "policy-q", resp.MatchedPolicy)
	assert.Equal(t, "deny-all", resp.MatchedRule)

	assert.Equal(t, 2, authorizer.oneStep)
	assert.Zero(t, authorizer.asked, "the two-step attribution is not consulted")
}
