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
	"sync/atomic"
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

// TestTransport_PolicyCreate_UnknownRuleKeySendsNothing: a key of a rule the
// SDK does not define refuses the create with its name and no tool call is
// made, since the server could not refuse a key it never sees.
func TestTransport_PolicyCreate_UnknownRuleKeySendsNothing(t *testing.T) {
	var calls atomic.Int32
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool:   "quicbaas_iam_policy_create",
		assertArgs: func(*testing.T, map[string]interface{}) { calls.Add(1) },
		result:     map[string]interface{}{"policy": map[string]interface{}{"name": "p"}},
	})
	defer cleanup()
	create := func(extra map[string]interface{}) error {
		rule := map[string]interface{}{
			"name": "r1", "effect": 1,
			"actions":   []interface{}{map[string]interface{}{"pattern": "read"}},
			"resources": []interface{}{map[string]interface{}{"pattern": "doc/*"}},
		}
		for key, value := range extra {
			rule[key] = value
		}
		_, err := tr.Request(context.Background(), "quicbaas.IAM.Policy", "Create", map[string]interface{}{
			"tenant_id": "t1",
			"request":   map[string]interface{}{"name": "p", "rules": []interface{}{rule}},
		})
		return err
	}

	for key, extra := range map[string]map[string]interface{}{
		"when_all": {"when_all": []interface{}{map[string]interface{}{"expression": "a == 1"}}},
		"expr":     {"when": []interface{}{map[string]interface{}{"expression": "a == 1", "expr": "b == 2"}}},
		"negat":    {"actions": []interface{}{map[string]interface{}{"pattern": "read", "negat": true}}},
	} {
		err := create(extra)
		assert.True(t, errors.IsInvalidInput(err), "%s: err = %v", key, err)
		assert.ErrorContains(t, err, `"`+key+`"`)
		assert.Zero(t, calls.Load(), "%s: a refused create reached the server", key)
	}

	require.NoError(t, create(map[string]interface{}{"when": []interface{}{map[string]interface{}{"expression": "a == 1"}}}))
	assert.EqualValues(t, 1, calls.Load(), "a known rule must reach the server")
}

// TestTransport_PolicyCreate_RuleKeyInAnyLetterCase: the decoder matches a
// rule's keys in any letter case, so a field the engine cannot store is
// refused by its path however its key is written, and no tool call is made.
func TestTransport_PolicyCreate_RuleKeyInAnyLetterCase(t *testing.T) {
	var calls atomic.Int32
	var sent atomic.Value
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_iam_policy_create",
		assertArgs: func(_ *testing.T, args map[string]interface{}) {
			calls.Add(1)
			sent.Store(args)
		},
		result: map[string]interface{}{"policy": map[string]interface{}{"name": "p"}},
	})
	defer cleanup()
	create := func(extra map[string]interface{}) error {
		rule := map[string]interface{}{
			"name": "r1", "effect": 1, "priority": 3,
			"actions":   []interface{}{map[string]interface{}{"pattern": "read"}},
			"resources": []interface{}{map[string]interface{}{"pattern": "doc/*"}},
			"when":      []interface{}{map[string]interface{}{"expression": "a == 1"}},
			"unless":    []interface{}{map[string]interface{}{"expression": "b == 2"}},
		}
		for key, value := range extra {
			rule[key] = value
		}
		_, err := tr.Request(context.Background(), "quicbaas.IAM.Policy", "Create", map[string]interface{}{
			"tenant_id": "t1",
			"request":   map[string]interface{}{"name": "p", "rules": []interface{}{rule}},
		})
		return err
	}

	for _, tc := range []struct {
		name, path string
		extra      map[string]interface{}
	}{
		{"action Negate", "rules[0].actions[0].negate", map[string]interface{}{
			"actions": []interface{}{map[string]interface{}{"pattern": "read", "Negate": true}}}},
		{"resource NEGATE", "rules[0].resources[0].negate", map[string]interface{}{
			"resources": []interface{}{map[string]interface{}{"pattern": "doc/*", "NEGATE": true}}}},
		{"resource Type", "rules[0].resources[0].type", map[string]interface{}{
			"resources": []interface{}{map[string]interface{}{"pattern": "doc/*", "Type": "doc"}}}},
		{"rule Description", "rules[0].description", map[string]interface{}{"Description": "d"}},
		{"rule Subjects", "rules[0].subjects", map[string]interface{}{
			"Subjects": []interface{}{map[string]interface{}{"type": 0, "id": "u1"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			err := create(tc.extra)
			assert.True(t, errors.IsInvalidInput(err), "err = %v", err)
			assert.ErrorContains(t, err, tc.path+" cannot be sent over MCP")
			assert.Equal(t, before, calls.Load(), "a refused create reached the server")
		})
	}

	before := calls.Load()
	require.NoError(t, create(nil))
	require.Equal(t, before+1, calls.Load(), "a rule the engine can store must reach the server")
	policy, ok := sent.Load().(map[string]interface{})["policy"].(map[string]interface{})
	require.True(t, ok)
	got, err := json.Marshal(policy["rules"])
	require.NoError(t, err)
	assert.JSONEq(t, `[{"name":"r1","effect":"allow","priority":3,"actions":["read"],"resources":["doc/*"],
		"when":[{"expression":"a == 1"}],"unless":[{"expression":"b == 2"}]}]`, string(got))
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
