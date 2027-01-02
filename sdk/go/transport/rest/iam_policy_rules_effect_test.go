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
	"testing"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestMapServerPolicyToSDK_KeepsRulesAndEffects proves a policy Get or Update
// response with rules keeps them: the mapper turns the server's "allow" and
// "deny" effects into the SDK's integer Effect, so the client's flat decode of
// the rules (a JSON round-trip into []iam.Rule) succeeds instead of failing
// and dropping every rule.
func TestMapServerPolicyToSDK_KeepsRulesAndEffects(t *testing.T) {
	resp := map[string]interface{}{
		"apiVersion": "quicbaas.io/v1",
		"metadata":   map[string]interface{}{"name": "p1", "tenant": "acme"},
		"spec": map[string]interface{}{
			"effect": "allow",
			"rules": []interface{}{
				map[string]interface{}{
					"name":      "read",
					"effect":    "allow",
					"actions":   []interface{}{"kv:get"},
					"resources": []interface{}{"kv/*"},
				},
				map[string]interface{}{
					"name":      "no-delete",
					"effect":    "deny",
					"actions":   []interface{}{"kv:delete"},
					"resources": []interface{}{"kv/*"},
				},
			},
		},
	}

	mapped, ok := mapServerPolicyToSDK(resp).(map[string]interface{})
	if !ok {
		t.Fatalf("mapServerPolicyToSDK returned %T, want a map", mapServerPolicyToSDK(resp))
	}
	if got := mapped["effect"]; got != int(iam.EffectAllow) {
		t.Fatalf("policy effect = %v, want %d (EffectAllow)", got, int(iam.EffectAllow))
	}

	data, err := json.Marshal(mapped["rules"])
	if err != nil {
		t.Fatalf("marshal rules: %v", err)
	}
	var rules []iam.Rule
	if err := json.Unmarshal(data, &rules); err != nil {
		t.Fatalf("the SDK cannot decode the mapped rules: %v", err)
	}
	if len(rules) != 2 {
		t.Fatalf("decoded %d rules, want 2", len(rules))
	}
	if rules[0].Name != "read" || rules[0].Effect != iam.EffectAllow {
		t.Fatalf("rule 0 = %q effect %v, want read/allow", rules[0].Name, rules[0].Effect)
	}
	if rules[1].Name != "no-delete" || rules[1].Effect != iam.EffectDeny {
		t.Fatalf("rule 1 = %q effect %v, want no-delete/deny", rules[1].Name, rules[1].Effect)
	}
	if len(rules[0].Actions) != 1 || rules[0].Actions[0].Pattern != "kv:get" {
		t.Fatalf("rule 0 actions = %+v, want kv:get", rules[0].Actions)
	}
}
