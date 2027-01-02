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

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// newLabelledPolicyService stores p1 with a description, labels and a
// priority, so each can be cleared alone.
func newLabelledPolicyService(t *testing.T) *mockQuicBaaSWithAuthorizedAdmin {
	t.Helper()
	svc := newPolicyVerbsService(t)
	priority := 5
	_, err := handleIAMPolicyUpdate(context.Background(), svc, &policyUpdateEnvelope{
		TenantID:   policyConditionsTenant,
		PolicyName: "p1",
		Request: &iamsdk.UpdatePolicyRequest{
			Description: strPtr("described"),
			Priority:    &priority,
			Labels:      map[string]string{"team": "platform"},
		},
	})
	require.NoError(t, err)
	return svc
}

// A present description or priority replaces the stored value also when
// empty or zero, and empty labels clear the stored labels. Each clears alone,
// with and without a spec_yaml, and the omitted values stay as stored.
func TestHandleIAMPolicyUpdate_ClearsEachMetadataValueAlone(t *testing.T) {
	zero := 0
	tests := map[string]struct {
		req             iamsdk.UpdatePolicyRequest
		wantDescription string
		wantLabels      map[string]string
		wantPriority    int
	}{
		"description": {iamsdk.UpdatePolicyRequest{Description: strPtr("")}, "", map[string]string{"team": "platform"}, 5},
		"labels":      {iamsdk.UpdatePolicyRequest{Labels: map[string]string{}}, "described", nil, 5},
		"priority":    {iamsdk.UpdatePolicyRequest{Priority: &zero}, "described", map[string]string{"team": "platform"}, 0},
		"nothing":     {iamsdk.UpdatePolicyRequest{}, "described", map[string]string{"team": "platform"}, 5},
	}
	for name, tc := range tests {
		for _, withSpec := range []bool{false, true} {
			step := name
			req := tc.req
			if withSpec {
				step += " with spec_yaml"
				req.SpecYAML = []byte(allowReadSpec)
			}
			t.Run(step, func(t *testing.T) {
				svc := newLabelledPolicyService(t)
				_, err := handleIAMPolicyUpdate(context.Background(), svc, &policyUpdateEnvelope{
					TenantID:   policyConditionsTenant,
					PolicyName: "p1",
					Request:    &req,
				})
				require.NoError(t, err)

				got, err := handleIAMPolicyGet(context.Background(), svc,
					&policyGetEnvelope{TenantID: policyConditionsTenant, PolicyName: "p1"})
				require.NoError(t, err)
				p := got.(*iamsdk.Policy)
				assert.Equal(t, tc.wantDescription, p.Description)
				assert.Equal(t, tc.wantPriority, p.Priority)
				if tc.wantLabels == nil {
					assert.Empty(t, p.Labels)
				} else {
					assert.Equal(t, tc.wantLabels, p.Labels)
				}
				assert.Equal(t, "p1", p.Name)
			})
		}
	}
}
