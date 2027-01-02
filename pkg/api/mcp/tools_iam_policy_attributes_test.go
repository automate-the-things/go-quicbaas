//go:build mcp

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

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// departmentAuthorizer allows only a subject whose department attribute is
// engineering.
type departmentAuthorizer struct{}

func (departmentAuthorizer) Authorize(_ context.Context, subject *iam.Subject, resource, action string) error {
	if subject.Attributes["department"] == "engineering" {
		return nil
	}
	return &mixedBatchDenialError{subject: subject.ID, action: action, resource: resource}
}

// attributePolicyRegistry returns a registry whose policy test tool is decided
// by a real policy engine over departmentAuthorizer, that engine, and the
// count of decisions the service was asked for.
func attributePolicyRegistry(t *testing.T) (*ToolRegistry, *iam.PolicyEngine, *int) {
	t.Helper()
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: departmentAuthorizer{},
	})
	decisions := 0
	svc := &mockIAMService{testPolicyFunc: func(ctx context.Context, req *service.TestPolicyRequest) (*service.TestPolicyResponse, error) {
		decisions++
		resp, err := engine.Evaluate(ctx, req.Check)
		if err != nil {
			return nil, err
		}
		return &service.TestPolicyResponse{Allowed: resp.Allowed, Reason: resp.Reason}, nil
	}}
	return newIAMTestRegistry(svc), engine, &decisions
}

// TestPolicySimulate_AttributesDecide proves the tool decides for the whole
// subject: the answer equals the engine's for the same JSON request, which is
// how the REST handler reads it.
func TestPolicySimulate_AttributesDecide(t *testing.T) {
	tests := []struct {
		name    string
		subject string
		allowed bool
	}{
		{"matching attribute", `{"id":"alice","attributes":{"department":"engineering","site":"north"}}`, true},
		{"other attribute value", `{"id":"alice","attributes":{"department":"sales"}}`, false},
		{"empty attributes", `{"id":"alice","attributes":{}}`, false},
		{"null attributes", `{"id":"alice","attributes":null}`, false},
		{"no attributes", `{"id":"alice"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg, engine, _ := attributePolicyRegistry(t)
			ctx := tenantctx.WithTenant(context.Background(), "t1")

			raw := `{"tenant_id":"t1","action":"read","resource":"kv/orders","subject":` + tt.subject + `}`
			var args map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(raw), &args))
			result, err := reg.executeIAMPolicyTest(ctx, args)
			require.NoError(t, err)
			reply, ok := result.(map[string]interface{})
			require.True(t, ok)

			var check iam.CheckRequest
			require.NoError(t, json.Unmarshal([]byte(raw), &check))
			direct, err := engine.Evaluate(ctx, &check)
			require.NoError(t, err)

			require.Equal(t, tt.allowed, direct.Allowed)
			require.Equal(t, tt.allowed, reply["allowed"])
		})
	}
}

// TestPolicySimulate_RefusesUnusableAttributes proves an attribute the
// decision cannot read is refused before a decision is asked for.
func TestPolicySimulate_RefusesUnusableAttributes(t *testing.T) {
	tests := map[string]interface{}{
		"number":        map[string]interface{}{"level": float64(7)},
		"boolean":       map[string]interface{}{"department": "engineering", "active": true},
		"null value":    map[string]interface{}{"department": nil},
		"list":          map[string]interface{}{"department": []interface{}{"engineering"}},
		"not an object": "department=engineering",
	}
	for name, attributes := range tests {
		t.Run(name, func(t *testing.T) {
			reg, _, decisions := attributePolicyRegistry(t)
			_, err := reg.executeIAMPolicyTest(tenantctx.WithTenant(context.Background(), "t1"), map[string]interface{}{
				"tenant_id": "t1", "action": "read", "resource": "kv/orders",
				"subject": map[string]interface{}{"id": "alice", "attributes": attributes},
			})
			require.Error(t, err)
			require.True(t, dberrors.Is(err, dberrors.ErrInvalidInput), "want invalid input, got %v", err)
			require.Zero(t, *decisions)
		})
	}
}
