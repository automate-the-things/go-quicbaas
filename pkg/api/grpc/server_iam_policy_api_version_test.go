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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// retiredPolicyAPIVersions are the names no submitted document may carry any
// more.
var retiredPolicyAPIVersions = []string{"iam.quicbaas.io/v1", "abac.quicbaas.io/v1"}

// policyDocumentUnder is the document namedPolicyDocument returns, under
// apiVersion.
func policyDocumentUnder(apiVersion, name string) []byte {
	return []byte("apiVersion: " + apiVersion + "\n" +
		strings.SplitN(string(namedPolicyDocument(name)), "\n", 2)[1])
}

func TestGRPC_PolicyAPIVersionRefusal(t *testing.T) {
	t.Parallel()
	for _, apiVersion := range retiredPolicyAPIVersions {
		t.Run(apiVersion, func(t *testing.T) {
			t.Parallel()
			server := newPolicyGRPCStack(t, "stored")

			_, createErr := server.CreatePolicy(callerContext(updatePolicyTenant), &iampb.CreatePolicyRequest{
				TenantId: updatePolicyTenant,
				Name:     "created",
				SpecYaml: policyDocumentUnder(apiVersion, "created"),
			})
			_, updateErr := server.UpdatePolicy(callerContext(updatePolicyTenant), &iampb.UpdatePolicyRequest{
				TenantId:   updatePolicyTenant,
				PolicyName: "stored",
				SpecYaml:   policyDocumentUnder(apiVersion, "stored"),
			})
			for method, err := range map[string]error{"create": createErr, "update": updateErr} {
				require.Error(t, err, method)
				assert.Equal(t, codes.InvalidArgument, status.Code(err), method)
				assert.Contains(t, status.Convert(err).Message(), iam.PolicyYAMLAPIVersion, method)
				assert.Contains(t, status.Convert(err).Message(), iam.PolicyYAMLABACAPIVersion, method)
			}

			_, err := server.GetPolicy(callerContext(updatePolicyTenant), &iampb.GetPolicyRequest{
				TenantId: updatePolicyTenant, PolicyName: "created",
			})
			assert.Equal(t, codes.NotFound, status.Code(err), "a refused document was stored")
			_, stored := storedPolicy(t, server, "stored")
			assert.Equal(t, []string{"allow-read"}, ruleNames(stored), "a refused document changed the stored policy")
		})
	}
}

// A document under the abac name is stored with that name, by a create and
// by an update of a policy stored under the other one.
func TestGRPC_PolicyAcceptsTheABACAPIVersion(t *testing.T) {
	t.Parallel()
	server := newPolicyGRPCStack(t, "stored")

	_, err := server.CreatePolicy(callerContext(updatePolicyTenant), &iampb.CreatePolicyRequest{
		TenantId: updatePolicyTenant,
		Name:     "created",
		SpecYaml: policyDocumentUnder(iam.PolicyYAMLABACAPIVersion, "created"),
	})
	require.NoError(t, err)
	_, err = server.UpdatePolicy(callerContext(updatePolicyTenant), &iampb.UpdatePolicyRequest{
		TenantId:   updatePolicyTenant,
		PolicyName: "stored",
		SpecYaml:   policyDocumentUnder(iam.PolicyYAMLABACAPIVersion, "stored"),
	})
	require.NoError(t, err)
	for _, name := range []string{"created", "stored"} {
		_, stored := storedPolicy(t, server, name)
		assert.Equal(t, iam.PolicyYAMLABACAPIVersion, stored.APIVersion, name)
		assert.Equal(t, []string{"deny-write"}, ruleNames(stored), name)
	}
}

// A record stored under a retired name is corrected by sending its document.
// An update that declares no apiVersion leaves the stored one as it is.
func TestGRPC_UpdatePolicyTakesTheHeaderFromTheDocument(t *testing.T) {
	t.Parallel()
	const bareSpec = `rules:
  - name: deny-write
    effect: deny
    actions: ["write"]
    resources: ["/secrets/*"]
`
	for _, retired := range retiredPolicyAPIVersions {
		tests := []struct {
			name           string
			req            *iampb.UpdatePolicyRequest
			wantAPIVersion string
		}{
			{"iam document", &iampb.UpdatePolicyRequest{SpecYaml: policyDocumentUnder(iam.PolicyYAMLAPIVersion, "p1")}, iam.PolicyYAMLAPIVersion},
			{"abac document", &iampb.UpdatePolicyRequest{SpecYaml: policyDocumentUnder(iam.PolicyYAMLABACAPIVersion, "p1")}, iam.PolicyYAMLABACAPIVersion},
			{"bare spec", &iampb.UpdatePolicyRequest{SpecYaml: []byte(bareSpec)}, retired},
			{"rules only", &iampb.UpdatePolicyRequest{Rules: twoProtoRules()}, retired},
			{"metadata only", &iampb.UpdatePolicyRequest{Description: proto.String("new")}, retired},
		}
		for _, tt := range tests {
			t.Run(retired+" "+tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				kv := qrdbsdk.NewMemoryKVStore()
				require.NoError(t, kv.Put(ctx, iam.KeyPrefixTenant+"t1"+iam.KeyPrefixPolicy+"p1",
					[]byte(`{"apiVersion":"`+retired+`","kind":"Policy","metadata":{"name":"p1","tenant":"t1",`+
						`"description":"original"},"spec":{"rules":[{"name":"r1","effect":"allow",`+
						`"actions":["read"],"resources":["/*"]}]}}`)))
				engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{Storage: iam.NewBackendStorage(kv)})
				before, err := engine.GetPolicy(ctx, "t1", "p1")
				require.NoError(t, err)
				require.Nil(t, before.LoadError, "precondition: the record is readable")
				log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
				require.NoError(t, err)
				server := NewIAMServer(NewIAMServiceAdapter(nil, nil, engine, nil, nil, nil), log)

				tt.req.TenantId, tt.req.PolicyName = "t1", "p1"
				_, err = server.UpdatePolicy(callerContext("t1"), tt.req)
				require.NoError(t, err)

				stored, err := engine.GetPolicy(ctx, "t1", "p1")
				require.NoError(t, err)
				assert.Equal(t, tt.wantAPIVersion, stored.APIVersion)
				assert.Equal(t, "Policy", stored.Kind)
			})
		}
	}
}

func TestGRPC_ValidatePolicyReportsAPIVersion(t *testing.T) {
	t.Parallel()
	server := newPolicyGRPCStack(t, "stored")

	for _, apiVersion := range retiredPolicyAPIVersions {
		resp, err := server.ValidatePolicy(callerContext(updatePolicyTenant), &iampb.ValidatePolicyRequest{
			TenantId: updatePolicyTenant,
			SpecYaml: policyDocumentUnder(apiVersion, "p1"),
		})
		require.NoError(t, err, apiVersion)
		assert.False(t, resp.Valid, apiVersion)
		assert.Contains(t, strings.Join(resp.Errors, "\n"), iam.PolicyYAMLAPIVersion, apiVersion)
	}

	resp, err := server.ValidatePolicy(callerContext(updatePolicyTenant), &iampb.ValidatePolicyRequest{
		TenantId: updatePolicyTenant,
		SpecYaml: policyDocumentUnder(iam.PolicyYAMLABACAPIVersion, "p1"),
	})
	require.NoError(t, err)
	assert.True(t, resp.Valid, "errors: %v", resp.Errors)
}
