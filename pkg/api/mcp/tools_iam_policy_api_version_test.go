//go:build mcp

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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const retiredPolicyAPIVersion = "iam.quicbaas.io/v1"

// TestExecuteIAMPolicy_APIVersionRefusal submits a document under the
// retired apiVersion in both forms the policy tools read, and finds an
// invalid-input error naming the apiVersion it needs and an unchanged store.
func TestExecuteIAMPolicy_APIVersionRefusal(t *testing.T) {
	forms := map[string]func(name string) map[string]interface{}{
		"document": func(name string) map[string]interface{} {
			return map[string]interface{}{
				"apiVersion": retiredPolicyAPIVersion,
				"kind":       "Policy",
				"metadata":   map[string]interface{}{"name": name, "tenant": "t1"},
				"spec": map[string]interface{}{"rules": []interface{}{map[string]interface{}{
					"name": "write-docs", "effect": "allow",
					"actions": []interface{}{"write"}, "resources": []interface{}{"documents"},
				}}},
			}
		},
		"spec_yaml": func(name string) map[string]interface{} {
			return map[string]interface{}{"name": name, "spec_yaml": "apiVersion: " + retiredPolicyAPIVersion + `
kind: Policy
metadata:
  name: ` + name + `
spec:
  rules:
    - name: "write-docs"
      actions: ["write"]
      resources: ["documents"]
      effect: "allow"`}
		},
	}
	for form, policy := range forms {
		t.Run(form, func(t *testing.T) {
			reg, storage, ctx := newStoredPolicyService(t)

			_, createErr := reg.executeIAMPolicyCreate(ctx, map[string]interface{}{
				"tenant_id": "t1", "policy": policy("p2"),
			})
			update := policy("p1")
			delete(update, "name")
			_, updateErr := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
				"tenant_id": "t1", "name": "p1", "policy": update,
			})
			_, validateErr := reg.executeIAMPolicyValidate(ctx, map[string]interface{}{
				"tenant_id": "t1", "policy": policy("p2"),
			})
			for tool, err := range map[string]error{"create": createErr, "update": updateErr, "validate": validateErr} {
				require.Error(t, err, tool)
				assert.True(t, errors.IsInvalidInput(err), "%s: error = %v, want INVALID_INPUT", tool, err)
				assert.Contains(t, err.Error(), iam.PolicyYAMLAPIVersion, tool)
			}

			_, err := storage.GetPolicy(ctx, "t1", "p2")
			assert.Error(t, err, "a refused document was stored")
			stored, err := storage.GetPolicy(ctx, "t1", "p1")
			require.NoError(t, err)
			require.Len(t, stored.Spec.Rules, 1)
			assert.Equal(t, []string{"read"}, stored.Spec.Rules[0].Actions, "a refused document changed the stored policy")
		})
	}
}
