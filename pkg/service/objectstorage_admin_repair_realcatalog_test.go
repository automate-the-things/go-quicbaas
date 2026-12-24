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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// repairRealCatalogEnv holds the object storage and admin services built on
// one real catalog and one backend manager, plus the two storage stand-ins.
type repairRealCatalogEnv struct {
	svc     ObjectStorageService
	admin   ObjectStorageAdminService
	catalog catalog.CatalogManager
	local   *objstoreMockStorage
	replica *objstoreMockStorage
}

// createRealCatalogRepairServices builds ObjectStorageService and
// ObjectStorageAdminService on the same real catalog manager over the
// in-memory KV and the same backend manager, with a "local" primary backend
// and a "replica" backend. The storage mocks stand in for the backends only;
// RepairObject, ReplicateObject and the catalog are the real code.
func createRealCatalogRepairServices(t *testing.T) *repairRealCatalogEnv {
	t.Helper()

	storage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	require.NoError(t, err)
	realCatalog, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: storage})
	require.NoError(t, err)
	t.Cleanup(func() { _ = realCatalog.Close() })

	local := newObjstoreMockStorage()
	replica := newObjstoreMockStorage()
	backendMgr := newObjstoreMockBackendManager()
	backendMgr.AddBackend("local", local, &catalog.BackendConfig{
		Type:    "local",
		Enabled: true,
		Default: true,
		Tier:    catalog.TierHot,
	})
	backendMgr.AddBackend("replica", replica, &catalog.BackendConfig{
		Type:    "local",
		Enabled: true,
	})

	svc, err := NewObjectStorageService(realCatalog, backendMgr, newObjstoreMockConfigResolver(), nil, newObjstoreMockLogger())
	require.NoError(t, err)
	admin, err := NewObjectStorageAdminService(realCatalog, backendMgr, nil, newObjstoreMockLogger())
	require.NoError(t, err)

	return &repairRealCatalogEnv{svc: svc, admin: admin, catalog: realCatalog, local: local, replica: replica}
}

// putAndReplicate puts value under key as tenantID, replicates it to the
// "replica" backend and returns the replica's object ref from the catalog.
func (e *repairRealCatalogEnv) putAndReplicate(t *testing.T, tenantID, key, value string) string {
	t.Helper()
	isoPut(t, e.svc, tenantID, key, value, nil)
	_, err := e.svc.ReplicateObject(callerOf(tenantID), &ReplicateObjectRequest{Key: key, Targets: []string{"replica"}})
	require.NoError(t, err, "%s replicates %s", tenantID, key)

	entry, err := e.catalog.Get(callerOf(qrdbsdk.SystemTenantID), "tenant/"+tenantID+"/"+key)
	require.NoError(t, err)
	require.Len(t, entry.Replicas, 1, "%s's entry has one replica", tenantID)
	require.Equal(t, "replica", entry.Replicas[0].Store)
	return entry.Replicas[0].ObjectRef
}

func (e *repairRealCatalogEnv) corruptReplica(ref string) {
	e.replica.mu.Lock()
	defer e.replica.mu.Unlock()
	e.replica.objects[ref] = []byte("corrupt")
}

func (e *repairRealCatalogEnv) replicaBytes(ref string) []byte {
	e.replica.mu.RLock()
	defer e.replica.mu.RUnlock()
	return append([]byte(nil), e.replica.objects[ref]...)
}

func TestRepairObject_RealCatalog_TwoTenantsRepairOnlyTheirOwn(t *testing.T) {
	env := createRealCatalogRepairServices(t)

	refA := env.putAndReplicate(t, "tenant-a", "docs:shared.txt", "a's value")
	refB := env.putAndReplicate(t, "tenant-b", "docs:shared.txt", "b's value")
	require.NotEqual(t, refA, refB, "each tenant's replica has its own object")
	env.corruptReplica(refA)
	env.corruptReplica(refB)

	resp, err := env.admin.RepairObject(callerOf("tenant-a"), &RepairObjectRequest{Key: "docs:shared.txt"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "docs:shared.txt", resp.Key, "the response carries the caller's unscoped key")
	assert.Equal(t, []string{"replica"}, resp.RepairedLocations)
	assert.Equal(t, []byte("a's value"), env.replicaBytes(refA), "tenant-a's replica is restored from its own primary")
	assert.Equal(t, []byte("corrupt"), env.replicaBytes(refB), "tenant-a's repair leaves tenant-b's replica alone")

	resp, err = env.admin.RepairObject(callerOf("tenant-b"), &RepairObjectRequest{Key: "docs:shared.txt"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, []string{"replica"}, resp.RepairedLocations)
	assert.Equal(t, []byte("b's value"), env.replicaBytes(refB), "tenant-b's replica is restored from its own primary")
	assert.Equal(t, []byte("a's value"), env.replicaBytes(refA))
}

func TestRepairObject_RealCatalog_OtherTenantKeyIsNotFound(t *testing.T) {
	env := createRealCatalogRepairServices(t)

	env.putAndReplicate(t, "tenant-a", "docs:shared.txt", "a's value")
	refB := env.putAndReplicate(t, "tenant-b", "docs:shared.txt", "b's value")
	env.corruptReplica(refB)

	resp, err := env.admin.RepairObject(callerOf("tenant-a"), &RepairObjectRequest{Key: "tenant/tenant-b/docs:shared.txt"})
	require.Error(t, err)
	var qb *errors.QBError
	require.ErrorAs(t, err, &qb)
	assert.Equal(t, errors.ErrNotFound, qb.Code)
	assert.Nil(t, resp)
	assert.Equal(t, []byte("corrupt"), env.replicaBytes(refB), "tenant-b's replica is untouched")
}

func TestRepairObject_RealCatalog_EntryOwnedByAnotherTenantIsForbidden(t *testing.T) {
	env := createRealCatalogRepairServices(t)

	refA := env.putAndReplicate(t, "tenant-a", "docs:shared.txt", "a's value")
	env.corruptReplica(refA)

	err := env.catalog.Update(callerOf(qrdbsdk.SystemTenantID), "tenant/tenant-a/docs:shared.txt", func(e *catalog.CatalogEntry) error {
		e.TenantID = "tenant-b"
		return nil
	})
	require.NoError(t, err)

	resp, err := env.admin.RepairObject(callerOf("tenant-a"), &RepairObjectRequest{Key: "docs:shared.txt"})
	requireForbidden(t, err, "tenant-a repairs an entry owned by tenant-b")
	assert.Nil(t, resp)
	assert.Equal(t, []byte("corrupt"), env.replicaBytes(refA), "no backend is written on a refused repair")

	resp, err = env.admin.RepairObject(callerOf(qrdbsdk.SystemTenantID), &RepairObjectRequest{Key: "tenant/tenant-a/docs:shared.txt"})
	require.NoError(t, err, "the system scope repairs any entry")
	require.NotNil(t, resp)
	assert.Equal(t, []string{"replica"}, resp.RepairedLocations)
	assert.Equal(t, []byte("a's value"), env.replicaBytes(refA))
}
