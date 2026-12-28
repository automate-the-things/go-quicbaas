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

package iam

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestConvertServerRulesToSDK_KeepsPriorityAndConditions: a rule read from the
// server's document keeps its priority and its when and unless conditions. A
// conditional rule must never read back as an unconditional one.
func TestConvertServerRulesToSDK_KeepsPriorityAndConditions(t *testing.T) {
	got := convertServerRulesToSDK([]interface{}{map[string]interface{}{
		"name":      "r1",
		"effect":    "allow",
		"priority":  float64(7),
		"actions":   []interface{}{"read"},
		"resources": []interface{}{"doc/*"},
		"when":      []interface{}{map[string]interface{}{"expression": "a == 1"}, map[string]interface{}{"expression": "b == 2"}},
		"unless":    []interface{}{map[string]interface{}{"not": map[string]interface{}{"expression": "c == 3"}}},
	}})
	assert.Equal(t, []Rule{{
		Name:      "r1",
		Effect:    EffectAllow,
		Priority:  7,
		Actions:   []ActionMatcher{{Pattern: "read"}},
		Resources: []ResourceMatcher{{Pattern: "doc/*"}},
		When:      []RuleCondition{{Expression: "a == 1"}, {Expression: "b == 2"}},
		Unless:    []RuleCondition{{Not: &RuleCondition{Expression: "c == 3"}}},
	}}, got)
}
