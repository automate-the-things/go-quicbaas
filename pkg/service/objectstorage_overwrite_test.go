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
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
)

const overwriteKey = "docs:report.txt"

// grantAuthz allows the "resource:action" permissions its map holds for the
// identity's subject and denies the others as go-qrdb does. err, when set,
// is returned instead of a decision.
type grantAuthz struct {
	grants map[string][]string
	err    error
}

func (a grantAuthz) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if a.err != nil {
		return a.err
	}
	if tenant, _ := qrdbsdk.TenantFromContext(ctx); tenant != identity.TenantID {
		return &qrdbsdk.PermissionDeniedError{}
	}
	for _, p := range a.grants[identity.Subject] {
		if p == resource+":"+action {
			return nil
		}
	}
	return &qrdbsdk.PermissionDeniedError{}
}

func overwriteCaller(subject string) context.Context {
	return qrdbsdk.WithIdentity(callerOf("tenant-a"), &qrdbsdk.Identity{Subject: subject, TenantID: "tenant-a"})
}

// overwriteNodes returns n object services, as n nodes of one cluster are:
// each with its own catalog manager and key locks, on one KV and one backend.
func overwriteNodes(t *testing.T, n int, authz qrdbsdk.Authorizer) ([]ObjectStorageService, *objstoreMockStorage) {
	t.Helper()
	kv, blobs := catalog.NewMemoryKV(), newObjstoreMockStorage()
	nodes := make([]ObjectStorageService, 0, n)
	for i := 0; i < n; i++ {
		storage, err := catalog.NewKVStorage(kv)
		require.NoError(t, err)
		manager, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: storage})
		require.NoError(t, err)
		backends := newObjstoreMockBackendManager()
		backends.AddBackend("local", blobs, &catalog.BackendConfig{Type: "local", Enabled: true, Default: true, Tier: catalog.TierHot})
		svc, err := NewObjectStorageService(manager, backends, newObjstoreMockConfigResolver(), nil, newObjstoreMockLogger(),
			WithObjectOverwriteAuthorizer(authz))
		require.NoError(t, err)
		nodes = append(nodes, svc)
	}
	return nodes, blobs
}

func overwriteAuthz() grantAuthz {
	return grantAuthz{grants: map[string][]string{
		"writer": {"objstore:put", "objstore:copy", "objstore:batch"},
		"editor": {"objstore:put", "objstore:delete"},
	}}
}

func TestObjectStorage_WriteOnlyCallerCreatesButNeverReplaces(t *testing.T) {
	value := []byte("second")
	calls := map[string]func(ctx context.Context, svc ObjectStorageService) error{
		"put": func(ctx context.Context, svc ObjectStorageService) error {
			_, err := svc.PutObject(ctx, &PutObjectRequest{Key: overwriteKey, Value: value})
			return err
		},
		"put stream": func(ctx context.Context, svc ObjectStorageService) error {
			_, err := svc.(PutObjectStreamer).PutObjectStream(ctx, &PutObjectStreamRequest{
				PutObjectRequest: PutObjectRequest{Key: overwriteKey}, Body: bytes.NewReader(value), Size: int64(len(value)),
			})
			return err
		},
		"copy with overwrite": func(ctx context.Context, svc ObjectStorageService) error {
			if _, err := svc.PutObject(ctx, &PutObjectRequest{Key: "docs:source.txt", Value: value}); err != nil {
				return fmt.Errorf("create the source: %w", err)
			}
			_, err := svc.CopyObject(ctx, &CopyObjectRequest{SourceKey: "docs:source.txt", DestinationKey: overwriteKey, OverwriteExisting: true})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			nodes, _ := overwriteNodes(t, 1, overwriteAuthz())
			svc := nodes[0]
			_, err := svc.PutObject(overwriteCaller("writer"), &PutObjectRequest{Key: overwriteKey, Value: []byte("first")})
			require.NoError(t, err, "a write-only caller creates an object")

			err = call(overwriteCaller("writer"), svc)
			require.Error(t, err)
			var qb *dberrors.QBError
			require.ErrorAs(t, err, &qb)
			assert.Equal(t, dberrors.ErrAlreadyExists, qb.Code)
			assert.Equal(t, []byte("first"), isoGetValue(t, svc, "tenant-a", overwriteKey))

			require.NoError(t, call(overwriteCaller("editor"), svcWithoutSource(t, svc)))
			assert.Equal(t, value, isoGetValue(t, svc, "tenant-a", overwriteKey), "a caller with the permission replaces it")
		})
	}
}

// svcWithoutSource removes the copy's source, so each caller creates its own.
func svcWithoutSource(t *testing.T, svc ObjectStorageService) ObjectStorageService {
	t.Helper()
	_, err := svc.DeleteObject(callerOf("tenant-a"), &DeleteObjectRequest{Key: "docs:source.txt"})
	if err != nil {
		require.True(t, IsNotFound(err), "%v", err)
	}
	return svc
}

func TestObjectStorage_WriteOnlyBatchPutKeepsTheObject(t *testing.T) {
	nodes, _ := overwriteNodes(t, 1, overwriteAuthz())
	_, err := nodes[0].PutObject(overwriteCaller("writer"), &PutObjectRequest{Key: overwriteKey, Value: []byte("first")})
	require.NoError(t, err)
	resp, err := nodes[0].BatchPutObjects(overwriteCaller("writer"), &BatchPutObjectsRequest{
		Objects:         []*PutObjectRequest{{Key: overwriteKey, Value: []byte("second")}, {Key: "docs:new.txt", Value: []byte("new")}},
		ContinueOnError: true,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, resp.FailureCount)
	assert.Equal(t, 1, resp.SuccessCount)
	assert.Equal(t, []byte("first"), isoGetValue(t, nodes[0], "tenant-a", overwriteKey))
}

// Write-only callers on several nodes put one absent key at the same moment:
// one creates it, and the object keeps the winner's bytes. The nodes share no
// lock, so only a condition of the commit itself decides it.
func TestObjectStorage_ConcurrentWriteOnlyPutsCreateOnce(t *testing.T) {
	const writers = 8
	for round := 0; round < 20; round++ {
		nodes, blobs := overwriteNodes(t, writers, overwriteAuthz())
		start := make(chan struct{})
		errs := make([]error, writers)
		var wg sync.WaitGroup
		for i := range nodes {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, errs[i] = nodes[i].PutObject(overwriteCaller("writer"), &PutObjectRequest{
					Key: overwriteKey, Value: []byte(fmt.Sprintf("writer-%d", i)),
				})
			}(i)
		}
		close(start)
		wg.Wait()

		winner := -1
		for i, err := range errs {
			if err == nil {
				require.Equal(t, -1, winner, "two writers created the object")
				winner = i
				continue
			}
			var qb *dberrors.QBError
			require.ErrorAs(t, err, &qb)
			require.Equal(t, dberrors.ErrAlreadyExists, qb.Code)
		}
		require.NotEqual(t, -1, winner, "no writer created the object")
		require.Equal(t, fmt.Sprintf("writer-%d", winner), string(isoGetValue(t, nodes[0], "tenant-a", overwriteKey)))
		blobs.mu.Lock()
		stored := len(blobs.objects)
		blobs.mu.Unlock()
		require.Equal(t, 1, stored, "a refused put leaves no content on the backend")
	}
}

func TestObjectStorage_OverwriteDecision(t *testing.T) {
	put := func(ctx context.Context, svc ObjectStorageService, value string) error {
		_, err := svc.PutObject(ctx, &PutObjectRequest{Key: overwriteKey, Value: []byte(value)})
		return err
	}
	t.Run("a caller without an identity only creates", func(t *testing.T) {
		nodes, _ := overwriteNodes(t, 1, overwriteAuthz())
		require.NoError(t, put(callerOf("tenant-a"), nodes[0], "first"))
		require.Error(t, put(callerOf("tenant-a"), nodes[0], "second"))
		assert.Equal(t, []byte("first"), isoGetValue(t, nodes[0], "tenant-a", overwriteKey))
	})
	t.Run("a check that cannot be made refuses the put", func(t *testing.T) {
		nodes, _ := overwriteNodes(t, 1, grantAuthz{err: errors.New("roles unavailable")})
		err := put(overwriteCaller("editor"), nodes[0], "first")
		var qb *dberrors.QBError
		require.ErrorAs(t, err, &qb)
		assert.Equal(t, dberrors.ErrUnavailable, qb.Code)
	})
	t.Run("the state backend replaces its own objects", func(t *testing.T) {
		nodes, _ := overwriteNodes(t, 1, overwriteAuthz())
		ctx := objectscope.WithStateScope(overwriteCaller("writer"))
		require.NoError(t, put(ctx, nodes[0], "first"))
		require.NoError(t, put(ctx, nodes[0], "second"))
	})
	t.Run("no authorizer leaves the decision to the transport", func(t *testing.T) {
		nodes, _ := overwriteNodes(t, 1, nil)
		require.NoError(t, put(callerOf("tenant-a"), nodes[0], "first"))
		require.NoError(t, put(callerOf("tenant-a"), nodes[0], "second"))
	})
}

func TestNewQuicBaaS_ObjectStorageAsksTheOverwriteAuthorizer(t *testing.T) {
	authz := &secretReadAuthz{}
	svc := createTestService(t, func(b *serviceBuilder) {
		b.WithObjectOverwriteAuthorizer(authz)
		b.catalogManager = newObjstoreMockCatalogManager()
		b.backendManager = newObjstoreMockBackendManager()
		b.objectStoreConfigResolver = newObjstoreMockConfigResolver()
	})
	defer svc.Close()

	objects, ok := svc.(*quicBaaS).objectStorageService.(*objectStorageService)
	require.True(t, ok)
	assert.Same(t, authz, objects.overwriteAuthz)
}
