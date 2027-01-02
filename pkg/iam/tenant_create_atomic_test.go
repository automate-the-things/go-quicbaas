package iam

import (
	"context"
	"errors"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// guardedKV is the store shape these tests need: the six plain verbs plus
// the store's guarded create.
type guardedKV interface {
	interfaces.KVStore
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
}

// blindGetKVStore forwards to a store with a guarded create but reports
// every Get as absent. It models the window between a check and a write:
// any create decided by a read sees "absent", so only the guarded create
// can tell that the id is taken.
type blindGetKVStore struct {
	inner guardedKV
}

func (s *blindGetKVStore) Put(ctx context.Context, key string, value []byte) error {
	return s.inner.Put(ctx, key, value)
}

func (s *blindGetKVStore) Get(_ context.Context, _ string) ([]byte, error) {
	return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "test.get"}
}

func (s *blindGetKVStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *blindGetKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	return s.inner.Scan(ctx, prefix, fn)
}

func (s *blindGetKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	return s.inner.List(ctx, prefix)
}

func (s *blindGetKVStore) Exists(ctx context.Context, key string) (bool, error) {
	return s.inner.Exists(ctx, key)
}

func (s *blindGetKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return s.inner.PutIfAbsent(ctx, key, value)
}

func requireCode(t *testing.T, err error, want dberrors.ErrorCode) {
	t.Helper()
	var qe *dberrors.QBError
	if !errors.As(err, &qe) {
		t.Fatalf("error = %v (%T), want a *dberrors.QBError with code %v", err, err, want)
	}
	if qe.Code != want {
		t.Fatalf("error code = %v, want %v (err: %v)", qe.Code, want, err)
	}
}

func TestBackendStorage_CreateTenant_LostRaceReportsAlreadyExists(t *testing.T) {
	ctx := context.Background()
	store := NewBackendStorage(&blindGetKVStore{inner: qrdbsdk.NewMemoryKVStore()})

	if err := store.CreateTenant(ctx, &Tenant{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("first CreateTenant: %v", err)
	}
	err := store.CreateTenant(ctx, &Tenant{ID: "acme", Name: "Acme 2"})
	if err == nil {
		t.Fatal("second CreateTenant of one id returned nil, want already-exists")
	}
	requireCode(t, err, dberrors.ErrAlreadyExists)
}

// unguardedKVStore has only the six plain verbs: no guarded create.
type unguardedKVStore struct {
	interfaces.KVStore
}

func TestBackendStorage_CreateTenant_RefusesAStoreWithoutGuardedCreate(t *testing.T) {
	ctx := context.Background()
	kv := &unguardedKVStore{KVStore: newMockKVStore()}
	store := NewBackendStorage(kv)

	if err := store.CreateTenant(ctx, &Tenant{ID: "acme", Name: "Acme"}); err == nil {
		t.Fatal("CreateTenant on a store without a guarded create returned nil, want a refusal")
	}
	exists, err := kv.Exists(ctx, tenantKey("acme"))
	if err != nil {
		t.Fatalf("Exists: %v", err)
	}
	if exists {
		t.Fatal("a refused create wrote the tenant record")
	}
}

// existenceBlindTenantStorage reports every tenant as absent, so the
// manager's fast-path check passes and the stored create alone decides.
type existenceBlindTenantStorage struct {
	*mockTenantStorage
}

func (s *existenceBlindTenantStorage) TenantExists(_ context.Context, _ string) (bool, error) {
	return false, nil
}

// countingQRDBProvisioner counts the engine-side creates and deletes.
type countingQRDBProvisioner struct {
	mu      sync.Mutex
	creates int
	deletes int
}

func (p *countingQRDBProvisioner) CreateTenant(_ context.Context, _, _, _ string, _ ...qrdbsdk.CreateTenantOption) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.creates++
	return nil
}

func (p *countingQRDBProvisioner) DeleteTenant(_ context.Context, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deletes++
	return nil
}

func (p *countingQRDBProvisioner) UpdateQuotas(_ context.Context, _ string, _ qrdbsdk.Quotas) error {
	return nil
}

func (p *countingQRDBProvisioner) UpdateEntitlements(_ context.Context, _ string, _ qrdbsdk.Entitlements) error {
	return nil
}

func TestDefaultTenantManager_CreateTenant_LostRaceKeepsWinnersEngineTenant(t *testing.T) {
	ctx := context.Background()
	inner := newMockTenantStorage()
	if err := inner.CreateTenant(ctx, &Tenant{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("pre-create: %v", err)
	}
	mgr := NewDefaultTenantManager(&existenceBlindTenantStorage{mockTenantStorage: inner})
	prov := &countingQRDBProvisioner{}
	mgr.SetQRDBTenantProvisioner(prov)

	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme"})
	if err == nil {
		t.Fatal("CreateTenant of a taken id returned nil, want already-exists")
	}
	requireCode(t, err, dberrors.ErrAlreadyExists)

	prov.mu.Lock()
	defer prov.mu.Unlock()
	if prov.deletes != 0 {
		t.Fatalf("engine DeleteTenant called %d times, want 0: the engine tenant belongs to the winner", prov.deletes)
	}
}

// notFoundKVStore reports an absent key from Get as ErrNotFound, the
// contract of the production KV adapter BackendStorage reads through. The
// in-memory store returns (nil, nil) for an absent key instead.
type notFoundKVStore struct {
	guardedKV
}

func (s *notFoundKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := s.guardedKV.Get(ctx, key)
	if err == nil && v == nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "test.get"}
	}
	return v, err
}

func TestDefaultTenantManager_CreateTenant_ConcurrentCreatesOneSucceeds(t *testing.T) {
	ctx := context.Background()
	mgr := NewDefaultTenantManager(NewBackendStorage(&notFoundKVStore{guardedKV: qrdbsdk.NewMemoryKVStore()}))

	const callers = 16
	start := make(chan struct{})
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme"})
		}(i)
	}
	close(start)
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		requireCode(t, err, dberrors.ErrAlreadyExists)
	}
	if succeeded != 1 {
		t.Fatalf("%d of %d concurrent creates of one id succeeded, want exactly 1 (first error: %v)", succeeded, callers, errs[0])
	}
}
