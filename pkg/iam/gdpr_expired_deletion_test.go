// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

// flakyDeletionStorage wraps a DeletionStorage and fails the next
// UpdateDeletionRequest for one armed ID, or every listing when listErr is set.
type flakyDeletionStorage struct {
	DeletionStorage

	mu       sync.Mutex
	failID   string
	failLeft int
	listErr  error
}

func (s *flakyDeletionStorage) armUpdateFailure(id string, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failID = id
	s.failLeft = times
}

func (s *flakyDeletionStorage) UpdateDeletionRequest(ctx context.Context, req *DataDeletionRequest) error {
	s.mu.Lock()
	if req.ID == s.failID && s.failLeft > 0 {
		s.failLeft--
		s.mu.Unlock()
		return errors.New("injected update failure")
	}
	s.mu.Unlock()
	return s.DeletionStorage.UpdateDeletionRequest(ctx, req)
}

func (s *flakyDeletionStorage) ListDeletionRequests(ctx context.Context, opts ListDeletionRequestsOptions) ([]*DataDeletionRequest, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.DeletionStorage.ListDeletionRequests(ctx, opts)
}

func newFlakyGDPRManager(t *testing.T) (*GDPRManager, *MockGDPRAuditLogger, *flakyDeletionStorage) {
	t.Helper()

	auditLogger := &MockGDPRAuditLogger{}
	storage := &flakyDeletionStorage{DeletionStorage: NewMemoryDeletionStorage()}
	manager, err := NewGDPRManager(GDPRManagerDependencies{
		ConsentStorage:    NewMemoryConsentStorage(),
		DataExportStorage: NewMemoryDataExportStorage(),
		DeletionStorage:   storage,
		UserStorage:       NewMemoryStorage(),
		SessionStorage:    NewMemorySessionStorage(),
		AuditLogger:       auditLogger,
	})
	require.NoError(t, err)
	return manager, auditLogger, storage
}

// requestExpiredDeletion creates a user and a pending deletion request for it
// whose grace window has already ended.
func requestExpiredDeletion(t *testing.T, manager *GDPRManager, tenantID string, userID uint64) *DataDeletionRequest {
	t.Helper()

	createTestUser(t, manager.deps.UserStorage, tenantID, userID)
	request, err := manager.RequestDeletion(context.Background(), tenantID, userID, userID, "", nil, nil, 1)
	require.NoError(t, err)
	endGracePeriod(t, manager, request)
	return request
}

func deletionStatus(t *testing.T, manager *GDPRManager, id string) DeletionStatus {
	t.Helper()

	request, err := manager.GetDeletionStatus(context.Background(), id)
	require.NoError(t, err)
	return request.Status
}

func eventsWithAction(events []GDPRAuditEvent, action string) []GDPRAuditEvent {
	var out []GDPRAuditEvent
	for _, e := range events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func TestProcessExpiredDeletions_ProcessesExpiredAcrossTenants(t *testing.T) {
	manager, auditLogger := createTestGDPRManager(t)
	ctx := context.Background()

	expiredA := requestExpiredDeletion(t, manager, "tenant-a", 101)
	expiredB := requestExpiredDeletion(t, manager, "tenant-b", 201)

	createTestUser(t, manager.deps.UserStorage, "tenant-b", 202)
	inWindow, err := manager.RequestDeletion(ctx, "tenant-b", 202, 202, "", nil, nil, 1)
	require.NoError(t, err)

	auditLogger.Clear()

	report, err := manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, ExpiredDeletionReport{Processed: 2, Failed: 0}, report)

	assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, expiredA.ID))
	assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, expiredB.ID))
	assert.Equal(t, DeletionStatusPending, deletionStatus(t, manager, inWindow.ID))

	_, err = manager.deps.UserStorage.GetUser(ctx, "tenant-a", 101)
	require.Error(t, err)
	_, err = manager.deps.UserStorage.GetUser(ctx, "tenant-b", 202)
	require.NoError(t, err)

	completed := eventsWithAction(auditLogger.GetEvents(), "data_deletion.completed")
	require.Len(t, completed, 2)
	tenants := []string{completed[0].TenantID, completed[1].TenantID}
	assert.ElementsMatch(t, []string{"tenant-a", "tenant-b"}, tenants)
}

func TestProcessExpiredDeletions_LeavesNonPendingUntouched(t *testing.T) {
	manager, auditLogger := createTestGDPRManager(t)
	ctx := context.Background()

	cancelled := requestExpiredDeletion(t, manager, "tenant-a", 301)
	require.NoError(t, manager.CancelDeletion(ctx, cancelled.ID, "301"))

	completed := requestExpiredDeletion(t, manager, "tenant-a", 302)
	failed := requestExpiredDeletion(t, manager, "tenant-a", 303)
	for id, status := range map[string]DeletionStatus{
		completed.ID: DeletionStatusCompleted,
		failed.ID:    DeletionStatusFailed,
	} {
		stored, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, id)
		require.NoError(t, err)
		stored.Status = status
		require.NoError(t, manager.deps.DeletionStorage.UpdateDeletionRequest(ctx, stored))
	}

	auditLogger.Clear()

	report, err := manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, ExpiredDeletionReport{}, report)

	assert.Equal(t, DeletionStatusCancelled, deletionStatus(t, manager, cancelled.ID))
	assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, completed.ID))
	assert.Equal(t, DeletionStatusFailed, deletionStatus(t, manager, failed.ID))

	for _, userID := range []uint64{301, 302, 303} {
		_, err := manager.deps.UserStorage.GetUser(ctx, "tenant-a", userID)
		require.NoError(t, err, "user %d must not be erased", userID)
	}
	assert.Empty(t, auditLogger.GetEvents())
}

func TestProcessExpiredDeletions_RetriesFailedStatusWriteOnNextPass(t *testing.T) {
	manager, auditLogger, storage := newFlakyGDPRManager(t)
	ctx := context.Background()

	flaky := requestExpiredDeletion(t, manager, "tenant-a", 401)
	healthy := requestExpiredDeletion(t, manager, "tenant-b", 402)

	storage.armUpdateFailure(flaky.ID, 1)
	auditLogger.Clear()

	report, err := manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, ExpiredDeletionReport{Processed: 1, Failed: 1}, report)
	assert.Equal(t, DeletionStatusPending, deletionStatus(t, manager, flaky.ID))
	assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, healthy.ID))

	failedEvents := eventsWithAction(auditLogger.GetEvents(), "data_deletion.failed")
	require.Len(t, failedEvents, 1)
	assert.Equal(t, "tenant-a", failedEvents[0].TenantID)
	assert.Equal(t, "401", failedEvents[0].UserID)
	assert.Equal(t, flaky.ID, failedEvents[0].Details["deletion_id"])
	assert.Equal(t, "401", failedEvents[0].Details["subject_user_id"])

	report, err = manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, ExpiredDeletionReport{Processed: 1, Failed: 0}, report)
	assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, flaky.ID))
}

func TestProcessExpiredDeletions_ListErrorIsReturned(t *testing.T) {
	manager, auditLogger, storage := newFlakyGDPRManager(t)
	ctx := context.Background()

	expired := requestExpiredDeletion(t, manager, "tenant-a", 501)
	storage.listErr = errors.New("injected list failure")
	auditLogger.Clear()

	report, err := manager.ProcessExpiredDeletions(ctx, time.Now())
	require.Error(t, err)
	assert.Equal(t, ExpiredDeletionReport{}, report)
	assert.Equal(t, DeletionStatusPending, deletionStatus(t, manager, expired.ID))
	assert.Empty(t, auditLogger.GetEvents())
}
