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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// TestAuditServer_QueryAuditEvents_RefusesPagingOutOfRange: a paging value
// outside REST's range answers InvalidArgument and never reaches the audit
// service (the mock has no expectation, so a call fails the test).
func TestAuditServer_QueryAuditEvents_RefusesPagingOutOfRange(t *testing.T) {
	tests := []struct {
		name          string
		offset, limit int32
		wantField     string
	}{
		{"offset below zero", -1, 10, "offset"},
		{"smallest offset", math.MinInt32, 10, "offset"},
		{"limit below zero", 0, -1, "limit"},
		{"limit above the maximum", 0, 1001, "limit"},
		{"largest limit", 0, math.MaxInt32, "limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, svc := createTestAuditServer(t)
			ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

			resp, err := srv.QueryAuditEvents(ctx, &iampb.QueryAuditEventsRequest{Offset: tt.offset, Limit: tt.limit})
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), tt.wantField)
			svc.AssertNotCalled(t, "QueryAuditEvents")
		})
	}
}

// TestAuditServer_QueryAuditEvents_PagesNodeChain reads pages of a real node
// audit chain over the gRPC wire, including the values at the edges of the
// accepted range.
func TestAuditServer_QueryAuditEvents_PagesNodeChain(t *testing.T) {
	logger := iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(16))
	const total = 3
	for range total {
		require.NoError(t, logger.Log(context.Background(), &iam.AuditEvent{TenantID: "tenant-a", Action: "login"}))
	}
	client, cleanup := newAuditServiceBufconn(t, logger, "tenant-a")
	defer cleanup()

	tests := []struct {
		name          string
		offset, limit int32
		want          int
	}{
		{"unset limit reads the default page", 0, 0, total},
		{"short last page", 2, 2, 1},
		{"offset at the end", total, 2, 0},
		{"offset past the end", total + 1, 2, 0},
		{"largest offset", math.MaxInt32, 1000, 0},
		{"limit at the maximum", 0, 1000, total},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := client.QueryAuditEvents(context.Background(),
				&iampb.QueryAuditEventsRequest{Offset: tt.offset, Limit: tt.limit})
			require.NoError(t, err)
			assert.Len(t, resp.Events, tt.want)
			assert.Equal(t, int32(total), resp.Total)
		})
	}
}
