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
