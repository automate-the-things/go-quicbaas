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
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// retiredPolicyAPIVersions are the names no submitted document may carry any
// more.
var retiredPolicyAPIVersions = []string{"iam.quicbaas.io/v1", "abac.quicbaas.io/v1"}

// policyDocumentUnder is a full policy document under apiVersion.
func policyDocumentUnder(apiVersion, name string) []byte {
	return []byte(`apiVersion: ` + apiVersion + `
kind: Policy
metadata:
  name: ` + name + `
spec:
  rules:
    - name: r2
      effect: allow
      actions: ["write"]
      resources: ["doc/*"]
`)
}

// submitPolicyDocuments creates the policy "created" and updates the policy
// "stored", each with a full document under apiVersion.
func submitPolicyDocuments(t *testing.T, svc *mockQuicBaaSWithAuthorizedAdmin, apiVersion string) map[string]error {
	t.Helper()
	require.NoError(t, createPolicyViaEmbedded(t, svc, &iamsdk.CreatePolicyRequest{
		Name:     "stored",
		SpecYAML: specYAMLWithWhen("      - expression: \"x == 1\"\n"),
	}))

	createErr := createPolicyViaEmbedded(t, svc, &iamsdk.CreatePolicyRequest{
		Name:     "created",
		SpecYAML: policyDocumentUnder(apiVersion, "created"),
	})
	_, updateErr := handleIAMPolicyUpdate(context.Background(), svc, &struct {
		TenantID   string
		PolicyName string
		Request    *iamsdk.UpdatePolicyRequest
	}{policyConditionsTenant, "stored", &iamsdk.UpdatePolicyRequest{SpecYAML: policyDocumentUnder(apiVersion, "stored")}})
	return map[string]error{"create": createErr, "update": classifyServiceError("IAM.Policy", "Update", updateErr)}
}

func TestHandleIAMPolicy_APIVersionRefusal(t *testing.T) {
	for _, apiVersion := range retiredPolicyAPIVersions {
		t.Run(apiVersion, func(t *testing.T) {
			svc := newPolicyStoreTestService(t)
			for method, err := range submitPolicyDocuments(t, svc, apiVersion) {
				require.Error(t, err, method)
				assert.Equal(t, sdkerrors.CodeInvalidInput, sdkerrors.Code(err), "%s: %v", method, err)
				assert.Contains(t, err.Error(), iam.PolicyYAMLAPIVersion, method)
				assert.Contains(t, err.Error(), iam.PolicyYAMLABACAPIVersion, method)
			}
			assertPolicyNotStored(t, svc, "created")
			stored, err := svc.policy.GetPolicy(context.Background(), policyConditionsTenant, "stored")
			require.NoError(t, err)
			require.Len(t, stored.Spec.Rules, 1)
			assert.Equal(t, "r1", stored.Spec.Rules[0].Name, "a refused document changed the stored policy")
		})
	}
}

func TestHandleIAMPolicy_AcceptsTheABACAPIVersion(t *testing.T) {
	svc := newPolicyStoreTestService(t)
	for method, err := range submitPolicyDocuments(t, svc, iam.PolicyYAMLABACAPIVersion) {
		require.NoError(t, err, method)
	}
	for _, name := range []string{"created", "stored"} {
		stored, err := svc.policy.GetPolicy(context.Background(), policyConditionsTenant, name)
		require.NoError(t, err, name)
		assert.Equal(t, iam.PolicyYAMLABACAPIVersion, stored.APIVersion, name)
		require.Len(t, stored.Spec.Rules, 1, name)
		assert.Equal(t, "r2", stored.Spec.Rules[0].Name, name)
	}
}

func TestHandleIAMPolicyValidate_ReportsAPIVersion(t *testing.T) {
	validate := func(apiVersion string) *iamsdk.ValidationResult {
		svc := newPolicyStoreTestService(t)
		resp, err := handleIAMPolicyValidate(context.Background(), svc, &struct {
			TenantID string
			Policy   *iamsdk.Policy
		}{policyConditionsTenant, &iamsdk.Policy{SpecYAML: policyDocumentUnder(apiVersion, "p1")}})
		require.NoError(t, err)
		result, ok := resp.(*iamsdk.ValidationResult)
		require.True(t, ok, "response is %T", resp)
		return result
	}

	for _, apiVersion := range retiredPolicyAPIVersions {
		result := validate(apiVersion)
		assert.False(t, result.Valid, apiVersion)
		require.Len(t, result.Errors, 1, apiVersion)
		assert.Contains(t, result.Errors[0].Message, iam.PolicyYAMLAPIVersion, apiVersion)
	}
	result := validate(iam.PolicyYAMLABACAPIVersion)
	assert.True(t, result.Valid, "errors: %v", result.Errors)
}
