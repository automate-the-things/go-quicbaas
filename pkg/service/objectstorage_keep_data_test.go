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

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/iotest"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	keepDataTenant = "tenant-a"
	keepDataKey    = "docs:keep.txt"
	keepDataValue  = "the only good copy of this object"
)

// keepDataCatalog is a real catalog whose location writes, and the reads
// after one, can be made to fail.
type keepDataCatalog struct {
	catalog.CatalogManager

	addErr    error
	removeErr error
	// getErrAfterAdd fails every Get that follows a stored location.
	getErrAfterAdd error
	added          bool
}

func (c *keepDataCatalog) Get(ctx context.Context, key string) (*catalog.CatalogEntry, error) {
	if c.added && c.getErrAfterAdd != nil {
		return nil, c.getErrAfterAdd
	}
	return c.CatalogManager.Get(ctx, key)
}

func (c *keepDataCatalog) AddLocation(ctx context.Context, key string, loc *catalog.StoreLocation) error {
	if c.addErr != nil {
		return c.addErr
	}
	if err := c.CatalogManager.AddLocation(ctx, key, loc); err != nil {
		return err
	}
	c.added = true
	return nil
}

func (c *keepDataCatalog) RemoveLocation(ctx context.Context, key, store string) error {
	if c.removeErr != nil {
		return c.removeErr
	}
	return c.CatalogManager.RemoveLocation(ctx, key, store)
}

// keepDataEnv holds the object storage and admin services built on one real
// catalog and one backend manager with the backends "local" and "cold".
type keepDataEnv struct {
	svc      ObjectStorageService
	admin    ObjectStorageAdminService
	catalog  *keepDataCatalog
	backends *adminMockBackendManager
	local    *objstoreMockStorage
	cold     *objstoreMockStorage
}

func newKeepDataEnv(t *testing.T) *keepDataEnv {
	t.Helper()

	storage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	require.NoError(t, err)
	realCatalog, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: storage})
	require.NoError(t, err)
	t.Cleanup(func() { _ = realCatalog.Close() })

	env := &keepDataEnv{
		catalog:  &keepDataCatalog{CatalogManager: realCatalog},
		backends: newAdminMockBackendManager(),
		local:    newObjstoreMockStorage(),
		cold:     newObjstoreMockStorage(),
	}
	env.backends.AddBackend("local", env.local, &catalog.BackendConfig{
		Type:    "local",
		Enabled: true,
		Default: true,
		Tier:    catalog.TierHot,
	})
	env.backends.AddBackend("cold", env.cold, &catalog.BackendConfig{
		Type:    "local",
		Enabled: true,
	})

	env.svc, err = NewObjectStorageService(env.catalog, env.backends, newObjstoreMockConfigResolver(), nil, newObjstoreMockLogger())
	require.NoError(t, err)
	env.admin, err = NewObjectStorageAdminService(env.catalog, env.backends, nil, newObjstoreMockLogger())
	require.NoError(t, err)
	return env
}

// put stores the test object on "local".
func (e *keepDataEnv) put(t *testing.T) {
	t.Helper()
	isoPut(t, e.svc, keepDataTenant, keepDataKey, keepDataValue, nil)
	require.Equal(t, "local", e.entry(t).PrimaryStore.Store)
}

// putAndReplicate stores the test object on "local" and copies it to "cold".
func (e *keepDataEnv) putAndReplicate(t *testing.T) {
	t.Helper()
	e.put(t)
	resp, err := e.svc.ReplicateObject(callerOf(keepDataTenant), &ReplicateObjectRequest{Key: keepDataKey, Targets: []string{"cold"}})
	require.NoError(t, err)
	require.Equal(t, "completed", resp.Status)
	require.Equal(t, [][]byte{[]byte(keepDataValue)}, storedBlobs(e.cold))
}

// entry returns the test object's catalog entry.
func (e *keepDataEnv) entry(t *testing.T) *catalog.CatalogEntry {
	t.Helper()
	entry, err := e.catalog.CatalogManager.Get(callerOf(qrdbsdk.SystemTenantID), "tenant/"+keepDataTenant+"/"+keepDataKey)
	require.NoError(t, err)
	return entry
}

// updateEntry changes the test object's catalog entry.
func (e *keepDataEnv) updateEntry(t *testing.T, updater func(*catalog.CatalogEntry) error) {
	t.Helper()
	require.NoError(t, e.catalog.Update(callerOf(qrdbsdk.SystemTenantID), "tenant/"+keepDataTenant+"/"+keepDataKey, updater))
}

// requireReadable asserts that the test object reads back unchanged.
func (e *keepDataEnv) requireReadable(t *testing.T) {
	t.Helper()
	require.Equal(t, keepDataValue, string(isoGetValue(t, e.svc, keepDataTenant, keepDataKey)))
}

// storedBlobs returns the bytes of every object st holds.
func storedBlobs(st *objstoreMockStorage) [][]byte {
	st.mu.RLock()
	defer st.mu.RUnlock()
	var blobs [][]byte
	for _, data := range st.objects {
		blobs = append(blobs, append([]byte(nil), data...))
	}
	return blobs
}

// overwriteBlobs replaces the bytes of every object st holds.
func overwriteBlobs(st *objstoreMockStorage, value string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for ref := range st.objects {
		st.objects[ref] = []byte(value)
	}
}

// failReadsHalfway makes st return half of the test object, then an error.
func failReadsHalfway(st *objstoreMockStorage) {
	st.getWithContextFn = func(context.Context, string) (io.ReadCloser, error) {
		half := []byte(keepDataValue)[:len(keepDataValue)/2]
		return io.NopCloser(io.MultiReader(bytes.NewReader(half), iotest.ErrReader(errors.New("connection reset")))), nil
	}
}

// failWrites makes every write to st fail.
func failWrites(st *objstoreMockStorage) {
	st.putWithContextFn = func(context.Context, string, io.Reader) error {
		return errors.New("disk full")
	}
}

func TestReplicateObject_SourceReadErrorWritesNoReplica(t *testing.T) {
	env := newKeepDataEnv(t)
	env.put(t)
	failReadsHalfway(env.local)

	resp, err := env.svc.ReplicateObject(callerOf(keepDataTenant), &ReplicateObjectRequest{Key: keepDataKey, Targets: []string{"cold"}})
	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Empty(t, storedBlobs(env.cold), "nothing is written from a partial read")
	assert.Empty(t, env.entry(t).Replicas)
}

func TestRepairObject_SourceReadErrorLeavesReplicasUntouched(t *testing.T) {
	env := newKeepDataEnv(t)
	env.putAndReplicate(t)
	failReadsHalfway(env.local)

	resp, err := env.admin.RepairObject(callerOf(keepDataTenant), &RepairObjectRequest{Key: keepDataKey})
	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, [][]byte{[]byte(keepDataValue)}, storedBlobs(env.cold), "the good replica is not overwritten")
}

func TestRepairObject_SourceNotMatchingCatalogIsRefused(t *testing.T) {
	env := newKeepDataEnv(t)
	env.putAndReplicate(t)
	overwriteBlobs(env.local, "damaged")

	resp, err := env.admin.RepairObject(callerOf(keepDataTenant), &RepairObjectRequest{Key: keepDataKey})
	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, [][]byte{[]byte(keepDataValue)}, storedBlobs(env.cold), "the good replica is not overwritten")

	resp, err = env.admin.RepairObject(callerOf(keepDataTenant), &RepairObjectRequest{Key: keepDataKey, SourceLocation: "cold"})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, []string{"local"}, resp.RepairedLocations)
	assert.Equal(t, [][]byte{[]byte(keepDataValue)}, storedBlobs(env.local), "the primary is repaired from the good replica")
}

func TestRepairObject_FailedTargetIsNotSuccess(t *testing.T) {
	env := newKeepDataEnv(t)
	env.putAndReplicate(t)
	overwriteBlobs(env.cold, "damaged")
	failWrites(env.cold)

	resp, err := env.admin.RepairObject(callerOf(keepDataTenant), &RepairObjectRequest{Key: keepDataKey})
	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "cold")
	assert.Empty(t, resp.RepairedLocations)
}

func TestArchiveObject_FailedReplicationKeepsPrimary(t *testing.T) {
	tests := []struct {
		name      string
		target    string
		setup     func(t *testing.T, env *keepDataEnv)
		coldBlobs int
	}{
		{
			name:   "target not registered",
			target: "missing",
		},
		{
			name:   "target write fails",
			target: "cold",
			setup:  func(_ *testing.T, env *keepDataEnv) { failWrites(env.cold) },
		},
		{
			name:      "catalog write fails with an open outcome",
			target:    "cold",
			setup:     func(_ *testing.T, env *keepDataEnv) { env.catalog.addErr = errors.New("answer lost") },
			coldBlobs: 1,
		},
		{
			name:   "catalog write is rejected",
			target: "cold",
			setup:  func(_ *testing.T, env *keepDataEnv) { env.catalog.addErr = catalog.ErrCommitExpectationFailed },
		},
		{
			name:   "existing copy is not active",
			target: "cold",
			setup: func(t *testing.T, env *keepDataEnv) {
				env.updateEntry(t, func(e *catalog.CatalogEntry) error {
					e.AddReplica(catalog.StoreLocation{Store: "cold", ObjectRef: "unsynced", Status: catalog.LocationStatusFailed})
					return nil
				})
			},
		},
		{
			name:   "target is the current primary",
			target: "local",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newKeepDataEnv(t)
			env.put(t)
			if tt.setup != nil {
				tt.setup(t, env)
			}

			resp, err := env.svc.ArchiveObject(callerOf(keepDataTenant), &ArchiveObjectRequest{
				Key: keepDataKey, TargetStore: tt.target, DeleteFromPrimary: true,
			})
			assert.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, catalog.StatusActive, env.entry(t).Status)
			assert.Len(t, storedBlobs(env.cold), tt.coldBlobs)
			env.requireReadable(t)
		})
	}
}

func TestArchiveObject_CatalogReadFailureIsAnError(t *testing.T) {
	env := newKeepDataEnv(t)
	env.put(t)
	env.catalog.getErrAfterAdd = errors.New("catalog unavailable")

	resp, err := env.svc.ArchiveObject(callerOf(keepDataTenant), &ArchiveObjectRequest{
		Key: keepDataKey, TargetStore: "cold", DeleteFromPrimary: true,
	})
	assert.Error(t, err)
	assert.Nil(t, resp)

	env.catalog.getErrAfterAdd = nil
	assert.Equal(t, catalog.StatusActive, env.entry(t).Status)
	env.requireReadable(t)
}

// archiveWithoutPrimary archives the test object to "cold" and deletes its
// blob on "local".
func (e *keepDataEnv) archiveWithoutPrimary(t *testing.T) {
	t.Helper()
	resp, err := e.svc.ArchiveObject(callerOf(keepDataTenant), &ArchiveObjectRequest{
		Key: keepDataKey, TargetStore: "cold", DeleteFromPrimary: true,
	})
	require.NoError(t, err)
	require.True(t, resp.DeletedFromPrimary)
	require.Empty(t, storedBlobs(e.local))
}

func TestArchiveObject_DeleteFromPrimaryStaysReadableAndRestorable(t *testing.T) {
	env := newKeepDataEnv(t)
	env.put(t)
	env.archiveWithoutPrimary(t)

	env.requireReadable(t)
	entry := env.entry(t)
	assert.Equal(t, catalog.StatusArchived, entry.Status)
	assert.Equal(t, "cold", entry.PrimaryStore.Store)
	require.NotNil(t, entry.ArchiveStore)
	assert.Equal(t, "cold", entry.ArchiveStore.Store)
	assert.Empty(t, entry.Replicas)

	resp, err := env.svc.RestoreObject(callerOf(keepDataTenant), &RestoreObjectRequest{Key: keepDataKey, TargetBackend: "local"})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, [][]byte{[]byte(keepDataValue)}, storedBlobs(env.local))
	entry = env.entry(t)
	assert.Equal(t, catalog.StatusActive, entry.Status)
	assert.Equal(t, "local", entry.PrimaryStore.Store)
	env.requireReadable(t)
}

func TestRestoreObject_FailedCopyStaysArchived(t *testing.T) {
	env := newKeepDataEnv(t)
	env.put(t)
	env.archiveWithoutPrimary(t)
	failWrites(env.local)

	resp, err := env.svc.RestoreObject(callerOf(keepDataTenant), &RestoreObjectRequest{Key: keepDataKey, TargetBackend: "local"})
	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, catalog.StatusArchived, env.entry(t).Status)
	env.requireReadable(t)
}

func TestMigrateObject_ToCurrentPrimaryKeepsObject(t *testing.T) {
	env := newKeepDataEnv(t)
	env.put(t)

	steps := []struct {
		target  string
		deleted bool
	}{
		{target: "local", deleted: false},
		{target: "cold", deleted: true},
		{target: "cold", deleted: false},
	}
	for i, step := range steps {
		resp, err := env.svc.MigrateObject(callerOf(keepDataTenant), &MigrateObjectRequest{
			Key: keepDataKey, TargetBackend: step.target, DeleteFromSource: true,
		})
		require.NoError(t, err, "migration %d", i)
		assert.True(t, resp.Success, "migration %d", i)
		assert.Equal(t, step.target, resp.TargetBackend, "migration %d", i)
		assert.Equal(t, step.deleted, resp.DeletedFromSource, "migration %d", i)
		env.requireReadable(t)
	}
}

func TestMigrateObject_RemoveLocationFailureKeepsSource(t *testing.T) {
	env := newKeepDataEnv(t)
	env.put(t)
	env.catalog.removeErr = errors.New("catalog unavailable")

	resp, err := env.svc.MigrateObject(callerOf(keepDataTenant), &MigrateObjectRequest{
		Key: keepDataKey, TargetBackend: "cold", DeleteFromSource: true,
	})
	require.NoError(t, err)
	assert.False(t, resp.DeletedFromSource)
	assert.Equal(t, [][]byte{[]byte(keepDataValue)}, storedBlobs(env.local), "a source the catalog still names is kept")
	env.requireReadable(t)
}

func TestDeleteBackend_MigrateToNeverLosesObjects(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%t", force), func(t *testing.T) {
			env := newKeepDataEnv(t)
			env.put(t)

			resp, err := env.admin.DeleteBackend(tenantctx.WithSystem(context.Background()), &DeleteBackendRequest{
				Name: "local", MigrateTo: "cold", Force: force,
			})
			assert.Nil(t, resp)
			var qb *dberrors.QBError
			if assert.ErrorAs(t, err, &qb) {
				assert.Equal(t, dberrors.ErrUnimplemented, qb.Code)
			}
			var unsupported *api.BackendMigrationUnsupportedError
			if assert.ErrorAs(t, err, &unsupported) {
				assert.Equal(t, "local", unsupported.Backend)
				assert.Equal(t, "cold", unsupported.Target)
			}
			assert.Contains(t, env.backends.ListBackends(), "local")
			env.requireReadable(t)
		})
	}
}

func TestDeleteBackend_UsageErrorKeepsBackend(t *testing.T) {
	svc, catalogMgr, backendMgr := createTestAdminService(t)
	backendMgr.AddBackend("local", nil, &catalog.BackendConfig{Type: "local"})
	catalogMgr.getStoreUsageFn = func(context.Context, string) (*catalog.StoreUsage, error) {
		return nil, errors.New("catalog unavailable")
	}

	resp, err := svc.DeleteBackend(tenantctx.WithSystem(context.Background()), &DeleteBackendRequest{Name: "local"})
	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, backendMgr.ListBackends(), "local")
}
