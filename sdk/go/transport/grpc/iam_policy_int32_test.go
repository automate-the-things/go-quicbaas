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
	"math"
	"testing"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func int32TestRule(priority int) []iam.Rule {
	return []iam.Rule{{
		Name:      "r",
		Effect:    iam.EffectAllow,
		Priority:  priority,
		Actions:   []iam.ActionMatcher{{Pattern: "data:read"}},
		Resources: []iam.ResourceMatcher{{Pattern: "orders://*"}},
	}}
}

// A priority the proto's int32 cannot hold is refused before the call; the
// int32 bounds themselves are sent unchanged.
func TestIAMHandler_PolicyWrite_Int32Range(t *testing.T) {
	t.Parallel()
	type write func(h *iamHandler, client *recordingPolicyClient, priority int) (int32, error)

	writes := map[string]write{
		"create policy priority": func(h *iamHandler, client *recordingPolicyClient, priority int) (int32, error) {
			req := map[string]interface{}{"tenant_id": "t1", "request": &iam.CreatePolicyRequest{
				Name: "p", Priority: priority, Rules: int32TestRule(1),
			}}
			if _, err := h.handleCreatePolicy(context.Background(), client, req); err != nil || len(client.created) == 0 {
				return 0, err
			}
			return client.created[0].GetPriority(), nil
		},
		"create rule priority": func(h *iamHandler, client *recordingPolicyClient, priority int) (int32, error) {
			req := map[string]interface{}{"tenant_id": "t1", "request": &iam.CreatePolicyRequest{
				Name: "p", Rules: int32TestRule(priority),
			}}
			if _, err := h.handleCreatePolicy(context.Background(), client, req); err != nil || len(client.created) == 0 {
				return 0, err
			}
			return client.created[0].GetRules()[0].GetPriority(), nil
		},
		"update policy priority": func(h *iamHandler, client *recordingPolicyClient, priority int) (int32, error) {
			req := policyRequest(map[string]interface{}{"priority": priority})
			if _, err := h.handleUpdatePolicy(context.Background(), client, req); err != nil || len(client.updated) == 0 {
				return 0, err
			}
			return client.updated[0].GetPriority(), nil
		},
		"update rule priority": func(h *iamHandler, client *recordingPolicyClient, priority int) (int32, error) {
			req := policyRequest(map[string]interface{}{"rules": int32TestRule(priority)})
			if _, err := h.handleUpdatePolicy(context.Background(), client, req); err != nil || len(client.updated) == 0 {
				return 0, err
			}
			return client.updated[0].GetRules()[0].GetPriority(), nil
		},
	}

	for name, send := range writes {
		for _, priority := range []int{math.MaxInt32 + 1, math.MinInt32 - 1} {
			client := &recordingPolicyClient{}
			if _, err := send(&iamHandler{}, client, priority); !errors.IsInvalidInput(err) {
				t.Fatalf("%s %d: err = %v, want INVALID_INPUT", name, priority, err)
			}
			if len(client.created)+len(client.updated) != 0 {
				t.Fatalf("%s %d: the refused write reached the server", name, priority)
			}
		}
		for _, priority := range []int{math.MaxInt32, math.MinInt32} {
			client := &recordingPolicyClient{}
			got, err := send(&iamHandler{}, client, priority)
			if err != nil {
				t.Fatalf("%s %d: err = %v, want nil", name, priority, err)
			}
			if len(client.created)+len(client.updated) != 1 {
				t.Fatalf("%s %d: want one call to the server", name, priority)
			}
			if int(got) != priority {
				t.Fatalf("%s: sent %d, want %d", name, got, priority)
			}
		}
	}
}
