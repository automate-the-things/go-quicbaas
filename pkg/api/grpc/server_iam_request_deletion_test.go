package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// gracePeriodRecordingIAMService records the grace period RequestDeletion
// hands the service. Every other method is the nil embedded interface and
// panics if reached.
type gracePeriodRecordingIAMService struct {
	IAMService
	called          bool
	gracePeriodDays int
}

func (s *gracePeriodRecordingIAMService) RequestDeletion(_ context.Context, tenantID string, userID, requestedBy uint64, _ string, _, _ []string, gracePeriodDays int) (*iam.DataDeletionRequest, error) {
	s.called = true
	s.gracePeriodDays = gracePeriodDays
	return &iam.DataDeletionRequest{ID: "del-1", TenantID: tenantID, UserID: userID, RequestedBy: requestedBy}, nil
}

// TestGRPC_RequestDeletionNeverSelectsImmediateErasure pins that the gRPC
// deletion request always keeps a grace period. A grace period of zero makes
// the GDPR manager erase the user's data at once, which is ProcessDeletion's
// work, and proto3 sends zero whenever the caller omits the field. The
// caller is authenticated as the account the request names, since a deletion
// request is recorded under the caller's own account.
func TestGRPC_RequestDeletionNeverSelectsImmediateErasure(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		grace int32
		want  int
	}{
		{name: "omitted", grace: 0, want: 0},
		{name: "explicit", grace: 7, want: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &gracePeriodRecordingIAMService{}
			srv := NewIAMServer(svc, log)
			srv.SetCallerAccounts(userIDCallerAccounts{})
			_, err := srv.RequestDeletion(deletionCallerContext("acme", 42), &iampb.RequestDeletionRequest{
				TenantId:        "acme",
				UserId:          "42",
				RequestedBy:     "42",
				GracePeriodDays: tc.grace,
			})
			require.NoError(t, err)
			require.True(t, svc.called)
			assert.Equal(t, tc.want, svc.gracePeriodDays)
		})
	}

	t.Run("negative", func(t *testing.T) {
		svc := &gracePeriodRecordingIAMService{}
		srv := NewIAMServer(svc, log)
		srv.SetCallerAccounts(userIDCallerAccounts{})
		_, err := srv.RequestDeletion(deletionCallerContext("acme", 42), &iampb.RequestDeletionRequest{
			TenantId:        "acme",
			UserId:          "42",
			RequestedBy:     "42",
			GracePeriodDays: -1,
		})
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		assert.False(t, svc.called, "a refused request reached the GDPR manager")
	})
}

// A deletion request filed for another user takes tenants:delete (not
// users:delete, which DeleteUser takes: an erasure removes every category of
// the account's data); erasing one's own account needs nothing more.
func TestIAMServer_RequestDeletion_OtherUserNeedsDeletePermission(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)

	withChecker := func(ctx context.Context, asked *[]string, allow bool) context.Context {
		check := grantChecker(func(_ context.Context, resource, action string) error {
			*asked = append(*asked, resource+":"+action)
			if allow {
				return nil
			}
			return status.Error(codes.PermissionDenied, "permission denied")
		})
		return ContextWithCallerGrantDecider(ctx, iam.CallerGrantDecider(check))
	}
	request := func(userID string) *iampb.RequestDeletionRequest {
		return &iampb.RequestDeletionRequest{TenantId: "acme", UserId: userID, RequestedBy: "30021", GracePeriodDays: 7}
	}

	t.Run("other user, denied", func(t *testing.T) {
		svc := &gracePeriodRecordingIAMService{}
		srv := NewIAMServer(svc, log)
		srv.SetCallerAccounts(userIDCallerAccounts{})
		var asked []string
		_, err := srv.RequestDeletion(withChecker(deletionCallerContext("acme", 30021), &asked, false), request("30001"))
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, svc.called, "a refused request reached the GDPR manager")
		assert.Equal(t, []string{"tenants:delete"}, asked)
	})
	t.Run("other user, no checker bound", func(t *testing.T) {
		svc := &gracePeriodRecordingIAMService{}
		srv := NewIAMServer(svc, log)
		srv.SetCallerAccounts(userIDCallerAccounts{})
		_, err := srv.RequestDeletion(sessionOwnerContext("acme", 30021), request("30001"))
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, svc.called, "a refused request reached the GDPR manager")
	})
	t.Run("other user, allowed", func(t *testing.T) {
		svc := &gracePeriodRecordingIAMService{}
		srv := NewIAMServer(svc, log)
		srv.SetCallerAccounts(userIDCallerAccounts{})
		var asked []string
		_, err := srv.RequestDeletion(withChecker(deletionCallerContext("acme", 30021), &asked, true), request("30001"))
		require.NoError(t, err)
		assert.True(t, svc.called)
		assert.Equal(t, []string{"tenants:delete"}, asked)
	})
	t.Run("self, no checker bound", func(t *testing.T) {
		svc := &gracePeriodRecordingIAMService{}
		srv := NewIAMServer(svc, log)
		srv.SetCallerAccounts(userIDCallerAccounts{})
		_, err := srv.RequestDeletion(sessionOwnerContext("acme", 30021), request("30021"))
		require.NoError(t, err)
		assert.True(t, svc.called)
	})
}
