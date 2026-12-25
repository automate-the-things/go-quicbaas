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
	"io"
	"testing"
	"testing/iotest"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
)

const (
	keepDataTenant = "tenant-a"
	keepDataKey    = "docs:keep.txt"
	keepDataValue  = "the only good copy of this object"
)

// keepDataCatalog is a real catalog whose location writes can be made to
// fail.
type keepDataCatalog struct {
	catalog.CatalogManager

	addErr    error
	removeErr error
}

func (c *keepDataCatalog) AddLocation(ctx context.Context, key string, loc *catalog.StoreLocation) error {
	if c.addErr != nil {
		return c.addErr
	}
	return c.CatalogManager.AddLocation(ctx, key, loc)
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
