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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// completionWriteError is the storage failure injected on the write that
// records a request as completed.
type completionWriteError struct{}

func (completionWriteError) Error() string { return "injected completion write failure" }

// completionFailingExportStorage refuses the write that marks an export
// completed, which GenerateExport cannot record on the request itself.
type completionFailingExportStorage struct {
	DataExportStorage
}

func (s *completionFailingExportStorage) UpdateExportRequest(ctx context.Context, req *DataExportRequest) error {
	if req.Status == DataExportStatusCompleted {
		return completionWriteError{}
	}
	return s.DataExportStorage.UpdateExportRequest(ctx, req)
}

func newCompletionFailingGDPRManager(t *testing.T) *GDPRManager {
	t.Helper()

	manager, err := NewGDPRManager(GDPRManagerDependencies{
		ConsentStorage:    NewMemoryConsentStorage(),
		DataExportStorage: &completionFailingExportStorage{DataExportStorage: NewMemoryDataExportStorage()},
		DeletionStorage:   NewMemoryDeletionStorage(),
		UserStorage:       NewMemoryStorage(),
		SessionStorage:    NewMemorySessionStorage(),
	})
	require.NoError(t, err)
	return manager
}

func TestProcessExportAsync_UnrecordedErrorMarksExportFailed(t *testing.T) {
	t.Parallel()
	manager := newCompletionFailingGDPRManager(t)
	ctx := context.Background()
	createTestUser(t, manager.deps.UserStorage, "tenant-async-export", 51)

	request, err := manager.deps.DataExportStorage.CreateExportRequest(ctx, CreateDataExportOptions{
		UserID: 51, TenantID: "tenant-async-export", RequestedBy: 51, Format: DataExportFormatJSON,
	})
	require.NoError(t, err)

	manager.processExportAsync(request.ID)

	updated, err := manager.GetExportStatus(tenantCtx("tenant-async-export"), request.ID)
	require.NoError(t, err)
	assert.Equal(t, DataExportStatusFailed, updated.Status)
	assert.Contains(t, updated.ErrorMessage, "injected completion write failure")
	assert.NotNil(t, updated.CompletedAt)
}

func TestMarkExportFailed_KeepsFinalStatus(t *testing.T) {
	t.Parallel()
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request, err := manager.deps.DataExportStorage.CreateExportRequest(ctx, CreateDataExportOptions{
		UserID: 52, TenantID: "tenant-final-export", RequestedBy: 52, Format: DataExportFormatJSON,
	})
	require.NoError(t, err)
	request.Status = DataExportStatusCompleted
	require.NoError(t, manager.deps.DataExportStorage.UpdateExportRequest(ctx, request))

	manager.markExportFailed(request.ID, "must not overwrite")

	updated, err := manager.GetExportStatus(tenantCtx("tenant-final-export"), request.ID)
	require.NoError(t, err)
	assert.Equal(t, DataExportStatusCompleted, updated.Status)
	assert.Empty(t, updated.ErrorMessage)
}

// errInjectedSessionList is the storage failure injected into a deletion's
// erasure.
var errInjectedSessionList = errors.New("injected session list failure")

// failingSessionListStorage cannot list a user's sessions, so a deletion's
// erasure fails at its session sweep.
type failingSessionListStorage struct {
	SessionStorage
}

func (s *failingSessionListStorage) GetSessionsByUser(context.Context, string, uint64) ([]*Session, error) {
	return nil, errInjectedSessionList
}

// TestProcessDeletionAsync_UnrecordedErrorMarksDeletionFailed: an error the
// erasure returns is recorded on the request, which ends failed with that
// error rather than left in processing.
func TestProcessDeletionAsync_UnrecordedErrorMarksDeletionFailed(t *testing.T) {
	t.Parallel()
	manager := newCompletionFailingGDPRManager(t)
	manager.deps.SessionStorage = &failingSessionListStorage{SessionStorage: manager.deps.SessionStorage}
	ctx := context.Background()
	createTestUser(t, manager.deps.UserStorage, "tenant-async-deletion", 53)

	request, err := manager.RequestDeletion(ctx, "tenant-async-deletion", 53, 53, "test reason", nil, nil, 30)
	require.NoError(t, err)

	_, err = manager.processDeletion(ctx, request.ID, time.Now().AddDate(0, 0, 31), false)
	require.Error(t, err)

	updated, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
	require.NoError(t, err)
	assert.Equal(t, DeletionStatusFailed, updated.Status)
	assert.Contains(t, updated.ErrorMessage, errInjectedSessionList.Error())
	assert.NotNil(t, updated.CompletedAt)
}

// TestMarkDeletionFailed_KeepsCancelledStatus: a cancelled deletion stays
// cancelled when it is processed; the refusal writes no failed status over it.
func TestMarkDeletionFailed_KeepsCancelledStatus(t *testing.T) {
	t.Parallel()
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request, err := manager.deps.DeletionStorage.CreateDeletionRequest(ctx, CreateDeletionRequestOptions{
		UserID: 54, TenantID: "tenant-cancelled-deletion", RequestedBy: 54,
	})
	require.NoError(t, err)
	request.Status = DeletionStatusCancelled
	require.NoError(t, manager.deps.DeletionStorage.UpdateDeletionRequest(ctx, request))

	_, err = manager.ProcessDeletion(ctx, request.ID)
	require.Error(t, err)

	updated, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
	require.NoError(t, err)
	assert.Equal(t, DeletionStatusCancelled, updated.Status)
	assert.Empty(t, updated.ErrorMessage)
}
