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
	"context"
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// conditionedSDKRules is one rule with each condition form the document has.
func conditionedSDKRules() []iam.Rule {
	return []iam.Rule{{
		Name:      "r1",
		Effect:    iam.EffectAllow,
		Actions:   []iam.ActionMatcher{{Pattern: "read"}},
		Resources: []iam.ResourceMatcher{{Pattern: "doc/*"}},
		When:      []iam.RuleCondition{{Expression: "a == 1"}, {Expression: "b == 2"}},
		Unless: []iam.RuleCondition{{
			Expression: "c == 3",
			And:        []iam.RuleCondition{{Expression: "d == 4"}},
			Or:         []iam.RuleCondition{{Expression: "e == 5"}},
			Not:        &iam.RuleCondition{Expression: "f == 6"},
		}},
	}}
}

// TestIAMHandler_PolicyWrite_SendsRuleConditions: create and update send a
// rule's when and unless whole. A nested condition is sent too, so the server
// refuses it instead of storing the rule without it.
func TestIAMHandler_PolicyWrite_SendsRuleConditions(t *testing.T) {
	t.Parallel()
	want := &iampb.PolicyRule{
		Name: "r1", Effect: "allow", Actions: []string{"read"}, Resources: []string{"doc/*"},
		When: []*iampb.PolicyCondition{{Expression: "a == 1"}, {Expression: "b == 2"}},
		Unless: []*iampb.PolicyCondition{{
			Expression: "c == 3",
			And:        []*iampb.PolicyCondition{{Expression: "d == 4"}},
			Or:         []*iampb.PolicyCondition{{Expression: "e == 5"}},
			Not:        &iampb.PolicyCondition{Expression: "f == 6"},
		}},
	}
	h := &iamHandler{}
	client := &recordingPolicyClient{}
	create := map[string]interface{}{"tenant_id": "t1", "request": &iam.CreatePolicyRequest{Name: "p", Rules: conditionedSDKRules()}}
	if _, err := h.handleCreatePolicy(context.Background(), client, create); err != nil {
		t.Fatalf("handleCreatePolicy() = %v, want nil", err)
	}
	update := policyRequest(map[string]interface{}{"rules": conditionedSDKRules()})
	if _, err := h.handleUpdatePolicy(context.Background(), client, update); err != nil {
		t.Fatalf("handleUpdatePolicy() = %v, want nil", err)
	}
	if len(client.created) != 1 || len(client.updated) != 1 {
		t.Fatalf("requests = %d create, %d update, want one of each", len(client.created), len(client.updated))
	}
	for name, got := range map[string][]*iampb.PolicyRule{
		"create": client.created[0].GetRules(),
		"update": client.updated[0].GetRules(),
	} {
		if len(got) != 1 || !proto.Equal(got[0], want) {
			t.Errorf("%s rules = %v, want %v", name, got, want)
		}
	}
}

// TestIAMHandler_CreatePolicy_SendsEnabledOnlyWhenSet: an enabled the request
// carries reaches the server, and one it does not carry stays absent there.
func TestIAMHandler_CreatePolicy_SendsEnabledOnlyWhenSet(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		enabled bool
		want    *bool
	}{
		"set":    {true, proto.Bool(true)},
		"absent": {false, nil},
	} {
		h := &iamHandler{}
		client := &recordingPolicyClient{}
		req := map[string]interface{}{"tenant_id": "t1", "request": &iam.CreatePolicyRequest{
			Name: "p", Enabled: tc.enabled, Rules: plainSDKRules(),
		}}
		if _, err := h.handleCreatePolicy(context.Background(), client, req); err != nil {
			t.Fatalf("%s: handleCreatePolicy() = %v, want nil", name, err)
		}
		if got := client.created[0].Enabled; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: enabled = %v, want %v", name, got, tc.want)
		}
	}
}

// TestStructuredPolicyResponseKeepsConditions: a policy read over gRPC keeps
// each rule's when and unless.
func TestStructuredPolicyResponseKeepsConditions(t *testing.T) {
	t.Parallel()
	spec := []byte(`spec:
  rules:
    - name: r1
      effect: allow
      actions: ["read"]
      resources: ["doc/*"]
      when:
        - expression: "a == 1"
        - expression: "b == 2"
      unless:
        - expression: "c == 3"
          and: [{expression: "d == 4"}]
          or: [{expression: "e == 5"}]
          not: {expression: "f == 6"}
`)
	got := convertProtoPolicyToSDK(&iampb.Policy{Name: "p", TenantId: "t1", SpecYaml: spec})
	if want := conditionedSDKRules(); !reflect.DeepEqual(got.Rules, want) {
		t.Fatalf("rules = %+v, want %+v", got.Rules, want)
	}
}
