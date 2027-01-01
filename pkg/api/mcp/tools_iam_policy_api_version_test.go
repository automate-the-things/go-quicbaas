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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// policyAPIVersionForms are the two forms the policy tools read, each with a
// document under apiVersion.
func policyAPIVersionForms(apiVersion string) map[string]func(name string) map[string]interface{} {
	return map[string]func(name string) map[string]interface{}{
		"document": func(name string) map[string]interface{} {
			return map[string]interface{}{
				"apiVersion": apiVersion,
				"kind":       "Policy",
				"metadata":   map[string]interface{}{"name": name, "tenant": "t1"},
				"spec": map[string]interface{}{"rules": []interface{}{map[string]interface{}{
					"name": "write-docs", "effect": "allow",
					"actions": []interface{}{"write"}, "resources": []interface{}{"documents"},
				}}},
			}
		},
		"spec_yaml": func(name string) map[string]interface{} {
			return map[string]interface{}{"name": name, "spec_yaml": "apiVersion: " + apiVersion + `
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
}

// submitPolicyForm creates p2, updates the stored p1 and validates p2, each
// with the document policy returns.
func submitPolicyForm(ctx context.Context, reg *ToolRegistry, policy func(name string) map[string]interface{}) map[string]error {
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
	return map[string]error{"create": createErr, "update": updateErr, "validate": validateErr}
}

// TestExecuteIAMPolicy_APIVersionRefusal submits a document under each
// retired apiVersion in both forms the policy tools read, and finds an
// invalid-input error naming the ones it accepts and an unchanged store.
func TestExecuteIAMPolicy_APIVersionRefusal(t *testing.T) {
	for _, apiVersion := range []string{"iam.quicbaas.io/v1", "abac.quicbaas.io/v1"} {
		for form, policy := range policyAPIVersionForms(apiVersion) {
			t.Run(apiVersion+" "+form, func(t *testing.T) {
				reg, storage, ctx := newStoredPolicyService(t)
				for tool, err := range submitPolicyForm(ctx, reg, policy) {
					require.Error(t, err, tool)
					assert.True(t, errors.IsInvalidInput(err), "%s: error = %v, want INVALID_INPUT", tool, err)
					assert.Contains(t, err.Error(), iam.PolicyYAMLAPIVersion, tool)
					assert.Contains(t, err.Error(), iam.PolicyYAMLABACAPIVersion, tool)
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
}

// A document under the abac name is stored with that name in both forms.
func TestExecuteIAMPolicy_AcceptsTheABACAPIVersion(t *testing.T) {
	for form, policy := range policyAPIVersionForms(iam.PolicyYAMLABACAPIVersion) {
		t.Run(form, func(t *testing.T) {
			reg, storage, ctx := newStoredPolicyService(t)
			for tool, err := range submitPolicyForm(ctx, reg, policy) {
				require.NoError(t, err, tool)
			}
			for _, name := range []string{"p1", "p2"} {
				stored, err := storage.GetPolicy(ctx, "t1", name)
				require.NoError(t, err, name)
				assert.Equal(t, iam.PolicyYAMLABACAPIVersion, stored.APIVersion, name)
				require.Len(t, stored.Spec.Rules, 1, name)
				assert.Equal(t, []string{"write"}, stored.Spec.Rules[0].Actions, name)
			}
		})
	}
}
