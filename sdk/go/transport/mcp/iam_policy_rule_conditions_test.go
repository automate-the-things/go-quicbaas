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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func conditionedPolicyRules() []iam.Rule {
	return []iam.Rule{
		{
			Name: "r1", Effect: iam.EffectAllow, Priority: 3,
			Actions:   []iam.ActionMatcher{{Pattern: "read"}},
			Resources: []iam.ResourceMatcher{{Pattern: "doc/*"}},
			When:      []iam.RuleCondition{{Expression: "a == 1"}},
			Unless:    []iam.RuleCondition{{Not: &iam.RuleCondition{Expression: "b == 2"}}},
		},
		{
			Name: "r2", Effect: iam.EffectDeny,
			Actions:   []iam.ActionMatcher{{Pattern: "write"}, {Pattern: "delete"}},
			Resources: []iam.ResourceMatcher{{Pattern: "doc/x"}},
		},
	}
}

// policyWriteArgs returns the tool arguments of a policy write, from the
// typed envelope the SDK client sends.
func policyWriteArgs(t *testing.T, method string, request interface{}) (map[string]interface{}, error) {
	t.Helper()
	tr, err := New(&transport.Config{Address: "http://localhost:8888"})
	require.NoError(t, err)
	return newIAMHandler(tr).transformRequest("quicbaas.IAM.Policy", method, &struct {
		TenantID string      `json:"tenant_id"`
		Request  interface{} `json:"request"`
	}{TenantID: "t1", Request: request})
}

// TestIAMHandler_PolicyCreate_SendsRulesInTheServersShape: structured rules
// reach quicbaas_iam_policy_create as the document's own spec.rules, with
// when and unless.
func TestIAMHandler_PolicyCreate_SendsRulesInTheServersShape(t *testing.T) {
	args, err := policyWriteArgs(t, "Create", &iam.CreatePolicyRequest{Name: "p", Rules: conditionedPolicyRules()})
	require.NoError(t, err)
	policy, ok := args["policy"].(map[string]interface{})
	require.True(t, ok, "args = %v", args)
	got, err := json.Marshal(policy["rules"])
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"name":"r1","effect":"allow","priority":3,"actions":["read"],"resources":["doc/*"],
		 "when":[{"expression":"a == 1"}],"unless":[{"not":{"expression":"b == 2"}}]},
		{"name":"r2","effect":"deny","actions":["write","delete"],"resources":["doc/x"]}
	]`, string(got))
}

// TestIAMHandler_PolicyWrite_RulesRefusals: what the tool cannot take is
// refused before a call, and an empty rule list beside spec_yaml is no rules.
func TestIAMHandler_PolicyWrite_RulesRefusals(t *testing.T) {
	badEffect := conditionedPolicyRules()
	badEffect[0].Effect = iam.Effect(7)
	negated := conditionedPolicyRules()
	negated[0].Actions[0].Negate = true
	for name, rules := range map[string][]iam.Rule{"unknown effect": badEffect, "action negate": negated} {
		args, err := policyWriteArgs(t, "Create", &iam.CreatePolicyRequest{Name: "p", Rules: rules})
		assert.True(t, errors.IsInvalidInput(err), "%s: err = %v", name, err)
		assert.Nil(t, args, name)
	}

	args, err := policyWriteArgs(t, "Update", map[string]interface{}{"rules": conditionedPolicyRules()})
	assert.True(t, errors.IsInvalidInput(err), "the update tool takes no rules: err = %v", err)
	assert.Nil(t, args)

	args, err = policyWriteArgs(t, "Create", map[string]interface{}{"name": "p", "spec_yaml": "rules: []", "rules": []interface{}{}})
	require.NoError(t, err)
	assert.NotContains(t, args["policy"], "rules")
}

// TestTransformMCPServerRulesToSDK_KeepsConditions: a policy read over MCP
// keeps each rule's when and unless.
func TestTransformMCPServerRulesToSDK_KeepsConditions(t *testing.T) {
	mapped := transformMCPServerRulesToSDK([]interface{}{
		map[string]interface{}{
			"name": "r1", "effect": "allow", "priority": float64(3),
			"actions": []interface{}{"read"}, "resources": []interface{}{"doc/*"},
			"when":   []interface{}{map[string]interface{}{"expression": "a == 1"}},
			"unless": []interface{}{map[string]interface{}{"not": map[string]interface{}{"expression": "b == 2"}}},
		},
	})
	data, err := json.Marshal(mapped)
	require.NoError(t, err)
	var got []iam.Rule
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, conditionedPolicyRules()[:1], got)
}
