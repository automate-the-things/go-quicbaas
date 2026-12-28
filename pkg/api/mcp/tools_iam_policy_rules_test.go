//go:build mcp

package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// structuredRuleArg is one structured rule as a tool call carries it, with
// the extra keys set on top.
func structuredRuleArg(extra map[string]interface{}) map[string]interface{} {
	rule := map[string]interface{}{
		"name":      "eng-read",
		"effect":    "allow",
		"priority":  float64(3),
		"actions":   []interface{}{"read"},
		"resources": []interface{}{"docs/*"},
	}
	for key, value := range extra {
		rule[key] = value
	}
	return rule
}

func expressionArgs(in ...string) []interface{} {
	out := make([]interface{}, 0, len(in))
	for _, e := range in {
		out = append(out, map[string]interface{}{"expression": e})
	}
	return out
}

// TestPolicyCreate_AcceptsStructuredRules checks that the create tool stores
// a policy given as name and rules, with its conditions, and that the create
// and get replies give the rules back whole.
func TestPolicyCreate_AcceptsStructuredRules(t *testing.T) {
	reg, storage, ctx := newStoredPolicyService(t)
	want := []iam.Rule{{
		Name: "eng-read", Effect: iam.EffectAllow, Priority: 3,
		Actions: []string{"read"}, Resources: []string{"docs/*"},
		When:   []iam.Condition{{Expression: "subject.dept == 'eng'"}},
		Unless: []iam.Condition{{Expression: "subject.suspended == true"}},
	}}

	created, err := reg.executeIAMPolicyCreate(ctx, map[string]interface{}{
		"tenant_id": "t1",
		"policy": map[string]interface{}{
			"name":        "structured",
			"description": "from rules",
			"labels":      map[string]interface{}{"team": "a"},
			"priority":    float64(7),
			"enabled":     true,
			"rules": []interface{}{structuredRuleArg(map[string]interface{}{
				"when":   expressionArgs("subject.dept == 'eng'"),
				"unless": expressionArgs("subject.suspended == true"),
			})},
		},
	})
	require.NoError(t, err)

	stored, err := storage.GetPolicy(ctx, "t1", "structured")
	require.NoError(t, err)
	assert.Equal(t, want, stored.Spec.Rules)
	assert.Equal(t, "from rules", stored.Metadata.Description)
	assert.Equal(t, map[string]string{"team": "a"}, stored.Metadata.Labels)
	assert.Equal(t, 7, stored.Metadata.Priority)
	assert.Equal(t, "t1", stored.Metadata.Tenant)

	read, err := reg.executeIAMPolicyGet(ctx, map[string]interface{}{"tenant_id": "t1", "name": "structured"})
	require.NoError(t, err)
	for name, reply := range map[string]interface{}{"create": created, "get": read} {
		var body struct {
			Policy iam.Policy `json:"policy"`
		}
		replyMap, ok := reply.(map[string]interface{})
		require.True(t, ok, "%s reply is %T", name, reply)
		require.NoError(t, parseJSONObject(replyMap, &body), name)
		assert.Equal(t, want, body.Policy.Spec.Rules, name)
	}
}

// TestPolicyCreate_StructuredRulesRefusals checks that a rule the tool cannot
// store whole refuses the create and stores nothing.
func TestPolicyCreate_StructuredRulesRefusals(t *testing.T) {
	rule := structuredRuleArg(nil)
	nested := []interface{}{map[string]interface{}{"not": map[string]interface{}{"expression": "x == 1"}}}
	for _, tc := range []struct {
		name   string
		policy map[string]interface{}
	}{
		{"rules_and_spec_yaml", map[string]interface{}{"rules": []interface{}{rule}, "spec_yaml": sdkReadDocsSpec}},
		{"no_rules", map[string]interface{}{"rules": []interface{}{}}},
		{"rules_not_a_list", map[string]interface{}{"rules": "allow"}},
		{"bad_effect", map[string]interface{}{"rules": []interface{}{structuredRuleArg(map[string]interface{}{"effect": "Allow"})}}},
		{"unknown_rule_key", map[string]interface{}{"rules": []interface{}{structuredRuleArg(map[string]interface{}{"conditions": expressionArgs("x == 1")})}}},
		{"nested_condition", map[string]interface{}{"rules": []interface{}{structuredRuleArg(map[string]interface{}{"when": nested})}}},
		{"empty_condition", map[string]interface{}{"rules": []interface{}{structuredRuleArg(map[string]interface{}{"when": expressionArgs("x == 1", "")})}}},
		{"enabled_false", map[string]interface{}{"rules": []interface{}{rule}, "enabled": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, storage, ctx := newStoredPolicyService(t)
			tc.policy["name"] = "p2"
			_, err := reg.executeIAMPolicyCreate(ctx, map[string]interface{}{"tenant_id": "t1", "policy": tc.policy})
			require.Error(t, err)
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err), "error = %v", err)
			_, getErr := storage.GetPolicy(ctx, "t1", "p2")
			assert.Error(t, getErr, "refused create stored a policy")
		})
	}
}
