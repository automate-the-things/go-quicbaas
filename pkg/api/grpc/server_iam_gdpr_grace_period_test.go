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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// deletionCallerContext authenticates the caller as user userID of tenantID,
// named by its account id, for a server built with userIDCallerAccounts.
func deletionCallerContext(tenantID string, userID uint64) context.Context {
	// The caller holds tenants:delete, which a request naming another user
	// takes; tests of the refusal bind their own checker over this one.
	// It is bound as the interceptor binds it: for the handler and as the
	// GDPR manager's decider.
	allow := iam.CallerGrantDecider(func(context.Context, string, string) error { return nil })
	return ContextWithCallerGrantDecider(sessionOwnerContext(tenantID, userID), allow)
}

// newGDPRDeletionServer serves the deletion RPCs from a real GDPR manager
// with in-memory storage, so the manager's default and bound are what the
// RPC answers.
func newGDPRDeletionServer(t *testing.T) *IAMServer {
	t.Helper()
	manager, err := iam.NewGDPRManager(iam.GDPRManagerDependencies{
		ConsentStorage:    iam.NewMemoryConsentStorage(),
		DataExportStorage: iam.NewMemoryDataExportStorage(),
		DeletionStorage:   iam.NewMemoryDeletionStorage(),
		UserStorage:       iam.NewMemoryStorage(),
	})
	require.NoError(t, err)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	srv := NewIAMServer(NewIAMServiceAdapter(nil, nil, nil, nil, nil, manager), log)
	srv.SetCallerAccounts(userIDCallerAccounts{})
	return srv
}

func deletionRequest(days int32) *iampb.RequestDeletionRequest {
	return &iampb.RequestDeletionRequest{
		TenantId:        "t1",
		UserId:          "30001",
		RequestedBy:     "30021",
		Reason:          "gdpr",
		GracePeriodDays: days,
	}
}

// TestIAMServer_RequestDeletion_GracePeriodPassesThrough pins what the RPC
// hands the service: a positive grace_period_days unchanged, the bound being
// the GDPR manager's, and 0 (which proto3 cannot tell from an omitted field)
// as 0, so the manager applies its configured default.
func TestIAMServer_RequestDeletion_GracePeriodPassesThrough(t *testing.T) {
	for _, days := range []int32{0, 7, iam.MaxGracePeriodDays + 1} {
		t.Run(strconv.Itoa(int(days)), func(t *testing.T) {
			want := int(days)
			srv, svc := newTestIAMServer(t)
			svc.On("RequestDeletion", mock.Anything, "t1", uint64(30001), uint64(30021), "gdpr", mock.Anything, mock.Anything, want).
				Return(&iam.DataDeletionRequest{ID: "d1", TenantID: "t1", UserID: 30001}, nil)

			resp, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(days))
			require.NoError(t, err)
			assert.Equal(t, "d1", resp.Id)
			svc.AssertExpectations(t)
		})
	}
}

// TestIAMServer_RequestDeletion_GracePeriod pins the grace window a gRPC
// deletion request is filed with: an omitted or zero value takes the default
// window, and a positive one up to the maximum is kept.
func TestIAMServer_RequestDeletion_GracePeriod(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  *iampb.RequestDeletionRequest
		want int
	}{
		{"omitted takes the default", &iampb.RequestDeletionRequest{TenantId: "t1", UserId: "30001", RequestedBy: "30021", Reason: "gdpr"}, iam.DefaultGracePeriodDays},
		{"zero takes the default", deletionRequest(0), iam.DefaultGracePeriodDays},
		{"positive is kept", deletionRequest(7), 7},
		{"maximum is kept", deletionRequest(iam.MaxGracePeriodDays), iam.MaxGracePeriodDays},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newGDPRDeletionServer(t)

			resp, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), tc.req)
			require.NoError(t, err)
			assert.Equal(t, "DELETION_STATUS_PENDING", resp.Status.String())
			require.NotNil(t, resp.GracePeriodEndsAt, "a deletion request must carry a grace window")
			want := time.Now().Add(time.Duration(tc.want) * 24 * time.Hour)
			assert.WithinDuration(t, want, resp.GracePeriodEndsAt.AsTime(), 5*time.Minute)
		})
	}
}

// TestIAMServer_RequestDeletion_ZeroTakesTheConfiguredDefault pins that a
// grace_period_days of 0 takes the GDPR manager's configured default, not a
// fixed value chosen by the RPC.
func TestIAMServer_RequestDeletion_ZeroTakesTheConfiguredDefault(t *testing.T) {
	manager, err := iam.NewGDPRManager(iam.GDPRManagerDependencies{
		ConsentStorage:    iam.NewMemoryConsentStorage(),
		DataExportStorage: iam.NewMemoryDataExportStorage(),
		DeletionStorage:   iam.NewMemoryDeletionStorage(),
		UserStorage:       iam.NewMemoryStorage(),
	}, iam.WithDefaultDeletionGracePeriodDays(14))
	require.NoError(t, err)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	srv := NewIAMServer(NewIAMServiceAdapter(nil, nil, nil, nil, nil, manager), log)
	srv.SetCallerAccounts(userIDCallerAccounts{})

	resp, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(0))
	require.NoError(t, err)
	require.NotNil(t, resp.GracePeriodEndsAt, "a deletion request must carry a grace window")
	want := time.Now().Add(14 * 24 * time.Hour)
	assert.WithinDuration(t, want, resp.GracePeriodEndsAt.AsTime(), 5*time.Minute)
}

// TestIAMServer_RequestDeletion_NegativeGracePeriodIsRefused pins that a
// negative grace_period_days is refused InvalidArgument and nothing is filed.
func TestIAMServer_RequestDeletion_NegativeGracePeriodIsRefused(t *testing.T) {
	srv := newGDPRDeletionServer(t)

	_, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(-1))
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	// Nothing was filed, so a valid request afterwards is accepted.
	_, err = srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(0))
	require.NoError(t, err)
}

// TestIAMServer_RequestDeletion_GracePeriodAboveMaximumIsRefused pins the
// upper bound: a grace period above iam.MaxGracePeriodDays is refused
// InvalidArgument and nothing is filed.
func TestIAMServer_RequestDeletion_GracePeriodAboveMaximumIsRefused(t *testing.T) {
	for _, days := range []int32{iam.MaxGracePeriodDays + 1, 106752, math.MaxInt32} {
		t.Run(strconv.Itoa(int(days)), func(t *testing.T) {
			srv := newGDPRDeletionServer(t)

			_, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(days))
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))

			// Nothing was filed, so a valid request afterwards is accepted.
			_, err = srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(0))
			require.NoError(t, err)
		})
	}
}

// TestIAMServer_RequestDeletion_RequestedByIsTheCaller pins requested_by to
// the authenticated caller's account and refuses a call with no usable
// principal before the service is reached.
func TestIAMServer_RequestDeletion_RequestedByIsTheCaller(t *testing.T) {
	t.Run("a different requested_by is overridden", func(t *testing.T) {
		srv := newGDPRDeletionServer(t)
		req := deletionRequest(7)
		req.RequestedBy = "30099"

		resp, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), req)
		require.NoError(t, err)
		assert.Equal(t, "30021", resp.RequestedBy)
	})

	for _, tc := range []struct {
		name string
		ctx  context.Context
		want codes.Code
	}{
		{"no principal", callerContext("t1"), codes.Unauthenticated},
		{"unauthenticated principal", auth.SubjectIntoContext(callerContext("t1"),
			interfaces.Subject{ID: "30021", TenantID: "t1"}), codes.Unauthenticated},
		{"principal that names no account", sessionCallerContext("t1", "service-client"), codes.PermissionDenied},
	} {
		t.Run(tc.name+" is refused", func(t *testing.T) {
			srv, svc := newTestIAMServer(t)

			_, err := srv.RequestDeletion(tc.ctx, deletionRequest(7))
			require.Error(t, err)
			assert.Equal(t, tc.want, status.Code(err))
			svc.AssertNotCalled(t, "RequestDeletion", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		})
	}

	t.Run("no resolver is refused", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		srv.SetCallerAccounts(nil)

		_, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(7))
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
		svc.AssertNotCalled(t, "RequestDeletion", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})
}

// TestIAMServer_CancelDeletion_CancelledByIsTheCaller pins cancelled_by to
// the authenticated caller's account and refuses a call with no principal
// before the service is reached.
func TestIAMServer_CancelDeletion_CancelledByIsTheCaller(t *testing.T) {
	t.Run("a different cancelled_by is overridden", func(t *testing.T) {
		srv := newGDPRDeletionServer(t)
		created, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(7))
		require.NoError(t, err)

		_, err = srv.CancelDeletion(deletionCallerContext("t1", 30022),
			&iampb.CancelDeletionRequest{DeletionId: created.Id, CancelledBy: "30099"})
		require.NoError(t, err)

		got, err := srv.GetDeletionStatus(deletionCallerContext("t1", 30022),
			&iampb.GetDeletionStatusRequest{DeletionId: created.Id})
		require.NoError(t, err)
		assert.Equal(t, "DELETION_STATUS_CANCELLED", got.Status.String())
		assert.Equal(t, "30022", got.CancelledBy)
	})

	t.Run("no principal is refused", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)

		_, err := srv.CancelDeletion(callerContext("t1"), &iampb.CancelDeletionRequest{DeletionId: "d1", CancelledBy: "30021"})
		require.Error(t, err)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))
		svc.AssertNotCalled(t, "CancelDeletion", mock.Anything, mock.Anything, mock.Anything)
	})
}
