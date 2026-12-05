package iam

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeUnauthorizedDeletion stores a pending, expired deletion request for
// a fresh user straight through the storage, without the authorization
// record RequestDeletion writes: a request filed before the record existed,
// or written by any other path.
func writeUnauthorizedDeletion(t *testing.T, manager *GDPRManager, tenantID string, userID uint64) *DataDeletionRequest {
	t.Helper()

	createTestUser(t, manager.deps.UserStorage, tenantID, userID)
	request, err := manager.deps.DeletionStorage.CreateDeletionRequest(context.Background(), CreateDeletionRequestOptions{
		UserID:          userID,
		TenantID:        tenantID,
		RequestedBy:     userID,
		GracePeriodDays: 1,
	})
	require.NoError(t, err)
	require.Nil(t, request.Authorization)
	endGracePeriod(t, manager, request)
	return request
}

func assertUserPresent(t *testing.T, manager *GDPRManager, tenantID string, userID uint64) {
	t.Helper()
	_, err := manager.deps.UserStorage.GetUser(context.Background(), tenantID, userID)
	require.NoError(t, err, "the user must not be erased")
}

func TestProcessDeletion_RefusedWithoutAuthorizationRecord(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request := writeUnauthorizedDeletion(t, manager, "tenant-a", 301)

	_, err := manager.ProcessDeletion(ctx, request.ID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDeletionNotAuthorized), "err = %v, want ErrDeletionNotAuthorized", err)
	assertUserPresent(t, manager, "tenant-a", 301)

	stored, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
	require.NoError(t, err)
	assert.Equal(t, DeletionStatusFailed, stored.Status)
	assert.Contains(t, stored.ErrorMessage, "authorization record")
	assert.NotNil(t, stored.CompletedAt)

	report, err := manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 0, report.Processed)
	assertUserPresent(t, manager, "tenant-a", 301)

	// A sweep-only run refuses a second such request and counts it failed.
	second := writeUnauthorizedDeletion(t, manager, "tenant-a", 302)
	report, err = manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, ExpiredDeletionReport{Processed: 0, Failed: 1}, report)
	assertUserPresent(t, manager, "tenant-a", 302)
	assert.Equal(t, DeletionStatusFailed, deletionStatus(t, manager, second.ID))
}

func TestProcessDeletion_RefusedWhenRecordDoesNotMatch(t *testing.T) {
	cases := []struct {
		name    string
		rewrite func(a *DeletionAuthorization)
	}{
		{name: "subject", rewrite: func(a *DeletionAuthorization) { a.SubjectUserID = 999 }},
		{name: "tenant", rewrite: func(a *DeletionAuthorization) { a.TenantID = "tenant-other" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _ := createTestGDPRManager(t)
			ctx := context.Background()

			request := requestExpiredDeletion(t, manager, "tenant-a", 401)
			stored, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
			require.NoError(t, err)
			require.NotNil(t, stored.Authorization)
			tc.rewrite(stored.Authorization)
			require.NoError(t, manager.deps.DeletionStorage.UpdateDeletionRequest(ctx, stored))

			_, err = manager.ProcessDeletion(ctx, request.ID)
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrDeletionNotAuthorized), "err = %v, want ErrDeletionNotAuthorized", err)
			assertUserPresent(t, manager, "tenant-a", 401)
		})
	}
}

// readFailingDeletionStorage fails every GetDeletionRequest and counts the
// conditional writes that reach it.
type readFailingDeletionStorage struct {
	DeletionStorage

	mu     sync.Mutex
	writes int
}

func (s *readFailingDeletionStorage) GetDeletionRequest(context.Context, string) (*DataDeletionRequest, error) {
	return nil, errors.New("injected read failure")
}

func (s *readFailingDeletionStorage) UpdateDeletionRequestIf(ctx context.Context, req *DataDeletionRequest, cond func(*DataDeletionRequest) bool) (bool, error) {
	s.mu.Lock()
	s.writes++
	s.mu.Unlock()
	return s.DeletionStorage.UpdateDeletionRequestIf(ctx, req, cond)
}

func TestProcessDeletion_RefusedWhenRecordReadFails(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request := requestExpiredDeletion(t, manager, "tenant-a", 501)
	failing := &readFailingDeletionStorage{DeletionStorage: manager.deps.DeletionStorage}
	manager.deps.DeletionStorage = failing

	_, err := manager.ProcessDeletion(ctx, request.ID)
	require.Error(t, err)
	assertUserPresent(t, manager, "tenant-a", 501)
	failing.mu.Lock()
	defer failing.mu.Unlock()
	assert.Equal(t, 0, failing.writes, "no write may follow a failed read")
}

func TestProcessDeletion_ProceedsWithAuthorizationRecord(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request := requestExpiredDeletion(t, manager, "tenant-a", 601)
	stored, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
	require.NoError(t, err)
	require.NotNil(t, stored.Authorization)
	assert.Equal(t, uint64(601), stored.Authorization.SubjectUserID)
	assert.Equal(t, "tenant-a", stored.Authorization.TenantID)
	assert.Equal(t, uint64(601), stored.Authorization.RequestedBy)
	assert.Equal(t, "self", stored.Authorization.Grant)
	assert.False(t, stored.Authorization.RecordedAt.IsZero())

	createTestUser(t, manager.deps.UserStorage, "tenant-a", 602)
	byAdmin, err := manager.RequestDeletion(ctx, "tenant-a", 602, 700, "", nil, nil, 1)
	require.NoError(t, err)
	storedAdmin, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, byAdmin.ID)
	require.NoError(t, err)
	require.NotNil(t, storedAdmin.Authorization)
	assert.Equal(t, uint64(700), storedAdmin.Authorization.RequestedBy)
	assert.Equal(t, "tenants:delete", storedAdmin.Authorization.Grant)

	_, err = manager.ProcessDeletion(ctx, request.ID)
	require.NoError(t, err)
	_, err = manager.deps.UserStorage.GetUser(ctx, "tenant-a", 601)
	require.Error(t, err, "the user must be erased")
}
