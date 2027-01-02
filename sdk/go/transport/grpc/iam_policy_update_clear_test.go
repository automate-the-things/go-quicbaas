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
	"testing"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// Each metadata value the request carries is sent, also when empty or zero,
// and empty labels send clear_labels. What the request omits is not sent.
func TestIAMHandler_UpdatePolicy_ClearsEachMetadataValueAlone(t *testing.T) {
	t.Parallel()
	empty, zero := "", 0
	tests := map[string]struct {
		req             *iam.UpdatePolicyRequest
		wantDescription bool
		wantPriority    bool
		wantClearLabels bool
	}{
		"description": {req: &iam.UpdatePolicyRequest{Description: &empty}, wantDescription: true},
		"priority":    {req: &iam.UpdatePolicyRequest{Priority: &zero}, wantPriority: true},
		"labels":      {req: &iam.UpdatePolicyRequest{Labels: map[string]string{}}, wantClearLabels: true},
		"nothing":     {req: &iam.UpdatePolicyRequest{}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := &recordingPolicyClient{}
			req := map[string]interface{}{"tenant_id": "t1", "policy_name": "p", "request": tc.req}
			if _, err := (&iamHandler{}).handleUpdatePolicy(context.Background(), client, req); err != nil {
				t.Fatalf("handleUpdatePolicy() = %v, want nil", err)
			}
			if len(client.updated) != 1 {
				t.Fatalf("UpdatePolicy requests = %d, want 1", len(client.updated))
			}
			got := client.updated[0]
			if (got.Description != nil) != tc.wantDescription || got.GetDescription() != "" {
				t.Fatalf("description = %v, want sent=%v and empty", got.Description, tc.wantDescription)
			}
			if (got.Priority != nil) != tc.wantPriority || got.GetPriority() != 0 {
				t.Fatalf("priority = %v, want sent=%v and zero", got.Priority, tc.wantPriority)
			}
			if got.GetClearLabels() != tc.wantClearLabels || len(got.GetLabels()) != 0 {
				t.Fatalf("clear_labels = %v, labels = %v, want clear_labels=%v and no labels",
					got.GetClearLabels(), got.GetLabels(), tc.wantClearLabels)
			}
		})
	}
}

// Labels to set are sent as labels, without clear_labels.
func TestIAMHandler_UpdatePolicy_SendsLabels(t *testing.T) {
	t.Parallel()
	client := &recordingPolicyClient{}
	req := policyRequest(map[string]interface{}{"labels": map[string]string{"team": "platform"}})
	if _, err := (&iamHandler{}).handleUpdatePolicy(context.Background(), client, req); err != nil {
		t.Fatalf("handleUpdatePolicy() = %v, want nil", err)
	}
	got := client.updated[0]
	if got.GetClearLabels() || got.GetLabels()["team"] != "platform" {
		t.Fatalf("labels = %v, clear_labels = %v, want team=platform only", got.GetLabels(), got.GetClearLabels())
	}
}
