package grpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

// repairDocument is a corrected document for the flagged record t1/p1.
var repairDocument = []byte(`apiVersion: iam.quicbaas.automatethethings.com/v1
kind: Policy
metadata:
  name: p1
  description: from the document
  labels:
    team: platform
  priority: 4
spec:
  subjects:
    users: ["*"]
  rules:
    - name: deny-write
      effect: deny
      actions: ["write"]
      resources: ["/secrets/*"]
`)

// Only a corrected spec_yaml repairs a flagged record. A metadata-only or a
// rules-only update cannot, and leaves the record flagged.
func TestIAMServer_UpdatePolicy_SpecYAMLRepairsFlaggedRecord(t *testing.T) {
	srv := newFlaggedPolicyIAMServer(t)
	ctx := callerContext("t1")

	refused := []struct {
		name string
		req  *iampb.UpdatePolicyRequest
	}{
		{"metadata only", &iampb.UpdatePolicyRequest{Description: proto.String("x"), Priority: proto.Int32(7)}},
		{"rules only", &iampb.UpdatePolicyRequest{Rules: twoProtoRules()}},
	}
	for _, tc := range refused {
		tc.req.TenantId = "t1"
		tc.req.PolicyName = "p1"
		_, err := srv.UpdatePolicy(ctx, tc.req)
		require.Error(t, err, tc.name)

		got, err := srv.GetPolicy(ctx, &iampb.GetPolicyRequest{TenantId: "t1", PolicyName: "p1"})
		require.NoError(t, err, tc.name)
		assertFlaggedProtoPolicy(t, got)
	}

	resp, err := srv.UpdatePolicy(ctx, &iampb.UpdatePolicyRequest{
		TenantId:   "t1",
		PolicyName: "p1",
		Labels:     map[string]string{"team": "security"},
		SpecYaml:   repairDocument,
	})
	require.NoError(t, err)
	assert.Nil(t, resp.GetLoadError(), "the repaired policy has no load_error")

	got, err := srv.GetPolicy(ctx, &iampb.GetPolicyRequest{TenantId: "t1", PolicyName: "p1"})
	require.NoError(t, err)
	assert.Nil(t, got.GetLoadError(), "the stored record reads back repaired")
	assert.NotContains(t, got.String(), "secret-value")
	assert.Equal(t, "t1", got.GetTenantId())
	assert.Equal(t, "from the document", got.GetDescription(), "the document supplies the flagged header")
	assert.Equal(t, int32(4), got.GetPriority())
	assert.Equal(t, map[string]string{"team": "security"}, got.GetLabels(), "the request's labels win")

	stored, err := iam.ParsePolicyYAML(got.GetSpecYaml(), iam.PolicyMetadata{})
	require.NoError(t, err)
	assert.Equal(t, "Policy", stored.Kind)
	require.Len(t, stored.Spec.Rules, 1)
	assert.Equal(t, "deny-write", stored.Spec.Rules[0].Name)
}
