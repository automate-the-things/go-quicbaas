package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// putThenGet stores value under key through the service and returns the
// bytes a later GetObject reads back.
func putThenGet(t *testing.T, svc ObjectStorageService, ctx context.Context, key string, value []byte) []byte {
	t.Helper()

	_, err := svc.PutObject(ctx, &PutObjectRequest{Key: key, Value: value, TenantID: "tenant1"})
	require.NoError(t, err)

	resp, err := svc.GetObject(ctx, &GetObjectRequest{Key: key})
	require.NoError(t, err)
	return resp.Value
}

func TestObjectStorage_OverwriteReadsNewValue(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant1")

	assert.Equal(t, []byte("first"), putThenGet(t, svc, ctx, "overwrite:key", []byte("first")))
	assert.Equal(t, []byte("second"), putThenGet(t, svc, ctx, "overwrite:key", []byte("second")))
}

// backendObjectCount is the number of objects the mock backend holds.
func backendObjectCount(s *objstoreMockStorage) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.objects)
}

// TestObjectStorage_OverwriteRemovesSupersededBackendObject checks that
// overwriting a key, sequentially or from concurrent writers, leaves one
// backend object per key.
func TestObjectStorage_OverwriteRemovesSupersededBackendObject(t *testing.T) {
	svc, _, _, storage := createObjstoreTestService(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant1")

	for i := 0; i < 3; i++ {
		assert.Equal(t, []byte("same"), putThenGet(t, svc, ctx, "overwrite:key", []byte("same")))
	}
	assert.Equal(t, 1, backendObjectCount(storage))

	const writers = 16
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			_, err := svc.PutObject(ctx, &PutObjectRequest{Key: "race:key", Value: []byte(strconv.Itoa(w)), TenantID: "tenant1"})
			assert.NoError(t, err)
		}(w)
	}
	wg.Wait()
	assert.Equal(t, 2, backendObjectCount(storage))
}

// TestObjectStorage_OverwriteByOtherTenantRefused checks that a put of a key
// owned by another tenant is refused before anything is written, and that a
// catalog lookup failure aborts the put rather than being read as absence.
func TestObjectStorage_OverwriteByOtherTenantRefused(t *testing.T) {
	svc, catalogMgr, _, storage := createObjstoreTestService(t)
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")
	ctxB := tenantctx.WithTenant(context.Background(), "tenant-b")
	system := tenantctx.WithSystem(context.Background())

	_, err := svc.PutObject(ctxA, &PutObjectRequest{Key: "shared:k", Value: []byte("a-bytes")})
	require.NoError(t, err)
	require.Equal(t, 1, backendObjectCount(storage))

	// Tenant B's put of the same key lands in B's own namespace: it never
	// reaches tenant A's entry or A's stored bytes.
	_, err = svc.PutObject(ctxB, &PutObjectRequest{Key: "shared:k", Value: []byte("b-bytes")})
	require.NoError(t, err)
	assert.Equal(t, 2, backendObjectCount(storage))

	resp, err := svc.GetObject(ctxA, &GetObjectRequest{Key: "shared:k"})
	require.NoError(t, err)
	assert.Equal(t, []byte("a-bytes"), resp.Value)
	resp, err = svc.GetObject(ctxB, &GetObjectRequest{Key: "shared:k"})
	require.NoError(t, err)
	assert.Equal(t, []byte("b-bytes"), resp.Value)

	// A put whose catalog key names another owner's entry is refused and
	// leaves that entry's bytes in place: the unscoped system caller writing
	// the registry's own catalog key.
	registry := objectscope.WithRegistryScope(tenantctx.WithSystem(context.Background()))
	_, err = svc.PutObject(registry, &PutObjectRequest{Key: "blob:owned", Value: []byte("layer")})
	require.NoError(t, err)
	require.Equal(t, 3, backendObjectCount(storage))
	_, err = svc.PutObject(system, &PutObjectRequest{
		Key:   osTenantScopedKey(objectscope.RegistryScope, "blob:owned"),
		Value: []byte("overwrite"),
	})
	require.Error(t, err)
	var qbErr *dberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, dberrors.ErrForbidden, qbErr.Code)
	got, err := svc.GetObject(registry, &GetObjectRequest{Key: "blob:owned"})
	require.NoError(t, err)
	assert.Equal(t, []byte("layer"), got.Value)
	assert.Equal(t, 3, backendObjectCount(storage))

	catalogMgr.getFn = func(ctx context.Context, key string) (*catalog.CatalogEntry, error) {
		return nil, errors.New("catalog unavailable")
	}
	_, err = svc.PutObject(ctxA, &PutObjectRequest{Key: "other:k", Value: []byte("x")})
	require.Error(t, err)
	catalogMgr.getFn = nil
	assert.Equal(t, 3, backendObjectCount(storage))
}

// TestObjectStorage_RegistryScopeHiddenFromObjectAPI checks that an object
// stored under the registry scope is reachable by the registry scope alone:
// neither a tenant nor the system scope lists, reads, heads or deletes it.
func TestObjectStorage_RegistryScopeHiddenFromObjectAPI(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	registry := objectscope.WithRegistryScope(tenantctx.WithSystem(context.Background()))
	tenantA := tenantctx.WithTenant(context.Background(), "tenant-a")
	system := tenantctx.WithSystem(context.Background())

	_, err := svc.PutObject(registry, &PutObjectRequest{Key: "blob:registry/x", Value: []byte("layer")})
	require.NoError(t, err)

	for name, ctx := range map[string]context.Context{"tenant-a": tenantA, "system": system} {
		list, err := svc.ListObjects(ctx, &ListObjectsRequest{Prefix: "blob:"})
		require.NoError(t, err, name)
		assert.Empty(t, list.Objects, name)

		_, err = svc.GetObject(ctx, &GetObjectRequest{Key: "blob:registry/x"})
		assert.Error(t, err, name)

		head, err := svc.HeadObject(ctx, &HeadObjectRequest{Key: "blob:registry/x"})
		if err == nil {
			assert.False(t, head.Exists, name)
		}

		_, err = svc.DeleteObject(ctx, &DeleteObjectRequest{Key: "blob:registry/x"})
		assert.Error(t, err, name)

		// The caller's put of the same key lands in its own namespace and
		// stays out of the registry's: the registry still reads "layer" below.
		_, err = svc.PutObject(ctx, &PutObjectRequest{Key: "blob:registry/x", Value: []byte("other")})
		require.NoError(t, err, name)
		own, err := svc.GetObject(ctx, &GetObjectRequest{Key: "blob:registry/x"})
		require.NoError(t, err, name)
		assert.Equal(t, []byte("other"), own.Value, name)
	}

	// The unscoped system caller cannot address the registry's entry through
	// its scoped catalog key either.
	scopedKey := osTenantScopedKey(objectscope.RegistryScope, "blob:registry/x")
	_, err = svc.GetObject(system, &GetObjectRequest{Key: scopedKey})
	assert.Error(t, err)
	_, err = svc.DeleteObject(system, &DeleteObjectRequest{Key: scopedKey})
	assert.Error(t, err)
	_, err = svc.PutObject(system, &PutObjectRequest{Key: scopedKey, Value: []byte("other")})
	assert.Error(t, err)

	// A tenant cannot claim the registry scope by name.
	_, err = svc.PutObject(tenantctx.WithTenant(context.Background(), objectscope.RegistryScope),
		&PutObjectRequest{Key: "blob:registry/y", Value: []byte("y")})
	assert.Error(t, err)

	list, err := svc.ListObjects(registry, &ListObjectsRequest{Prefix: "blob:"})
	require.NoError(t, err)
	require.Len(t, list.Objects, 1)
	got, err := svc.GetObject(registry, &GetObjectRequest{Key: "blob:registry/x"})
	require.NoError(t, err)
	assert.Equal(t, []byte("layer"), got.Value)
	head, err := svc.HeadObject(registry, &HeadObjectRequest{Key: "blob:registry/x"})
	require.NoError(t, err)
	assert.True(t, head.Exists)
	_, err = svc.DeleteObject(registry, &DeleteObjectRequest{Key: "blob:registry/x"})
	require.NoError(t, err)
}

// TestObjectStorage_OverwriteWaitsForReader checks that an overwrite of a
// key waits for a reader that has resolved the key's current backend
// object, rather than removing that object under it.
func TestObjectStorage_OverwriteWaitsForReader(t *testing.T) {
	svc, _, _, storage := createObjstoreTestService(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant1")

	_, err := svc.PutObject(ctx, &PutObjectRequest{Key: "reader:key", Value: []byte("old"), TenantID: "tenant1"})
	require.NoError(t, err)

	// The next backend read signals entered and waits for release; later
	// reads go straight through.
	var block atomic.Bool
	block.Store(true)
	entered := make(chan struct{})
	release := make(chan struct{})
	storage.getWithContextFn = func(_ context.Context, key string) (io.ReadCloser, error) {
		if block.CompareAndSwap(true, false) {
			close(entered)
			<-release
		}
		storage.mu.RLock()
		defer storage.mu.RUnlock()
		data, ok := storage.objects[key]
		if !ok {
			return nil, errors.New("not found")
		}
		return io.NopCloser(bytes.NewReader(data)), nil
	}

	type getResult struct {
		value []byte
		err   error
	}
	readDone := make(chan getResult, 1)
	go func() {
		resp, err := svc.GetObject(ctx, &GetObjectRequest{Key: "reader:key"})
		if err != nil {
			readDone <- getResult{err: err}
			return
		}
		readDone <- getResult{value: resp.Value}
	}()
	<-entered

	putDone := make(chan struct{})
	var putErr error
	go func() {
		defer close(putDone)
		_, putErr = svc.PutObject(ctx, &PutObjectRequest{Key: "reader:key", Value: []byte("new"), TenantID: "tenant1"})
	}()

	// The timeout only shows the writer is still blocked; it is not used
	// to order anything.
	select {
	case <-putDone:
		t.Fatal("overwrite finished while a reader of the replaced object was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	assert.Equal(t, 1, backendObjectCount(storage), "the replaced object is still stored")

	close(release)
	got := <-readDone
	require.NoError(t, got.err)
	assert.Equal(t, []byte("old"), got.value)

	<-putDone
	require.NoError(t, putErr)
	resp, err := svc.GetObject(ctx, &GetObjectRequest{Key: "reader:key"})
	require.NoError(t, err)
	assert.Equal(t, []byte("new"), resp.Value)
	assert.Equal(t, 1, backendObjectCount(storage))
}

func TestObjectStorage_SpecialCharacterKeyRoundTrips(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant1")

	key := "special:key with spaces/and-dashes_and.dots@symbols"
	assert.Equal(t, []byte("special"), putThenGet(t, svc, ctx, key, []byte("special")))
}

func TestObjectStorage_GetObjectNonexistentKeyFails(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant1")

	_, err := svc.GetObject(ctx, &GetObjectRequest{Key: "missing:key"})
	require.Error(t, err)
}

func TestObjectStorage_ConcurrentPutGet(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant1")

	const workers = 20
	const perWorker = 10

	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*2)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				key := "concurrent:" + strconv.Itoa(w) + ":" + strconv.Itoa(i)
				value := []byte(key)
				if _, err := svc.PutObject(ctx, &PutObjectRequest{Key: key, Value: value, TenantID: "tenant1"}); err != nil {
					errs <- err
					continue
				}
				resp, err := svc.GetObject(ctx, &GetObjectRequest{Key: key})
				if err != nil {
					errs <- err
					continue
				}
				if string(resp.Value) != key {
					errs <- valueMismatchError{key: key}
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}
}

// valueMismatchError reports a GetObject that returned bytes other than those
// its PutObject stored.
type valueMismatchError struct{ key string }

func (e valueMismatchError) Error() string { return "value mismatch for key " + e.key }
