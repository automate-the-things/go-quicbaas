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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// newLabelledPolicyGRPCStack stores a policy with a description, labels and
// a priority, so each can be cleared alone.
func newLabelledPolicyGRPCStack(t *testing.T, name string) *IAMServer {
	t.Helper()
	server := newPolicyGRPCStack(t, name)
	_, err := server.UpdatePolicy(callerContext(updatePolicyTenant), &iampb.UpdatePolicyRequest{
		TenantId:    updatePolicyTenant,
		PolicyName:  name,
		Description: proto.String("described"),
		Labels:      map[string]string{"team": "platform"},
		Priority:    proto.Int32(5),
	})
	require.NoError(t, err)
	return server
}

// A present description or priority replaces the stored value also when
// empty or zero, and clear_labels removes the labels; each clears alone and
// the omitted values stay as stored.
func TestGRPC_UpdatePolicyClearsEachMetadataValueAlone(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		req             *iampb.UpdatePolicyRequest
		wantDescription string
		wantLabels      map[string]string
		wantPriority    int
	}{
		"description": {&iampb.UpdatePolicyRequest{Description: proto.String("")}, "", map[string]string{"team": "platform"}, 5},
		"labels":      {&iampb.UpdatePolicyRequest{ClearLabels: true}, "described", nil, 5},
		"priority":    {&iampb.UpdatePolicyRequest{Priority: proto.Int32(0)}, "described", map[string]string{"team": "platform"}, 0},
		"nothing":     {&iampb.UpdatePolicyRequest{}, "described", map[string]string{"team": "platform"}, 5},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newLabelledPolicyGRPCStack(t, "clear-"+name)
			tc.req.TenantId = updatePolicyTenant
			tc.req.PolicyName = "clear-" + name
			_, err := server.UpdatePolicy(callerContext(updatePolicyTenant), tc.req)
			require.NoError(t, err)

			pb, stored := storedPolicy(t, server, "clear-"+name)
			assert.Equal(t, tc.wantDescription, stored.Metadata.Description)
			assert.Equal(t, tc.wantDescription, pb.GetDescription())
			assert.Equal(t, tc.wantLabels, stored.Metadata.Labels)
			assert.Equal(t, tc.wantPriority, stored.Metadata.Priority)
			assert.Equal(t, []string{"allow-read"}, ruleNames(stored), "a metadata update changed the rules")
		})
	}
}

func TestGRPC_UpdatePolicyRefusesClearLabelsWithLabels(t *testing.T) {
	t.Parallel()
	server := newLabelledPolicyGRPCStack(t, "clear-and-set")

	_, err := server.UpdatePolicy(callerContext(updatePolicyTenant), &iampb.UpdatePolicyRequest{
		TenantId:    updatePolicyTenant,
		PolicyName:  "clear-and-set",
		Description: proto.String("must not land"),
		Labels:      map[string]string{"team": "other"},
		ClearLabels: true,
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	_, stored := storedPolicy(t, server, "clear-and-set")
	assert.Equal(t, "described", stored.Metadata.Description)
	assert.Equal(t, map[string]string{"team": "platform"}, stored.Metadata.Labels)
}
