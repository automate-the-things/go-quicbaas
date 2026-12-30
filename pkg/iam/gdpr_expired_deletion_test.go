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
	// failStatus, when set, limits the armed failure to writes of that status.
	failStatus DeletionStatus
	listErr    error
}

func (s *flakyDeletionStorage) armUpdateFailure(id string, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failID = id
	s.failLeft = times
	s.failStatus = ""
}

// armStatusWriteFailure fails the next writes of id that set status.
func (s *flakyDeletionStorage) armStatusWriteFailure(id string, status DeletionStatus, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failID = id
	s.failLeft = times
	s.failStatus = status
}

// injectedFailure reports and consumes an armed write failure for req.
func (s *flakyDeletionStorage) injectedFailure(req *DataDeletionRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.ID == s.failID && s.failLeft > 0 && (s.failStatus == "" || req.Status == s.failStatus) {
		s.failLeft--
		return errors.New("injected update failure")
	}
	return nil
}

func (s *flakyDeletionStorage) UpdateDeletionRequest(ctx context.Context, req *DataDeletionRequest) error {
	if err := s.injectedFailure(req); err != nil {
		return err
	}
	return s.DeletionStorage.UpdateDeletionRequest(ctx, req)
}

func (s *flakyDeletionStorage) UpdateDeletionRequestIf(ctx context.Context, req *DataDeletionRequest, cond func(current *DataDeletionRequest) bool) (bool, error) {
	if err := s.injectedFailure(req); err != nil {
		return false, err
	}
	return s.DeletionStorage.UpdateDeletionRequestIf(ctx, req, cond)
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

// interleavingDeletionStorage runs a hook once, just before the first write
// that moves a request to processing. The hook stands for another server
// acting on the same request between this server's read and its write.
type interleavingDeletionStorage struct {
	DeletionStorage

	mu   sync.Mutex
	hook func()
}

func (s *interleavingDeletionStorage) takeHook(req *DataDeletionRequest) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Status != DeletionStatusProcessing {
		return nil
	}
	hook := s.hook
	s.hook = nil
	return hook
}

func (s *interleavingDeletionStorage) UpdateDeletionRequest(ctx context.Context, req *DataDeletionRequest) error {
	if hook := s.takeHook(req); hook != nil {
		hook()
	}
	return s.DeletionStorage.UpdateDeletionRequest(ctx, req)
}

func (s *interleavingDeletionStorage) UpdateDeletionRequestIf(ctx context.Context, req *DataDeletionRequest, cond func(current *DataDeletionRequest) bool) (bool, error) {
	if hook := s.takeHook(req); hook != nil {
		hook()
	}
	return s.DeletionStorage.UpdateDeletionRequestIf(ctx, req, cond)
}

// newSharedGDPRManagers builds two managers, as on two servers, over the same
// storage.
func newSharedGDPRManagers(t *testing.T) (a, b *GDPRManager, storage *interleavingDeletionStorage, audit *MockGDPRAuditLogger) {
	t.Helper()

	audit = &MockGDPRAuditLogger{}
	storage = &interleavingDeletionStorage{DeletionStorage: NewMemoryDeletionStorage()}
	deps := GDPRManagerDependencies{
		ConsentStorage:    NewMemoryConsentStorage(),
		DataExportStorage: NewMemoryDataExportStorage(),
		DeletionStorage:   storage,
		UserStorage:       NewMemoryStorage(),
		SessionStorage:    NewMemorySessionStorage(),
		AuditLogger:       audit,
	}
	var err error
	a, err = NewGDPRManager(deps)
	require.NoError(t, err)
	b, err = NewGDPRManager(deps)
	require.NoError(t, err)
	return a, b, storage, audit
}

func TestProcessDeletion_ClaimIsAtomicAcrossManagers(t *testing.T) {
	ctx := context.Background()

	t.Run("cancel between read and claim", func(t *testing.T) {
		a, b, storage, audit := newSharedGDPRManagers(t)
		req := requestExpiredDeletion(t, a, "tenant-a", 601)

		var cancelErr error
		storage.hook = func() { cancelErr = b.CancelDeletion(tenantCtx("tenant-a"), req.ID, "602") }
		_, procErr := a.ProcessDeletion(ctx, req.ID)

		require.NoError(t, cancelErr)
		require.Error(t, procErr)
		assert.Equal(t, DeletionStatusCancelled, deletionStatus(t, a, req.ID))
		_, err := a.deps.UserStorage.GetUser(ctx, "tenant-a", 601)
		require.NoError(t, err, "a cancelled request must not erase the user")
		for _, e := range eventsWithAction(audit.GetEvents(), "data_deletion.completed") {
			assert.NotEqual(t, req.ID, e.Details["deletion_id"])
		}
	})

	t.Run("second processor between read and claim", func(t *testing.T) {
		a, b, storage, audit := newSharedGDPRManagers(t)
		req := requestExpiredDeletion(t, a, "tenant-a", 603)

		var bErr error
		storage.hook = func() { _, bErr = b.ProcessDeletion(ctx, req.ID) }
		_, procErr := a.ProcessDeletion(ctx, req.ID)

		require.NoError(t, bErr)
		require.Error(t, procErr)
		assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, a, req.ID))
		var completed []GDPRAuditEvent
		for _, e := range eventsWithAction(audit.GetEvents(), "data_deletion.completed") {
			if e.Details["deletion_id"] == req.ID {
				completed = append(completed, e)
			}
		}
		assert.Len(t, completed, 1, "the deletion completes exactly once")
	})
}

// TestProcessDeletion_ClaimRefusesARevisedRequest pins that the claim lands
// only over the request revision the worker validated: a pending request
// corrected between the worker's read and its claim is left as corrected,
// and nothing is erased.
func TestProcessDeletion_ClaimRefusesARevisedRequest(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name   string
		userID uint64
		revise func(r *DataDeletionRequest)
		check  func(t *testing.T, r *DataDeletionRequest)
	}{
		{
			name:   "deadline moved later",
			userID: 611,
			revise: func(r *DataDeletionRequest) {
				later := time.Now().Add(30 * 24 * time.Hour)
				r.GracePeriodEndsAt = &later
			},
			check: func(t *testing.T, r *DataDeletionRequest) {
				require.NotNil(t, r.GracePeriodEndsAt)
				assert.True(t, r.GracePeriodEndsAt.After(time.Now().Add(29*24*time.Hour)), "the moved deadline stays")
			},
		},
		{
			name:   "authorization removed",
			userID: 612,
			revise: func(r *DataDeletionRequest) { r.Authorization = nil },
			check: func(t *testing.T, r *DataDeletionRequest) {
				assert.Nil(t, r.Authorization, "the removed authorization stays removed")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, _, storage, _ := newSharedGDPRManagers(t)
			req := requestExpiredDeletion(t, a, "tenant-a", tc.userID)

			var hookErr error
			storage.hook = func() {
				stored, err := storage.DeletionStorage.GetDeletionRequest(ctx, req.ID)
				if err != nil {
					hookErr = err
					return
				}
				tc.revise(stored)
				hookErr = storage.DeletionStorage.UpdateDeletionRequest(ctx, stored)
			}
			_, procErr := a.ProcessDeletion(ctx, req.ID)

			require.NoError(t, hookErr)
			require.Error(t, procErr, "the claim must not land over a revised request")
			stored, err := storage.DeletionStorage.GetDeletionRequest(ctx, req.ID)
			require.NoError(t, err)
			assert.Equal(t, DeletionStatusPending, stored.Status)
			assert.Nil(t, stored.StartedAt)
			tc.check(t, stored)
			_, err = a.deps.UserStorage.GetUser(ctx, "tenant-a", tc.userID)
			require.NoError(t, err, "a revised request must not erase the user")
		})
	}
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

	request, err := manager.deps.DeletionStorage.GetDeletionRequest(context.Background(), id)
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
	require.NoError(t, manager.CancelDeletion(tenantCtx("tenant-a"), cancelled.ID, "301"))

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

// setProcessing stores req as claimed at startedAt.
func setProcessing(t *testing.T, manager *GDPRManager, id string, startedAt time.Time) {
	t.Helper()

	stored, err := manager.deps.DeletionStorage.GetDeletionRequest(context.Background(), id)
	require.NoError(t, err)
	stored.Status = DeletionStatusProcessing
	stored.StartedAt = &startedAt
	require.NoError(t, manager.deps.DeletionStorage.UpdateDeletionRequest(context.Background(), stored))
}

func TestProcessExpiredDeletions_ReclaimsAbandonedProcessing(t *testing.T) {
	ctx := context.Background()

	t.Run("final write failed", func(t *testing.T) {
		manager, _, storage := newFlakyGDPRManager(t)
		req := requestExpiredDeletion(t, manager, "tenant-a", 701)
		storage.armStatusWriteFailure(req.ID, DeletionStatusCompleted, 1)

		now := time.Now()
		report, err := manager.ProcessExpiredDeletions(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 0, report.Processed)
		assert.Equal(t, 1, report.Failed)
		assert.Equal(t, DeletionStatusProcessing, deletionStatus(t, manager, req.ID))

		report, err = manager.ProcessExpiredDeletions(ctx, now.Add(2*time.Hour))
		require.NoError(t, err)
		assert.Equal(t, 1, report.Processed)
		assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, req.ID))
	})

	t.Run("in-flight claim left alone", func(t *testing.T) {
		manager, _, _ := newFlakyGDPRManager(t)
		req := requestExpiredDeletion(t, manager, "tenant-a", 702)
		now := time.Now()
		setProcessing(t, manager, req.ID, now)

		report, err := manager.ProcessExpiredDeletions(ctx, now.Add(time.Minute))
		require.NoError(t, err)
		assert.Equal(t, 0, report.Processed)
		assert.Equal(t, 0, report.Failed)
		assert.Equal(t, DeletionStatusProcessing, deletionStatus(t, manager, req.ID))
		_, err = manager.deps.UserStorage.GetUser(ctx, "tenant-a", 702)
		require.NoError(t, err, "an in-flight claim must not be erased again")
	})

	t.Run("crashed server", func(t *testing.T) {
		manager, _, _ := newFlakyGDPRManager(t)
		req := requestExpiredDeletion(t, manager, "tenant-a", 703)
		now := time.Now()
		setProcessing(t, manager, req.ID, now.Add(-2*time.Hour))

		report, err := manager.ProcessExpiredDeletions(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 1, report.Processed)
		assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, req.ID))
		_, err = manager.deps.UserStorage.GetUser(ctx, "tenant-a", 703)
		require.Error(t, err, "the abandoned erasure must be finished")
	})
}

func TestProcessExpiredDeletions_SealedTenantDoesNotBlockOthers(t *testing.T) {
	ctx := context.Background()

	kv := newRoutingTestKV()
	kv.barrierTenant("globex")
	kv.barrierTenant("acme")
	manager, err := NewGDPRManager(GDPRManagerDependencies{
		ConsentStorage:    NewMemoryConsentStorage(),
		DataExportStorage: NewMemoryDataExportStorage(),
		DeletionStorage:   NewBackendDeletionStorage(kv, staticTenantLister{ids: []string{"globex", "acme"}}),
		UserStorage:       NewMemoryStorage(),
		SessionStorage:    NewMemorySessionStorage(),
		AuditLogger:       &MockGDPRAuditLogger{},
	})
	require.NoError(t, err)

	req := requestExpiredDeletion(t, manager, "acme", 801)
	kv.sealTenant("globex")

	report, err := manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, report.Processed)
	assert.Equal(t, 1, report.FailedTenants, "the sealed tenant is reported")
	assert.Equal(t, DeletionStatusCompleted, deletionStatus(t, manager, req.ID))
	_, err = manager.deps.UserStorage.GetUser(ctx, "acme", 801)
	require.Error(t, err, "the healthy tenant's expired request must be erased")
}

// failingSessionList refuses to list a user's sessions.
type failingSessionList struct {
	SessionStorage
}

func (failingSessionList) GetSessionsByUser(context.Context, string, uint64) ([]*Session, error) {
	return nil, errors.New("session store unavailable")
}

// secondConsentDeleteFails removes the first consent it is asked to and
// refuses every later one.
type secondConsentDeleteFails struct {
	ConsentStorage
	mu    sync.Mutex
	calls int
}

func (s *secondConsentDeleteFails) DeleteConsent(ctx context.Context, id string) error {
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()
	if n > 1 {
		return errors.New("consent store unavailable")
	}
	return s.ConsentStorage.DeleteConsent(ctx, id)
}

func newSweepManager(t *testing.T, sessions SessionStorage, consents ConsentStorage) *GDPRManager {
	t.Helper()

	manager, err := NewGDPRManager(GDPRManagerDependencies{
		ConsentStorage:    consents,
		DataExportStorage: NewMemoryDataExportStorage(),
		DeletionStorage:   NewMemoryDeletionStorage(),
		UserStorage:       NewMemoryStorage(),
		SessionStorage:    sessions,
		AuditLogger:       &MockGDPRAuditLogger{},
	})
	require.NoError(t, err)
	return manager
}

// assertSweepFailed checks that the sweep reported the request failed, left
// it short of completed and recorded no summary claiming removals.
func assertSweepFailed(t *testing.T, manager *GDPRManager, id string) {
	t.Helper()

	report, err := manager.ProcessExpiredDeletions(context.Background(), time.Now())
	require.NoError(t, err)
	assert.Equal(t, ExpiredDeletionReport{Processed: 0, Failed: 1}, report)

	request, err := manager.GetDeletionStatus(tenantCtx("tenant-a"), id)
	require.NoError(t, err)
	assert.NotEqual(t, DeletionStatusCompleted, request.Status, "an erasure that left data behind is not completed")
	assert.Nil(t, request.DeletedDataSummary, "no summary may count removals that did not happen")
}

func TestProcessExpiredDeletions_FailedSessionListIsNotCompleted(t *testing.T) {
	sessions := NewMemorySessionStorage()
	manager := newSweepManager(t, failingSessionList{SessionStorage: sessions}, NewMemoryConsentStorage())
	createTestSession(t, sessions, "tenant-a", 101)
	request := requestExpiredDeletion(t, manager, "tenant-a", 101)

	assertSweepFailed(t, manager, request.ID)

	left, err := sessions.GetSessionsByUser(context.Background(), "tenant-a", 101)
	require.NoError(t, err)
	assert.Len(t, left, 1, "the session the sweep could not list is still there")
}

func TestProcessExpiredDeletions_FailedConsentDeleteIsNotCompleted(t *testing.T) {
	inner := NewMemoryConsentStorage()
	consents := &secondConsentDeleteFails{ConsentStorage: inner}
	manager := newSweepManager(t, NewMemorySessionStorage(), consents)
	ctx := context.Background()
	for _, purpose := range []ConsentPurpose{ConsentPurposeMarketing, ConsentPurposeAnalytics} {
		_, err := manager.GrantConsent(ctx, "tenant-a", 101, purpose, "1.0", nil, "", "")
		require.NoError(t, err)
	}
	request := requestExpiredDeletion(t, manager, "tenant-a", 101)

	assertSweepFailed(t, manager, request.ID)

	left, err := inner.GetUserConsents(ctx, "tenant-a", 101)
	require.NoError(t, err)
	assert.Len(t, left, 1, "one consent survived the failed delete")
	_, err = manager.deps.UserStorage.GetUser(ctx, "tenant-a", 101)
	require.NoError(t, err, "the profile is not erased once a consent could not be")
}
