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

// retiredPolicyDocument is a full policy document under the apiVersion no
// submitted document may carry any more.
func retiredPolicyDocument(name string) []byte {
	return []byte(`apiVersion: iam.quicbaas.io/v1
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

func TestHandleIAMPolicy_APIVersionRefusal(t *testing.T) {
	ctx := context.Background()
	svc := newPolicyStoreTestService(t)
	require.NoError(t, createPolicyViaEmbedded(t, svc, &iamsdk.CreatePolicyRequest{
		Name:     "stored",
		SpecYAML: specYAMLWithWhen("      - expression: \"x == 1\"\n"),
	}))

	createErr := createPolicyViaEmbedded(t, svc, &iamsdk.CreatePolicyRequest{
		Name:     "created",
		SpecYAML: retiredPolicyDocument("created"),
	})
	_, updateErr := handleIAMPolicyUpdate(ctx, svc, &struct {
		TenantID   string
		PolicyName string
		Request    *iamsdk.UpdatePolicyRequest
	}{policyConditionsTenant, "stored", &iamsdk.UpdatePolicyRequest{SpecYAML: retiredPolicyDocument("stored")}})
	updateErr = classifyServiceError("IAM.Policy", "Update", updateErr)

	for method, err := range map[string]error{"create": createErr, "update": updateErr} {
		require.Error(t, err, method)
		assert.Equal(t, sdkerrors.CodeInvalidInput, sdkerrors.Code(err), "%s: %v", method, err)
		assert.Contains(t, err.Error(), iam.PolicyYAMLAPIVersion, method)
	}
	assertPolicyNotStored(t, svc, "created")
	stored, err := svc.policy.GetPolicy(ctx, policyConditionsTenant, "stored")
	require.NoError(t, err)
	require.Len(t, stored.Spec.Rules, 1)
	assert.Equal(t, "r1", stored.Spec.Rules[0].Name, "a refused document changed the stored policy")
}

func TestHandleIAMPolicyValidate_ReportsAPIVersion(t *testing.T) {
	svc := newPolicyStoreTestService(t)
	resp, err := handleIAMPolicyValidate(context.Background(), svc, &struct {
		TenantID string
		Policy   *iamsdk.Policy
	}{policyConditionsTenant, &iamsdk.Policy{SpecYAML: retiredPolicyDocument("p1")}})
	require.NoError(t, err)
	result, ok := resp.(*iamsdk.ValidationResult)
	require.True(t, ok, "response is %T", resp)
	assert.False(t, result.Valid)
	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0].Message, iam.PolicyYAMLAPIVersion)
}
