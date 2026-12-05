package backup

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackupManager_HasBackupData(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)
	ctx := context.Background()

	b, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	has, err := manager.HasBackupData(ctx, b.ID)
	require.NoError(t, err)
	assert.True(t, has, "a created backup has data")

	has, err = manager.HasBackupData(ctx, "unknown-backup")
	require.NoError(t, err, "a missing data key is not an error")
	assert.False(t, has)

	_, err = manager.HasBackupData(ctx, "")
	require.Error(t, err, "an empty ID must be refused")

	require.NoError(t, manager.Close())
	_, err = manager.HasBackupData(ctx, b.ID)
	var closed *ManagerClosedError
	assert.ErrorAs(t, err, &closed)
}

func TestBackupManager_DeleteBackup_RetryRemovesOrphanedData(t *testing.T) {
	manager, _, mockBackend := setupTestBackupManager(t)
	ctx := context.Background()

	b, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// The state a delete leaves when its data delete fails after the
	// metadata delete succeeded.
	require.NoError(t, mockBackend.DeleteWithContext(ctx, manager.metadataKey(b.ID)))

	_, err = manager.GetBackup(ctx, b.ID)
	var notFound *BackupNotFoundError
	require.ErrorAs(t, err, &notFound)

	has, err := manager.HasBackupData(ctx, b.ID)
	require.NoError(t, err)
	require.True(t, has, "the orphaned data is still in the store")

	require.NoError(t, manager.DeleteBackup(ctx, b.ID))

	has, err = manager.HasBackupData(ctx, b.ID)
	require.NoError(t, err)
	assert.False(t, has, "a retried delete removes the orphaned data")
}
