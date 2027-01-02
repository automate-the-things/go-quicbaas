//go:build mcp

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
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

// policyDocumentArg is a full policy document p1 of tenant t1 as a tool call
// carries it, with the extra keys set on its one rule.
func policyDocumentArg(ruleExtra map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"apiVersion": "iam.quicbaas.io/v1",
		"kind":       "Policy",
		"metadata":   map[string]interface{}{"name": "p1", "tenant": "t1"},
		"spec": map[string]interface{}{
			"subjects": map[string]interface{}{"authenticated": true},
			"rules":    []interface{}{structuredRuleArg(ruleExtra)},
		},
	}
}

// emptyPolicyService returns a registry over an engine-backed policy store
// that holds nothing, and a check that it still holds nothing.
func emptyPolicyService(t *testing.T) (*ToolRegistry, context.Context, func()) {
	t.Helper()
	iamSvc, storage := newEnginePolicyService()
	ctx := tenantctx.WithTenant(context.Background(), "t1")
	return newIAMTestRegistry(iamSvc), ctx, func() {
		t.Helper()
		stored, err := storage.ListPolicies(ctx, "t1", iam.ListOptions{})
		require.NoError(t, err)
		assert.Empty(t, stored, "a refused create stored a policy")
	}
}

// TestPolicyDocument_RefusedWhenNotWhole checks that a full document with a
// key the engine's policy does not define, at any level, an enabled other
// than true, or an empty condition is refused by create, update and validate,
// with the key's name, and that nothing is stored.
func TestPolicyDocument_RefusedWhenNotWhole(t *testing.T) {
	section := func(name string) func(map[string]interface{}) map[string]interface{} {
		return func(doc map[string]interface{}) map[string]interface{} {
			return doc[name].(map[string]interface{})
		}
	}
	top := func(doc map[string]interface{}) map[string]interface{} { return doc }
	subjects := func(doc map[string]interface{}) map[string]interface{} {
		return section("subjects")(section("spec")(doc))
	}
	for _, tc := range []struct {
		name   string
		rule   map[string]interface{}
		target func(map[string]interface{}) map[string]interface{}
		key    string
		value  interface{}
		want   string
	}{
		{name: "unknown_rule_key", rule: map[string]interface{}{"when_all": expressionArgs("x == 1")}, want: "when_all"},
		{name: "unknown_condition_key", rule: map[string]interface{}{"when": []interface{}{
			map[string]interface{}{"expression": "x == 1", "nott": true}}}, want: "nott"},
		{name: "empty_when", rule: map[string]interface{}{"when": expressionArgs("x == 1", " ")}, want: "policy.spec.rules[0].when[1].expression"},
		{name: "empty_unless", rule: map[string]interface{}{"unless": expressionArgs("")}, want: "policy.spec.rules[0].unless[0].expression"},
		{name: "unknown_top_level_key", target: top, key: "conditions", value: expressionArgs("x == 1"), want: "conditions"},
		{name: "unknown_metadata_key", target: section("metadata"), key: "prio", value: float64(1), want: "prio"},
		{name: "unknown_spec_key", target: section("spec"), key: "subject", value: map[string]interface{}{}, want: "subject"},
		{name: "unknown_subjects_key", target: subjects, key: "user", value: []interface{}{"u1"}, want: "user"},
		{name: "spec_enabled", target: section("spec"), key: "enabled", value: false, want: "enabled"},
		{name: "enabled_false", target: top, key: "enabled", value: false, want: "policy.enabled"},
		{name: "enabled_text", target: top, key: "enabled", value: "true", want: "policy.enabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := policyDocumentArg(tc.rule)
			if tc.target != nil {
				tc.target(doc)[tc.key] = tc.value
			}
			args := map[string]interface{}{"tenant_id": "t1", "name": "p1", "policy": doc}
			check := func(tool string, err error) {
				t.Helper()
				require.Error(t, err, tool)
				assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err), "%s: error = %v", tool, err)
				assert.Contains(t, err.Error(), tc.want, tool)
			}

			reg, ctx, requireEmpty := emptyPolicyService(t)
			_, err := reg.executeIAMPolicyCreate(ctx, args)
			check("create", err)
			requireEmpty()
			_, err = reg.executeIAMPolicyValidate(ctx, args)
			check("validate", err)

			reg, storage, ctx := newStoredPolicyService(t)
			_, err = reg.executeIAMPolicyUpdate(ctx, args)
			check("update", err)
			stored, err := storage.GetPolicy(ctx, "t1", "p1")
			require.NoError(t, err)
			require.Len(t, stored.Spec.Rules, 1)
			assert.NotEqual(t, "eng-read", stored.Spec.Rules[0].Name, "a refused update changed the store")
		})
	}
}

// TestPolicyDocument_StoredWhole checks that a full document with conditions
// and an enabled that is true is stored as it was written.
func TestPolicyDocument_StoredWhole(t *testing.T) {
	iamSvc, storage := newEnginePolicyService()
	ctx := tenantctx.WithTenant(context.Background(), "t1")
	doc := policyDocumentArg(map[string]interface{}{
		"when":   expressionArgs("subject.dept == 'eng'"),
		"unless": expressionArgs("subject.suspended == true"),
	})
	doc["enabled"] = true
	_, err := newIAMTestRegistry(iamSvc).executeIAMPolicyCreate(ctx, map[string]interface{}{"tenant_id": "t1", "policy": doc})
	require.NoError(t, err)
	stored, err := storage.GetPolicy(ctx, "t1", "p1")
	require.NoError(t, err)
	assert.True(t, stored.Spec.Subjects.Authenticated)
	require.Len(t, stored.Spec.Rules, 1)
	assert.Equal(t, []iam.Condition{{Expression: "subject.dept == 'eng'"}}, stored.Spec.Rules[0].When)
	assert.Equal(t, []iam.Condition{{Expression: "subject.suspended == true"}}, stored.Spec.Rules[0].Unless)
}

// TestPolicyWrite_PriorityIsNeverChanged checks that a priority that is not a
// whole number refuses the write on every path that reads it, instead of
// storing another priority, and that an absent one stays 0.
func TestPolicyWrite_PriorityIsNeverChanged(t *testing.T) {
	bodies := map[string]func() map[string]interface{}{
		"rules": func() map[string]interface{} {
			return map[string]interface{}{"name": "p1", "rules": []interface{}{structuredRuleArg(nil)}}
		},
		"spec_yaml": func() map[string]interface{} {
			return map[string]interface{}{"name": "p1", "spec_yaml": sdkReadDocsSpec}
		},
	}
	for name, priority := range map[string]interface{}{
		"fraction": 7.5, "text": "high", "empty_text": "", "bool": true,
	} {
		for form, body := range bodies {
			t.Run("create_"+form+"_"+name, func(t *testing.T) {
				reg, ctx, requireEmpty := emptyPolicyService(t)
				policy := body()
				policy["priority"] = priority
				_, err := reg.executeIAMPolicyCreate(ctx, map[string]interface{}{"tenant_id": "t1", "policy": policy})
				require.Error(t, err)
				assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err), "error = %v", err)
				requireEmpty()
			})
		}
		t.Run("update_"+name, func(t *testing.T) {
			reg, storage, ctx := newStoredPolicyService(t)
			_, err := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
				"tenant_id": "t1", "name": "p1",
				"policy": map[string]interface{}{"description": "new", "priority": priority},
			})
			require.Error(t, err)
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err), "error = %v", err)
			stored, err := storage.GetPolicy(ctx, "t1", "p1")
			require.NoError(t, err)
			assert.Equal(t, "old", stored.Metadata.Description, "a refused update changed the store")
		})
	}
	for form, body := range bodies {
		t.Run("absent_"+form, func(t *testing.T) {
			iamSvc, storage := newEnginePolicyService()
			ctx := tenantctx.WithTenant(context.Background(), "t1")
			_, err := newIAMTestRegistry(iamSvc).executeIAMPolicyCreate(ctx, map[string]interface{}{"tenant_id": "t1", "policy": body()})
			require.NoError(t, err)
			stored, err := storage.GetPolicy(ctx, "t1", "p1")
			require.NoError(t, err)
			assert.Zero(t, stored.Metadata.Priority)
		})
	}
}
