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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// retiredPolicyDocument is a full policy document under the apiVersion no
// submitted document may carry any more.
func retiredPolicyDocument(name string) []byte {
	return []byte("apiVersion: iam.quicbaas.io/v1\n" +
		strings.SplitN(string(namedPolicyDocument(name)), "\n", 2)[1])
}

func TestGRPC_PolicyAPIVersionRefusal(t *testing.T) {
	t.Parallel()
	server := newPolicyGRPCStack(t, "stored")

	_, createErr := server.CreatePolicy(callerContext(updatePolicyTenant), &iampb.CreatePolicyRequest{
		TenantId: updatePolicyTenant,
		Name:     "created",
		SpecYaml: retiredPolicyDocument("created"),
	})
	_, updateErr := server.UpdatePolicy(callerContext(updatePolicyTenant), &iampb.UpdatePolicyRequest{
		TenantId:   updatePolicyTenant,
		PolicyName: "stored",
		SpecYaml:   retiredPolicyDocument("stored"),
	})
	for method, err := range map[string]error{"create": createErr, "update": updateErr} {
		require.Error(t, err, method)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), method)
		assert.Contains(t, status.Convert(err).Message(), iam.PolicyYAMLAPIVersion, method)
	}

	_, err := server.GetPolicy(callerContext(updatePolicyTenant), &iampb.GetPolicyRequest{
		TenantId: updatePolicyTenant, PolicyName: "created",
	})
	assert.Equal(t, codes.NotFound, status.Code(err), "a refused document was stored")
	_, stored := storedPolicy(t, server, "stored")
	assert.Equal(t, []string{"allow-read"}, ruleNames(stored), "a refused document changed the stored policy")
}

func TestGRPC_ValidatePolicyReportsAPIVersion(t *testing.T) {
	t.Parallel()
	server := newPolicyGRPCStack(t, "stored")

	resp, err := server.ValidatePolicy(callerContext(updatePolicyTenant), &iampb.ValidatePolicyRequest{
		TenantId: updatePolicyTenant,
		SpecYaml: retiredPolicyDocument("p1"),
	})
	require.NoError(t, err)
	assert.False(t, resp.Valid)
	assert.Contains(t, strings.Join(resp.Errors, "\n"), iam.PolicyYAMLAPIVersion)
}
