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

package embedded

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

func conditionedEmbeddedRule(name string) iamsdk.Rule {
	return iamsdk.Rule{
		Name:      name,
		Effect:    iamsdk.EffectAllow,
		Actions:   []iamsdk.ActionMatcher{{Pattern: "read"}},
		Resources: []iamsdk.ResourceMatcher{{Pattern: "doc/*"}},
		When:      []iamsdk.RuleCondition{{Expression: "a == 1"}, {Expression: "b == 2"}},
		Unless:    []iamsdk.RuleCondition{{Expression: "c == 3"}},
	}
}

// TestHandleIAMPolicy_StructuredRuleConditions: a structured rule's when and
// unless reach the engine on create and update and read back whole.
func TestHandleIAMPolicy_StructuredRuleConditions(t *testing.T) {
	ctx := context.Background()
	svc := newPolicyStoreTestService(t)
	check := func(step string, reply interface{}, rule iamsdk.Rule) {
		t.Helper()
		stored, err := svc.policy.GetPolicy(ctx, policyConditionsTenant, "p1")
		require.NoError(t, err, step)
		require.Len(t, stored.Spec.Rules, 1, step)
		assert.Equal(t, []iam.Condition{{Expression: "a == 1"}, {Expression: "b == 2"}}, stored.Spec.Rules[0].When, step)
		assert.Equal(t, []iam.Condition{{Expression: "c == 3"}}, stored.Spec.Rules[0].Unless, step)
		assert.Equal(t, []iamsdk.Rule{rule}, reply.(*iamsdk.Policy).Rules, step)
	}

	rule := conditionedEmbeddedRule("r1")
	created, err := handleIAMPolicyCreate(ctx, svc, &policyCreateEnvelope{
		TenantID: policyConditionsTenant,
		Request:  &iamsdk.CreatePolicyRequest{Name: "p1", Rules: []iamsdk.Rule{rule}},
	})
	require.NoError(t, err)
	check("create", created, rule)

	rule = conditionedEmbeddedRule("r2")
	updated, err := handleIAMPolicyUpdate(ctx, svc, &policyUpdateEnvelope{
		TenantID: policyConditionsTenant, PolicyName: "p1",
		Request: &iamsdk.UpdatePolicyRequest{Rules: []iamsdk.Rule{rule}},
	})
	require.NoError(t, err)
	check("update", updated, rule)
}

// TestHandleIAMPolicyCreate_ConditionThatCannotBeCarried: a nested condition
// and one that sets nothing refuse the create and nothing is stored.
func TestHandleIAMPolicyCreate_ConditionThatCannotBeCarried(t *testing.T) {
	leaf := iamsdk.RuleCondition{Expression: "x == 1"}
	for name, condition := range map[string]iamsdk.RuleCondition{
		"and":   {And: []iamsdk.RuleCondition{leaf}},
		"or":    {Or: []iamsdk.RuleCondition{leaf}},
		"not":   {Not: &leaf},
		"empty": {},
		"blank": {Expression: "  "},
	} {
		for _, field := range []string{"when", "unless"} {
			t.Run(name+"_"+field, func(t *testing.T) {
				svc := newPolicyStoreTestService(t)
				rule := conditionedEmbeddedRule("r1")
				if field == "when" {
					rule.When = append(rule.When, condition)
				} else {
					rule.Unless = append(rule.Unless, condition)
				}
				err := createPolicyViaEmbedded(t, svc, &iamsdk.CreatePolicyRequest{Name: "p1", Rules: []iamsdk.Rule{rule}})
				require.Error(t, err)
				assertPolicyNotStored(t, svc, "p1")
			})
		}
	}
}

// TestUnsupportedPolicyFieldError_NestedCondition: the text for a nested
// condition does not send the caller to spec_yaml, which refuses it too; the
// text for another field still does.
func TestUnsupportedPolicyFieldError_NestedCondition(t *testing.T) {
	for field, want := range map[string]string{
		"rules[0].when[1].and":  "nested conditions are not supported",
		"rules[0].unless[0].or": "nested conditions are not supported",
		"rules[2].when[0].not":  "nested conditions are not supported",
		"rules[0].subjects":     "describe the policy in spec_yaml instead",
		"rules[0].conditions":   "describe the policy in spec_yaml instead",
	} {
		err := &UnsupportedPolicyFieldError{Service: "quicbaas.IAM.Policy", Method: "Create", Field: field}
		assert.Equal(t, "embedded: quicbaas.IAM.Policy.Create: "+field+" is not supported; "+want, err.Error())
	}
}

// TestHandleIAMPolicy_NestedConditionIsNeverFollowed: a nested condition is
// refused by its path on create and update, also one that points back to
// itself, and the store keeps what it held.
func TestHandleIAMPolicy_NestedConditionIsNeverFollowed(t *testing.T) {
	ctx := context.Background()
	leaf := iamsdk.RuleCondition{Expression: "x == 1"}
	notCycle := iamsdk.RuleCondition{}
	notCycle.Not = &notCycle
	andCycle := iamsdk.RuleCondition{And: make([]iamsdk.RuleCondition, 1)}
	andCycle.And[0] = andCycle
	orCycle := iamsdk.RuleCondition{Or: make([]iamsdk.RuleCondition, 1)}
	orCycle.Or[0] = orCycle

	for _, tc := range []struct {
		name, key string
		condition iamsdk.RuleCondition
	}{
		{"and", "and", iamsdk.RuleCondition{And: []iamsdk.RuleCondition{leaf}}},
		{"or", "or", iamsdk.RuleCondition{Or: []iamsdk.RuleCondition{leaf}}},
		{"not", "not", iamsdk.RuleCondition{Not: &leaf}},
		{"and_cycle", "and", andCycle},
		{"or_cycle", "or", orCycle},
		{"not_cycle", "not", notCycle},
	} {
		for _, list := range []string{"when", "unless"} {
			t.Run(tc.name+"_"+list, func(t *testing.T) {
				svc := newPolicyStoreTestService(t)
				rule := conditionedEmbeddedRule("nested")
				if list == "when" {
					rule.When = []iamsdk.RuleCondition{leaf, tc.condition}
				} else {
					rule.Unless = []iamsdk.RuleCondition{leaf, tc.condition}
				}
				requireRefused := func(step string, err error) {
					t.Helper()
					var refused *UnsupportedPolicyFieldError
					require.ErrorAs(t, err, &refused, step)
					assert.Equal(t, "rules[0]."+list+"[1]."+tc.key, refused.Field, step)
					assert.ErrorContains(t, err, "nested conditions are not supported", step)
					assert.NotContains(t, err.Error(), "spec_yaml", step)
				}

				_, err := handleIAMPolicyCreate(ctx, svc, &policyCreateEnvelope{
					TenantID: policyConditionsTenant,
					Request:  &iamsdk.CreatePolicyRequest{Name: "p1", Rules: []iamsdk.Rule{rule}},
				})
				requireRefused("create", err)
				assertPolicyNotStored(t, svc, "p1")

				require.NoError(t, createPolicyViaEmbedded(t, svc, &iamsdk.CreatePolicyRequest{
					Name: "p1", Rules: []iamsdk.Rule{conditionedEmbeddedRule("kept")},
				}))
				_, err = handleIAMPolicyUpdate(ctx, svc, &policyUpdateEnvelope{
					TenantID: policyConditionsTenant, PolicyName: "p1",
					Request: &iamsdk.UpdatePolicyRequest{Rules: []iamsdk.Rule{rule}},
				})
				requireRefused("update", err)
				stored, err := svc.policy.GetPolicy(ctx, policyConditionsTenant, "p1")
				require.NoError(t, err)
				require.Len(t, stored.Spec.Rules, 1)
				assert.Equal(t, "kept", stored.Spec.Rules[0].Name)
			})
		}
	}
}
