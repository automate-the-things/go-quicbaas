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
	"time"

	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// recordingDeletionClient records the RequestDeletion request that reaches
// the wire.
type recordingDeletionClient struct {
	iampb.IAMServiceClient
	got *iampb.RequestDeletionRequest
}

func (c *recordingDeletionClient) RequestDeletion(_ context.Context, in *iampb.RequestDeletionRequest, _ ...grpc.CallOption) (*iampb.DataDeletionRequest, error) {
	c.got = in
	return &iampb.DataDeletionRequest{Id: "d1", TenantId: in.TenantId, UserId: in.UserId}, nil
}

// TestHandleRequestDeletion_GracePeriodDays pins the grace period the gRPC
// transport sends: a scheduled time rounds up to whole days so the window
// never ends early, a time not in the future sends 0 (the server default),
// and an oversized explicit count saturates instead of wrapping.
func TestHandleRequestDeletion_GracePeriodDays(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  map[string]interface{}
		want int32
	}{
		{"scheduled seven days ahead", map[string]interface{}{
			"deletion": map[string]interface{}{"scheduled_for": time.Now().Add(7 * 24 * time.Hour).Format(time.RFC3339Nano)},
		}, 7},
		{"scheduled half a day ahead", map[string]interface{}{
			"deletion": map[string]interface{}{"scheduled_for": time.Now().Add(12 * time.Hour).Format(time.RFC3339Nano)},
		}, 1},
		{"scheduled in the past", map[string]interface{}{
			"deletion": map[string]interface{}{"scheduled_for": time.Now().Add(-time.Hour).Format(time.RFC3339Nano)},
		}, 0},
		{"explicit count is kept", map[string]interface{}{"grace_period_days": 14}, 14},
		{"explicit count above int32 saturates", map[string]interface{}{"grace_period_days": int64(math.MaxInt32) + 5}, math.MaxInt32},
		{"explicit count far above int32 saturates", map[string]interface{}{"grace_period_days": int64(1<<32 + 7)}, math.MaxInt32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req["tenant_id"] = "t1"
			tc.req["user_id"] = "u1"
			client := &recordingDeletionClient{}

			if _, err := (&iamHandler{}).handleRequestDeletion(context.Background(), client, tc.req); err != nil {
				t.Fatalf("handleRequestDeletion() = %v", err)
			}
			if client.got == nil {
				t.Fatal("no request reached the wire")
			}
			if client.got.GracePeriodDays != tc.want {
				t.Fatalf("GracePeriodDays = %d, want %d", client.got.GracePeriodDays, tc.want)
			}
		})
	}
}
