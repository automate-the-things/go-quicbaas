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

package grpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// conditionedProtoRule is one structured rule with the given conditions.
func conditionedProtoRule(when, unless []*iampb.PolicyCondition) *iampb.PolicyRule {
	return &iampb.PolicyRule{
		Name: "eng-read", Effect: "allow", Priority: 3,
		Actions: []string{"read"}, Resources: []string{"docs/*"},
		When: when, Unless: unless,
	}
}

func expressions(in ...string) []*iampb.PolicyCondition {
	out := make([]*iampb.PolicyCondition, 0, len(in))
	for _, e := range in {
		out = append(out, &iampb.PolicyCondition{Expression: e})
	}
	return out
}

// TestCreatePolicy_RuleConditionsReachTheEngine checks that a structured
// rule's when and unless conditions are stored, read back whole, and kept by
// an update that sends them.
func TestCreatePolicy_RuleConditionsReachTheEngine(t *testing.T) {
	t.Parallel()
	server := newPolicyGRPCStack(t, "base")
	ctx := callerContext(updatePolicyTenant)
	want := []iam.Rule{{
		Name: "eng-read", Effect: iam.EffectAllow, Priority: 3,
		Actions: []string{"read"}, Resources: []string{"docs/*"},
		When:   []iam.Condition{{Expression: "subject.dept == 'eng'"}, {Expression: "subject.level > 2"}},
		Unless: []iam.Condition{{Expression: "subject.suspended == true"}},
	}}

	_, err := server.CreatePolicy(ctx, &iampb.CreatePolicyRequest{
		TenantId: updatePolicyTenant,
		Name:     "conditioned",
		Rules: []*iampb.PolicyRule{conditionedProtoRule(
			expressions("subject.dept == 'eng'", "subject.level > 2"),
			expressions("subject.suspended == true"),
		)},
	})
	require.NoError(t, err)
	_, stored := storedPolicy(t, server, "conditioned")
	assert.Equal(t, want, stored.Spec.Rules)

	_, err = server.UpdatePolicy(ctx, &iampb.UpdatePolicyRequest{
		TenantId:   updatePolicyTenant,
		PolicyName: "conditioned",
		Rules:      []*iampb.PolicyRule{conditionedProtoRule(expressions("subject.dept == 'ops'"), nil)},
	})
	require.NoError(t, err)
	_, stored = storedPolicy(t, server, "conditioned")
	require.Len(t, stored.Spec.Rules, 1)
	assert.Equal(t, []iam.Condition{{Expression: "subject.dept == 'ops'"}}, stored.Spec.Rules[0].When)
	assert.Empty(t, stored.Spec.Rules[0].Unless)
}

// TestCreatePolicy_RefusesAConditionItCannotCarry checks that a condition the
// engine cannot store, or one that says nothing, refuses the whole create: a
// rule stored without its condition would permit more than its author wrote.
func TestCreatePolicy_RefusesAConditionItCannotCarry(t *testing.T) {
	t.Parallel()
	server := newPolicyGRPCStack(t, "base")
	ctx := callerContext(updatePolicyTenant)
	leaf := &iampb.PolicyCondition{Expression: "x == 1"}
	tests := []struct {
		name string
		rule *iampb.PolicyRule
	}{
		{"and", conditionedProtoRule([]*iampb.PolicyCondition{{And: []*iampb.PolicyCondition{leaf}}}, nil)},
		{"or", conditionedProtoRule([]*iampb.PolicyCondition{{Or: []*iampb.PolicyCondition{leaf}}}, nil)},
		{"not", conditionedProtoRule(nil, []*iampb.PolicyCondition{{Not: leaf}})},
		{"nested beside an expression", conditionedProtoRule([]*iampb.PolicyCondition{{Expression: "x == 1", Not: leaf}}, nil)},
		{"empty when", conditionedProtoRule([]*iampb.PolicyCondition{leaf, {}}, nil)},
		{"blank unless", conditionedProtoRule(nil, []*iampb.PolicyCondition{{Expression: "  "}})},
	}
	for i, tc := range tests {
		name := "refused-" + string(rune('a'+i))
		_, err := server.CreatePolicy(ctx, &iampb.CreatePolicyRequest{
			TenantId: updatePolicyTenant, Name: name, Rules: []*iampb.PolicyRule{tc.rule},
		})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", tc.name, err)
		_, err = server.GetPolicy(ctx, &iampb.GetPolicyRequest{TenantId: updatePolicyTenant, PolicyName: name})
		assert.Equal(t, codes.NotFound, status.Code(err), "%s: a refused create stored a policy", tc.name)
	}
}

// TestCreatePolicy_EnabledAbsentIsNotFalse checks that enabled has presence:
// an absent value stores a policy in force, as over REST, and an explicit
// false, which the engine cannot store, is refused and stores nothing.
func TestCreatePolicy_EnabledAbsentIsNotFalse(t *testing.T) {
	t.Parallel()
	server := newPolicyGRPCStack(t, "base")
	ctx := callerContext(updatePolicyTenant)
	spec := []byte("rules:\n  - name: x\n    effect: allow\n    actions: [\"read\"]\n    resources: [\"/*\"]\n")
	tests := []struct {
		name    string
		enabled *bool
		want    codes.Code
	}{
		{"absent", nil, codes.OK},
		{"true", proto.Bool(true), codes.OK},
		{"false", proto.Bool(false), codes.InvalidArgument},
	}
	for _, tc := range tests {
		for form, req := range map[string]*iampb.CreatePolicyRequest{
			"rules": {Rules: twoProtoRules()},
			"spec":  {SpecYaml: spec},
		} {
			req.TenantId = updatePolicyTenant
			req.Name = "enabled-" + tc.name + "-" + form
			req.Enabled = tc.enabled
			_, err := server.CreatePolicy(ctx, req)
			assert.Equal(t, tc.want, status.Code(err), "%s: %v", req.Name, err)
			wantGet := codes.OK
			if tc.want != codes.OK {
				assert.Contains(t, status.Convert(err).Message(), "enabled")
				wantGet = codes.NotFound
			}
			_, err = server.GetPolicy(ctx, &iampb.GetPolicyRequest{TenantId: updatePolicyTenant, PolicyName: req.Name})
			assert.Equal(t, wantGet, status.Code(err), "%s: %v", req.Name, err)
		}
	}
}
