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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestIAMServer_RequestDeletion_GracePeriod pins the grace period the gRPC
// deletion request passes on: an omitted or zero value takes the default
// window, a positive one is kept, and a negative one is refused before the
// service is called.
func TestIAMServer_RequestDeletion_GracePeriod(t *testing.T) {
	request := func(days int32) *iampb.RequestDeletionRequest {
		return &iampb.RequestDeletionRequest{
			TenantId:        "t1",
			UserId:          "30001",
			RequestedBy:     "30021",
			Reason:          "gdpr",
			GracePeriodDays: days,
		}
	}

	for _, tc := range []struct {
		name string
		req  *iampb.RequestDeletionRequest
		want int
	}{
		{"omitted takes the default", &iampb.RequestDeletionRequest{TenantId: "t1", UserId: "30001", RequestedBy: "30021", Reason: "gdpr"}, iam.DefaultGracePeriodDays},
		{"zero takes the default", request(0), iam.DefaultGracePeriodDays},
		{"positive is kept", request(7), 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, svc := newTestIAMServer(t)
			svc.On("RequestDeletion", mock.Anything, "t1", uint64(30001), uint64(30021), "gdpr", mock.Anything, mock.Anything, tc.want).
				Return(&iam.DataDeletionRequest{ID: "d1", TenantID: "t1", UserID: 30001}, nil)

			resp, err := srv.RequestDeletion(callerContext("t1"), tc.req)
			require.NoError(t, err)
			assert.Equal(t, "d1", resp.Id)
			svc.AssertExpectations(t)
		})
	}

	t.Run("negative is refused", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)

		_, err := srv.RequestDeletion(callerContext("t1"), request(-1))
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		svc.AssertNotCalled(t, "RequestDeletion", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})
}
