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

package rest

import (
	"encoding/json"
	"reflect"
	"testing"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestMapServerPolicyToSDK_KeepsRuleConditions: a policy read over REST keeps
// each rule's priority and its when and unless.
func TestMapServerPolicyToSDK_KeepsRuleConditions(t *testing.T) {
	mapped, ok := mapServerPolicyToSDK(map[string]interface{}{
		"apiVersion": "quicbaas.io/v1",
		"metadata":   map[string]interface{}{"name": "p1", "tenant": "acme"},
		"spec": map[string]interface{}{"rules": []interface{}{map[string]interface{}{
			"name": "r1", "effect": "allow", "priority": float64(3),
			"actions": []interface{}{"read"}, "resources": []interface{}{"doc/*"},
			"when":   []interface{}{map[string]interface{}{"expression": "a == 1"}},
			"unless": []interface{}{map[string]interface{}{"expression": "b == 2"}},
		}}},
	}).(map[string]interface{})
	if !ok {
		t.Fatal("mapServerPolicyToSDK did not return a map")
	}
	data, err := json.Marshal(mapped["rules"])
	if err != nil {
		t.Fatalf("marshal rules: %v", err)
	}
	var got []iam.Rule
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("the SDK cannot decode the mapped rules: %v", err)
	}
	want := []iam.Rule{{
		Name: "r1", Effect: iam.EffectAllow, Priority: 3,
		Actions:   []iam.ActionMatcher{{Pattern: "read"}},
		Resources: []iam.ResourceMatcher{{Pattern: "doc/*"}},
		When:      []iam.RuleCondition{{Expression: "a == 1"}},
		Unless:    []iam.RuleCondition{{Expression: "b == 2"}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rules = %+v, want %+v", got, want)
	}
}
