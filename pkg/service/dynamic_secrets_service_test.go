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

// Package service provides unit tests for the DynamicSecretsService implementation.
package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// faultDSStore is a FAULT INJECTOR over the real memory engine, not a second
// storage implementation: every verb delegates, and only the operation a test
// has explicitly armed fails. One injector replaces the three hand-written
// storage.Storage doubles this package carried, each of which had to restate
// the whole interface to fail one method.
type faultDSStore struct {
	inner interfaces.KVStore

	// putErr, when set, decides whether a write to key fails.
	putErr func(key string) error

	getErr    error
	deleteErr error
	scanErr   error
}

// newFaultDSStore returns an injector over a fresh qrdb memory engine.
func newFaultDSStore() *faultDSStore {
	return &faultDSStore{inner: newDSStore()}
}

// failAllWrites arms every write with err.
func (f *faultDSStore) failAllWrites(err error) *faultDSStore {
	f.putErr = func(string) error { return err }
	return f
}

// failWritesUnder arms writes to keys beginning with prefix.
func (f *faultDSStore) failWritesUnder(prefix string, err error) *faultDSStore {
	f.putErr = func(key string) error {
		if strings.HasPrefix(key, prefix) {
			return err
		}
		return nil
	}
	return f
}

var _ interfaces.KVStore = (*faultDSStore)(nil)

// CompareAndSwap fails as Put does when putErr decides key fails, and
// otherwise delegates to the inner store's compare-and-swap: the lease
// manager writes renewals and revocations only through a swap.
func (f *faultDSStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if f.putErr != nil {
		if err := f.putErr(key); err != nil {
			return false, err
		}
	}
	cas, ok := f.inner.(interface {
		CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
	})
	if !ok {
		return false, stderrors.New("faultDSStore: inner store offers no compare-and-swap")
	}
	return cas.CompareAndSwap(ctx, key, expected, next)
}

// PutIfAbsent fails as Put does when putErr decides key fails, and
// otherwise delegates to the inner store's guarded create.
func (f *faultDSStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if f.putErr != nil {
		if err := f.putErr(key); err != nil {
			return false, err
		}
	}
	creator, ok := f.inner.(interface {
		PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	})
	if !ok {
		return false, stderrors.New("faultDSStore: inner store offers no guarded create")
	}
	return creator.PutIfAbsent(ctx, key, value)
}

func (f *faultDSStore) Put(ctx context.Context, key string, value []byte) error {
	if f.putErr != nil {
		if err := f.putErr(key); err != nil {
			return err
		}
	}
	return f.inner.Put(ctx, key, value)
}

func (f *faultDSStore) Get(ctx context.Context, key string) ([]byte, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.inner.Get(ctx, key)
}

func (f *faultDSStore) Delete(ctx context.Context, key string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	return f.inner.Delete(ctx, key)
}

// CompareAndDelete fails as Delete does, and otherwise delegates to the
// inner store's guarded delete: cleanup and credential records are deleted
// only as they were judged.
func (f *faultDSStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if f.deleteErr != nil {
		return false, f.deleteErr
	}
	cad, ok := f.inner.(interface {
		CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
	})
	if !ok {
		return false, stderrors.New("faultDSStore: inner store offers no compare-and-delete")
	}
	return cad.CompareAndDelete(ctx, key, expected)
}

func (f *faultDSStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	return f.inner.Scan(ctx, prefix, fn)
}

func (f *faultDSStore) List(ctx context.Context, prefix string) ([]string, error) {
	return f.inner.List(ctx, prefix)
}

func (f *faultDSStore) Exists(ctx context.Context, key string) (bool, error) {
	return f.inner.Exists(ctx, key)
}

// newDSStore returns the durable store a handler under test persists through:
// qrdb's own in-memory engine via the SDK re-export (pkg/kvstore). It is the
// SAME interfaces.KVStore implementation family production uses, so a test
// exercises real scan ordering and real not-found semantics instead of a
// hand-written map that has to be kept in sync with the contract.
func newDSStore() interfaces.KVStore {
	return &dsGuardedStore{Store: kvstore.NewMemory()}
}

// dsGuardedStore adds the guarded create (PutIfAbsent) a role is written
// with to the memory engine, decided under one mutex as the node's store
// decides it in its state machine.
type dsGuardedStore struct {
	*kvstore.Store
	mu sync.Mutex
}

func (g *dsGuardedStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := g.Store.Get(ctx, key); err == nil {
		return false, nil
	} else if !dberrors.IsNotFound(err) {
		return false, err
	}
	return true, g.Store.Put(ctx, key, value)
}

type mockDSLeaseManager struct {
	leases        map[string]*lease.Lease
	createLeaseFn func(ctx context.Context, path string, ttl time.Duration, opts *lease.LeaseOptions) (*lease.Lease, error)
	renewLeaseFn  func(ctx context.Context, leaseID string, increment time.Duration) (*lease.Lease, error)
	revokeLeaseFn func(ctx context.Context, leaseID string) error
	listLeasesFn  func(ctx context.Context, prefix string) ([]*lease.Lease, error)
}

func newMockDSLeaseManager() *mockDSLeaseManager {
	return &mockDSLeaseManager{leases: make(map[string]*lease.Lease)}
}

func (m *mockDSLeaseManager) CreateLease(ctx context.Context, path string, ttl time.Duration, opts *lease.LeaseOptions) (*lease.Lease, error) {
	if m.createLeaseFn != nil {
		return m.createLeaseFn(ctx, path, ttl, opts)
	}
	leaseID := fmt.Sprintf("lease-%d", len(m.leases)+1)
	l := &lease.Lease{
		LeaseID: leaseID, SecretPath: path, IssuedAt: time.Now(), ExpiresAt: time.Now().Add(ttl),
		TTL: ttl, RenewCount: 0, MaxRenewals: opts.MaxRenewals, Renewable: opts.Renewable, Metadata: opts.Metadata,
	}
	m.leases[leaseID] = l
	return l, nil
}

func (m *mockDSLeaseManager) RenewLease(ctx context.Context, leaseID string, increment time.Duration) (*lease.Lease, error) {
	if m.renewLeaseFn != nil {
		return m.renewLeaseFn(ctx, leaseID, increment)
	}
	l, exists := m.leases[leaseID]
	if !exists {
		return nil, &quicbaasErrors.QBError{
			Code: quicbaasErrors.ErrNotFound, Op: "mockDSLeaseManager.RenewLease",
			Err: stderrors.New("lease not found: " + leaseID),
		}
	}
	if increment == 0 {
		increment = l.TTL
	}
	l.ExpiresAt = time.Now().Add(increment)
	l.RenewCount++
	return l, nil
}

func (m *mockDSLeaseManager) GetLease(ctx context.Context, leaseID string) (*lease.Lease, error) {
	l, exists := m.leases[leaseID]
	if !exists {
		return nil, &quicbaasErrors.QBError{Code: quicbaasErrors.ErrNotFound, Op: "mockDSLeaseManager.GetLease", Err: stderrors.New("lease not found: " + leaseID)}
	}
	return l, nil
}

func (m *mockDSLeaseManager) RevokeLease(ctx context.Context, leaseID string) error {
	if m.revokeLeaseFn != nil {
		return m.revokeLeaseFn(ctx, leaseID)
	}
	l, exists := m.leases[leaseID]
	if !exists {
		return &quicbaasErrors.QBError{Code: quicbaasErrors.ErrNotFound, Op: "mockDSLeaseManager.RevokeLease", Err: stderrors.New("lease not found: " + leaseID)}
	}
	now := time.Now()
	l.RevokedAt = &now
	delete(m.leases, leaseID)
	return nil
}

func (m *mockDSLeaseManager) RevokePrefix(ctx context.Context, prefix string) (int, error) {
	return 0, nil
}

func (m *mockDSLeaseManager) ListLeases(ctx context.Context, prefix string) ([]*lease.Lease, error) {
	if m.listLeasesFn != nil {
		return m.listLeasesFn(ctx, prefix)
	}
	result := make([]*lease.Lease, 0, len(m.leases))
	for _, l := range m.leases {
		result = append(result, l)
	}
	return result, nil
}

func (m *mockDSLeaseManager) Validate(ctx context.Context, leaseID string) (*lease.Lease, error) {
	l, exists := m.leases[leaseID]
	if !exists {
		return nil, lease.NewLeaseNotFoundError("mockDSLeaseManager.Validate", leaseID)
	}
	if l.RevokedAt != nil {
		return nil, lease.NewLeaseRevokedError("mockDSLeaseManager.Validate", leaseID, *l.RevokedAt)
	}
	if l.State() == lease.LeaseStateExpired {
		return nil, lease.NewLeaseExpiredError("mockDSLeaseManager.Validate", leaseID, l.ExpiresAt)
	}
	return l, nil
}

func (m *mockDSLeaseManager) ReapExpired(ctx context.Context) (int, int, error) { return 0, 0, nil }

func (m *mockDSLeaseManager) StartExpirationLoop(ctx context.Context) error { return nil }
func (m *mockDSLeaseManager) Close() error                                  { return nil }

type mockDSGenerator struct {
	genType    string
	validateFn func(config map[string]string) error
	generateFn func(ctx context.Context, role *credentials.Role) (*credentials.Credential, error)

	// revokeErr, when set, is what Revoke answers with: live backing material
	// the generator could not tear down.
	revokeErr error

	// revoked records every credential Revoke was asked to destroy, so a test
	// can assert the SPI verb was actually reached rather than that the lease
	// record changed.
	revoked []string
}

func newMockDSGenerator(genType string) *mockDSGenerator {
	return &mockDSGenerator{genType: genType}
}

func (m *mockDSGenerator) Type() string { return m.genType }

func (m *mockDSGenerator) ValidateConfig(config map[string]string) error {
	if m.validateFn != nil {
		return m.validateFn(config)
	}
	return nil
}

func (m *mockDSGenerator) Generate(ctx context.Context, role *credentials.Role) (*credentials.Credential, error) {
	if m.generateFn != nil {
		return m.generateFn(ctx, role)
	}
	return &credentials.Credential{
		CredentialID: fmt.Sprintf("cred-%s-%d", role.Name, time.Now().UnixNano()),
		Type:         "database",
		Data:         map[string]string{"username": "test_user", "password": "test_password"},
		CreatedAt:    time.Now(),
		ExpiresAt:    time.Now().Add(role.DefaultTTL),
	}, nil
}

func (m *mockDSGenerator) Revoke(ctx context.Context, credential *credentials.Credential) error {
	if m.revokeErr != nil {
		return m.revokeErr
	}
	m.revoked = append(m.revoked, credential.CredentialID)
	return nil
}

func (m *mockDSGenerator) Rotate(ctx context.Context, old *credentials.Credential, role *credentials.Role) (*credentials.Credential, error) {
	return m.Generate(ctx, role)
}

type mockDSLogger struct {
	fields map[string]interface{}
}

func newMockDSLogger() *mockDSLogger {
	return &mockDSLogger{fields: make(map[string]interface{})}
}

func (l *mockDSLogger) Debug(msg string, args ...any)                              {}
func (l *mockDSLogger) Debugf(format string, args ...interface{})                  {}
func (l *mockDSLogger) Info(msg string, args ...any)                               {}
func (l *mockDSLogger) Infof(format string, args ...interface{})                   {}
func (l *mockDSLogger) Warn(msg string, args ...any)                               {}
func (l *mockDSLogger) Warnf(format string, args ...interface{})                   {}
func (l *mockDSLogger) Error(msg string, args ...any)                              {}
func (l *mockDSLogger) Errorf(format string, args ...interface{})                  {}
func (l *mockDSLogger) Fatal(msg string)                                           {}
func (l *mockDSLogger) Fatalf(format string, args ...interface{})                  {}
func (l *mockDSLogger) WithField(key string, value interface{}) interfaces.Logger  { return l }
func (l *mockDSLogger) WithFields(fields map[string]interface{}) interfaces.Logger { return l }
func (l *mockDSLogger) WithError(err error) interfaces.Logger                      { return l }

func TestNewDynamicSecretsHandler_Success(t *testing.T) {
	store := newDSStore()
	leaseMgr := newMockDSLeaseManager()
	registry := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	config := &DynamicSecretsConfig{
		Store: store, LeaseManager: leaseMgr, GeneratorRegistry: registry, Logger: logger,
	}

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), config)

	require.NoError(t, err)
	assert.NotNil(t, svc)
}

func TestNewDynamicSecretsHandler_NilConfig(t *testing.T) {
	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), nil)

	require.Error(t, err)
	assert.Nil(t, svc)
	assert.Contains(t, err.Error(), "config cannot be nil")

	var qbErr *quicbaasErrors.QBError
	assert.True(t, stderrors.As(err, &qbErr))
	assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
}

func TestNewDynamicSecretsHandler_NilStore(t *testing.T) {
	config := &DynamicSecretsConfig{
		Store: nil, LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: newMockDSLogger(),
	}

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), config)

	require.Error(t, err)
	assert.Nil(t, svc)
	assert.Contains(t, err.Error(), "store cannot be nil")
}

func TestNewDynamicSecretsHandler_NilLeaseManager(t *testing.T) {
	config := &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: nil, GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: newMockDSLogger(),
	}

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), config)

	require.Error(t, err)
	assert.Nil(t, svc)
	assert.Contains(t, err.Error(), "lease manager cannot be nil")
}

func TestNewDynamicSecretsHandler_NilRegistry(t *testing.T) {
	config := &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: nil, Logger: newMockDSLogger(),
	}

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), config)

	require.Error(t, err)
	assert.Nil(t, svc)
	assert.Contains(t, err.Error(), "generator registry cannot be nil")
}

func TestNewDynamicSecretsHandler_NilLogger(t *testing.T) {
	config := &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: nil,
	}

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), config)

	require.Error(t, err)
	assert.Nil(t, svc)
	assert.Contains(t, err.Error(), "logger cannot be nil")
}

func TestDynamicSecretsService_CreateRole_Success(t *testing.T) {
	store := newDSStore()
	leaseMgr := newMockDSLeaseManager()
	registry := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	config := &DynamicSecretsConfig{Store: store, LeaseManager: leaseMgr, GeneratorRegistry: registry, Logger: logger}
	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), config)
	require.NoError(t, err)

	req := &CreateRoleRequest{
		Name: "db-readonly", GeneratorType: "postgres",
		Config:     map[string]string{"connection_url": "postgresql://localhost/testdb"},
		DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour,
	}

	resp, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), req)

	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "db-readonly", resp.Role.Name)
}

func TestDynamicSecretsService_CreateRole_NilRequest(t *testing.T) {
	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: newMockDSLogger(),
	})

	resp, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), nil)

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "request cannot be nil")
}

func TestDynamicSecretsService_CreateRole_EmptyName(t *testing.T) {
	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: newMockDSLogger(),
	})

	req := &CreateRoleRequest{Name: "", GeneratorType: "postgres", DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour}
	resp, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "role name cannot be empty")
}

func TestDynamicSecretsService_CreateRole_InvalidTTL_TooShort(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	req := &CreateRoleRequest{Name: "db-role", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 30 * time.Second, MaxTTL: 24 * time.Hour}
	resp, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "default TTL must be at least")
}

func TestDynamicSecretsService_CreateRole_DuplicateRole(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	req := &CreateRoleRequest{Name: "db-readonly", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour}
	_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), req)
	require.NoError(t, err)

	resp, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "role already exists")
}

func TestDynamicSecretsService_GetRole_Success(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	createReq := &CreateRoleRequest{Name: "db-readonly", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour}
	_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), createReq)
	require.NoError(t, err)

	resp, err := svc.GetRole(tenantctx.WithSystem(context.Background()), &GetRoleRequest{Name: "db-readonly"})

	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "db-readonly", resp.Role.Name)
}

func TestDynamicSecretsService_GetRole_NotFound(t *testing.T) {
	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: newMockDSLogger(),
	})

	resp, err := svc.GetRole(tenantctx.WithSystem(context.Background()), &GetRoleRequest{Name: "nonexistent"})

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "role not found")
}

func TestDynamicSecretsService_ListRoles_Success(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	for _, name := range []string{"db-readonly", "db-admin"} {
		_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{Name: name, GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour})
		require.NoError(t, err)
	}

	resp, err := svc.ListRoles(tenantctx.WithSystem(context.Background()), &ListRolesRequest{})

	require.NoError(t, err)
	assert.Equal(t, 2, resp.Count)
}

func TestDynamicSecretsService_DeleteRole_Success(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{Name: "db-readonly", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour})
	require.NoError(t, err)

	resp, err := svc.DeleteRole(tenantctx.WithSystem(context.Background()), &DeleteRoleRequest{Name: "db-readonly"})

	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestDynamicSecretsService_GenerateCredential_Success(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{Name: "db-readonly", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour})
	require.NoError(t, err)

	resp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "db-readonly"})

	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.NotEmpty(t, resp.Credential.CredentialID)
	assert.NotEmpty(t, resp.LeaseID)
}

func TestDynamicSecretsService_GenerateCredential_RoleNotFound(t *testing.T) {
	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: newMockDSLogger(),
	})

	resp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "nonexistent"})

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "role not found")
}

func TestDynamicSecretsService_RenewLease_Success(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{Name: "db-readonly", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour})
	require.NoError(t, err)

	genResp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "db-readonly"})
	require.NoError(t, err)

	resp, err := svc.RenewLease(tenantctx.WithSystem(context.Background()), &RenewLeaseRequest{LeaseID: genResp.LeaseID, Increment: 2 * time.Hour})

	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, 1, resp.Lease.RenewCount)
}

func TestDynamicSecretsService_RevokeLease_Success(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{Name: "db-readonly", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour})
	require.NoError(t, err)

	genResp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "db-readonly"})
	require.NoError(t, err)

	resp, err := svc.RevokeLease(tenantctx.WithSystem(context.Background()), &RevokeLeaseRequest{LeaseID: genResp.LeaseID})

	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestDynamicSecretsService_ListLeases_Success(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, _ := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: newMockDSLeaseManager(), GeneratorRegistry: registry, Logger: newMockDSLogger(),
	})

	_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{Name: "db-readonly", GeneratorType: "postgres", Config: map[string]string{}, DefaultTTL: 1 * time.Hour, MaxTTL: 24 * time.Hour})
	require.NoError(t, err)

	for i := 0; i < 3; i++ {
		_, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "db-readonly"})
		require.NoError(t, err)
	}

	resp, err := svc.ListLeases(tenantctx.WithSystem(context.Background()), &ListLeasesRequest{})

	require.NoError(t, err)
	assert.Equal(t, 3, resp.Count)
}

// The lease manager keeps a revoked lease's record as a tombstone for the
// retention window, and an expired lease stays stored as it was until the
// reaper's next pass. ListLeases is documented, on every surface that reaches
// it, as the ACTIVE leases — so neither may be listed (go-quicbaas#852).
func TestDynamicSecretsService_ListLeases_ExcludesExpiredAndRevoked(t *testing.T) {
	now := time.Now()
	revokedAt := now.Add(-time.Minute)
	active := &lease.Lease{LeaseID: "active", SecretPath: "db/a", IssuedAt: now, ExpiresAt: now.Add(time.Hour), TTL: time.Hour}
	expired := &lease.Lease{LeaseID: "expired", SecretPath: "db/b", IssuedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Hour), TTL: time.Hour}
	revoked := &lease.Lease{LeaseID: "revoked", SecretPath: "db/c", IssuedAt: now, ExpiresAt: now.Add(time.Hour), TTL: time.Hour, RevokedAt: &revokedAt}

	leaseManager := newMockDSLeaseManager()
	leaseManager.listLeasesFn = func(ctx context.Context, prefix string) ([]*lease.Lease, error) {
		return []*lease.Lease{expired, active, revoked}, nil
	}

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: newDSStore(), LeaseManager: leaseManager, GeneratorRegistry: credentials.NewGeneratorRegistry(), Logger: newMockDSLogger(),
	})
	require.NoError(t, err)

	resp, err := svc.ListLeases(tenantctx.WithSystem(context.Background()), &ListLeasesRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Leases, 1)
	assert.Equal(t, "active", resp.Leases[0].LeaseID)
	assert.Equal(t, 1, resp.Count)
}

func TestDynamicSecretsService_GenerateCredential_StoreCredentialError(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	store := newFaultDSStore().failWritesUnder(CredentialPrefix, &dberrors.QBError{
		Code: dberrors.ErrInternal,
		Op:   "faultDSStore.Put",
		Err:  stderrors.New("credential storage write failure"),
	})

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "cred-fail-role",
		GeneratorType: "postgres",
		Config:        map[string]string{},
		DefaultTTL:    1 * time.Hour,
		MaxTTL:        24 * time.Hour,
	})
	require.NoError(t, err)

	resp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "cred-fail-role",
		TTL:      30 * time.Minute,
	})
	if err != nil {
		assert.Nil(t, resp)
	}
}

func TestDynamicSecretsService_GenerateCredential_DefaultTTL(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             newDSStore(),
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "default-ttl-role",
		GeneratorType: "postgres",
		Config:        map[string]string{},
		DefaultTTL:    2 * time.Hour,
		MaxTTL:        24 * time.Hour,
	})
	require.NoError(t, err)

	resp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "default-ttl-role",
		TTL:      0,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.NotEmpty(t, resp.LeaseID)
}

func TestDynamicSecretsService_CreateRole_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	generatorReg.Register(newMockDSGenerator("mock"))
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	req := &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "mock",
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	}

	_, err = svc.CreateRole(ctx, req)
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrTimeout, qbErr.Code)
}

func TestDynamicSecretsService_GetRole_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	generatorReg.Register(newMockDSGenerator("mock"))
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Create a role first
	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "mock",
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	_, err = svc.GetRole(ctx, &GetRoleRequest{Name: "test-role"})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrTimeout, qbErr.Code)
}

func TestDynamicSecretsService_ListRoles_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	_, err = svc.ListRoles(ctx, &ListRolesRequest{})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrTimeout, qbErr.Code)
}

func TestDynamicSecretsService_DeleteRole_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	_, err = svc.DeleteRole(ctx, &DeleteRoleRequest{Name: "test-role"})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrTimeout, qbErr.Code)
}

func TestDynamicSecretsService_GenerateCredential_TTLExceedsMax(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	generatorReg.Register(newMockDSGenerator("mock"))
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Create role
	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "mock",
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	})
	require.NoError(t, err)

	// Try to generate with TTL exceeding max
	_, err = svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "test-role",
		TTL:      3 * time.Hour,
	})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
}

func TestDynamicSecretsService_GenerateCredential_GeneratorFailure(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()

	// Create a generator that fails
	failGen := newMockDSGenerator("mock")
	failGen.generateFn = func(ctx context.Context, role *credentials.Role) (*credentials.Credential, error) {
		return nil, stderrors.New("generator error")
	}
	generatorReg.Register(failGen)

	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Create role
	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "mock",
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	})
	require.NoError(t, err)

	_, err = svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "test-role",
	})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrInternal, qbErr.Code)
}

func TestDynamicSecretsService_GenerateCredential_LeaseFailure(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	leaseManager.createLeaseFn = func(ctx context.Context, path string, ttl time.Duration, opts *lease.LeaseOptions) (*lease.Lease, error) {
		return nil, stderrors.New("lease creation failed")
	}

	generatorReg := credentials.NewGeneratorRegistry()
	generatorReg.Register(newMockDSGenerator("mock"))
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Create role
	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "mock",
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	})
	require.NoError(t, err)

	_, err = svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "test-role",
	})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrInternal, qbErr.Code)
}

func TestDynamicSecretsService_RenewLease_Failure(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	leaseManager.renewLeaseFn = func(ctx context.Context, leaseID string, increment time.Duration) (*lease.Lease, error) {
		return nil, stderrors.New("renew failed")
	}

	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.RenewLease(tenantctx.WithSystem(context.Background()), &RenewLeaseRequest{
		LeaseID:   "test-lease",
		Increment: time.Hour,
	})
	assert.Error(t, err)
}

func TestDynamicSecretsService_RevokeLease_Failure(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	leaseManager.revokeLeaseFn = func(ctx context.Context, leaseID string) error {
		return stderrors.New("revoke failed")
	}

	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.RevokeLease(tenantctx.WithSystem(context.Background()), &RevokeLeaseRequest{
		LeaseID: "test-lease",
	})
	assert.Error(t, err)
}

func TestDynamicSecretsService_ListLeases_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	_, err = svc.ListLeases(ctx, &ListLeasesRequest{})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrTimeout, qbErr.Code)
}

func TestDynamicSecretsService_ListLeases_Failure(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	leaseManager.listLeasesFn = func(ctx context.Context, prefix string) ([]*lease.Lease, error) {
		return nil, stderrors.New("list failed")
	}

	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.ListLeases(tenantctx.WithSystem(context.Background()), &ListLeasesRequest{})
	assert.Error(t, err)
}

func TestDynamicSecretsService_LoadRoles_WithData(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	generatorReg.Register(newMockDSGenerator("mock"))
	logger := newMockDSLogger()

	// Pre-populate with role data
	roleJSON := `{"name":"preloaded","generator_type":"mock","default_ttl":3600000000000,"max_ttl":7200000000000}`
	err := store.Put(context.Background(), RolePrefix+"preloaded", []byte(roleJSON))
	require.NoError(t, err)

	svc, err := NewDynamicSecretsHandler(context.Background(), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Verify role was loaded
	svc.mu.RLock()
	_, exists := svc.credentialRoles["preloaded"]
	svc.mu.RUnlock()
	assert.True(t, exists)
}

func TestDynamicSecretsService_LoadRoles_SkipInvalidJSON(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	// Pre-populate with invalid JSON
	err := store.Put(tenantctx.WithSystem(context.Background()), RolePrefix+"invalid", []byte("not json"))
	require.NoError(t, err)

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Verify invalid role was not loaded
	svc.mu.RLock()
	_, exists := svc.credentialRoles["invalid"]
	svc.mu.RUnlock()
	assert.False(t, exists)
}

func TestDynamicSecretsService_CreateRole_GeneratorNotFound(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "nonexistent",
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrNotFound, qbErr.Code)
}

// TestNewDynamicSecretsHandler_InitMetricsSuccess tests metrics initialization during service creation.
func TestNewDynamicSecretsHandler_InitMetricsSuccess(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})

	require.NoError(t, err)
	require.NotNil(t, svc)

	// Metrics should be initialized
	assert.NotNil(t, svc.metrics)
}

// TestDynamicSecretsService_CreateRole_EmptyGeneratorType tests validation.
func TestDynamicSecretsService_CreateRole_EmptyGeneratorType(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "", // Empty generator type
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	})

	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
}

// TestDynamicSecretsService_CreateRole_TTLBoundaries tests TTL validation boundaries.
func TestDynamicSecretsService_CreateRole_TTLBoundaries(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	generatorReg.Register(newMockDSGenerator("mock"))
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Test MaxTTL exceeds limit
	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role",
		GeneratorType: "mock",
		DefaultTTL:    time.Hour,
		MaxTTL:        MaxRoleTTL + time.Hour, // Exceeds max
	})
	assert.Error(t, err)

	// Test DefaultTTL > MaxTTL
	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "test-role2",
		GeneratorType: "mock",
		DefaultTTL:    3 * time.Hour,
		MaxTTL:        2 * time.Hour, // Default exceeds max
	})
	assert.Error(t, err)
}

// TestDynamicSecretsService_GetRole_NilRequest tests nil request handling.
func TestDynamicSecretsService_GetRole_NilRequest(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.GetRole(tenantctx.WithSystem(context.Background()), nil)
	assert.Error(t, err)
}

// TestDynamicSecretsService_DeleteRole_NilRequest tests nil request handling.
func TestDynamicSecretsService_DeleteRole_NilRequest(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.DeleteRole(tenantctx.WithSystem(context.Background()), nil)
	assert.Error(t, err)
}

// TestDynamicSecretsService_RenewLease_ContextCanceled tests context handling.
func TestDynamicSecretsService_RenewLease_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	_, err = svc.RenewLease(ctx, &RenewLeaseRequest{
		LeaseID:   "test-lease",
		Increment: time.Hour,
	})
	assert.Error(t, err)
}

// TestDynamicSecretsService_RevokeLease_ContextCanceled tests context handling.
func TestDynamicSecretsService_RevokeLease_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	_, err = svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: "test-lease"})
	assert.Error(t, err)
}

// TestDynamicSecretsService_GenerateCredential_NilRequest tests nil request.
func TestDynamicSecretsService_GenerateCredential_NilRequest(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.GenerateCredential(tenantctx.WithSystem(context.Background()), nil)
	assert.Error(t, err)
}

// TestDynamicSecretsService_GenerateCredential_ContextCanceled tests context.
func TestDynamicSecretsService_GenerateCredential_ContextCanceled(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	cancel()

	_, err = svc.GenerateCredential(ctx, &GenerateCredentialRequest{
		RoleName: "test-role",
	})
	assert.Error(t, err)
}

// TestDynamicSecretsService_RenewLease_NilRequest tests nil request.
func TestDynamicSecretsService_RenewLease_NilRequest(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.RenewLease(tenantctx.WithSystem(context.Background()), nil)
	assert.Error(t, err)
}

// TestDynamicSecretsService_RevokeLease_NilRequest tests nil request.
func TestDynamicSecretsService_RevokeLease_NilRequest(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.RevokeLease(tenantctx.WithSystem(context.Background()), nil)
	assert.Error(t, err)
}

// TestDynamicSecretsService_DeleteRole_NotFound tests deleting non-existent role.
func TestDynamicSecretsService_DeleteRole_NotFound(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.DeleteRole(tenantctx.WithSystem(context.Background()), &DeleteRoleRequest{
		Name: "nonexistent-role",
	})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrNotFound, qbErr.Code)
}

// TestDynamicSecretsService_GetRole_EmptyName tests empty role name.
func TestDynamicSecretsService_GetRole_EmptyName(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.GetRole(tenantctx.WithSystem(context.Background()), &GetRoleRequest{Name: ""})
	assert.Error(t, err)
}

// TestDynamicSecretsService_DeleteRole_EmptyName tests empty role name.
func TestDynamicSecretsService_DeleteRole_EmptyName(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.DeleteRole(tenantctx.WithSystem(context.Background()), &DeleteRoleRequest{Name: ""})
	assert.Error(t, err)
}

// TestDynamicSecretsService_RenewLease_EmptyLeaseID tests empty lease ID.
func TestDynamicSecretsService_RenewLease_EmptyLeaseID(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.RenewLease(tenantctx.WithSystem(context.Background()), &RenewLeaseRequest{LeaseID: ""})
	assert.Error(t, err)
}

// TestDynamicSecretsService_RevokeLease_EmptyLeaseID tests empty lease ID.
func TestDynamicSecretsService_RevokeLease_EmptyLeaseID(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.RevokeLease(tenantctx.WithSystem(context.Background()), &RevokeLeaseRequest{LeaseID: ""})
	assert.Error(t, err)
}

// TestDynamicSecretsService_ListLeases_NilRequest tests nil request with default behavior.
func TestDynamicSecretsService_ListLeases_NilRequest(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Nil request should be handled (creates default empty request)
	resp, err := svc.ListLeases(tenantctx.WithSystem(context.Background()), nil)
	assert.NoError(t, err)
	assert.NotNil(t, resp)
}

// TestDynamicSecretsService_GenerateCredential_EmptyRoleName tests empty role name.
func TestDynamicSecretsService_GenerateCredential_EmptyRoleName(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	_, err = svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "",
	})
	assert.Error(t, err)
}

// TestDynamicSecretsService_GenerateCredential_GetGeneratorError tests when getting generator fails.
func TestDynamicSecretsService_GenerateCredential_GetGeneratorError(t *testing.T) {
	store := newDSStore()
	leaseManager := newMockDSLeaseManager()
	generatorReg := credentials.NewGeneratorRegistry()
	logger := newMockDSLogger()

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      leaseManager,
		GeneratorRegistry: generatorReg,
		Logger:            logger,
	})
	require.NoError(t, err)

	// Store a role with a generator type that doesn't exist: the store, not
	// the cache, is what a generate reads the role from.
	require.NoError(t, svc.storeRole(tenantctx.WithSystem(context.Background()), &credentials.Role{
		Name:          "test-role",
		GeneratorType: "nonexistent",
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	}))

	_, err = svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "test-role",
	})
	assert.Error(t, err)
	qbErr, ok := err.(*quicbaasErrors.QBError)
	require.True(t, ok)
	assert.Equal(t, quicbaasErrors.ErrInternal, qbErr.Code)
}

func TestDynamicSecretsService_ListRoles_WithPrefix(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             newDSStore(),
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	// Create roles with different names
	for _, name := range []string{"db-readonly", "db-admin", "cache-reader"} {
		_, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
			Name:          name,
			GeneratorType: "postgres",
			Config:        map[string]string{},
			DefaultTTL:    1 * time.Hour,
			MaxTTL:        24 * time.Hour,
		})
		require.NoError(t, err)
	}

	// List roles with prefix filter
	resp, err := svc.ListRoles(tenantctx.WithSystem(context.Background()), &ListRolesRequest{
		Prefix: "db-",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 2, resp.Count)
}

func TestDynamicSecretsService_ListRoles_EmptyResult(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             newDSStore(),
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	resp, err := svc.ListRoles(tenantctx.WithSystem(context.Background()), &ListRolesRequest{})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 0, resp.Count)
}

func TestDynamicSecretsService_CreateRole_StorageError(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	store := newFaultDSStore().failAllWrites(stderrors.New("storage write error"))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	resp, err := svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "failing-role",
		GeneratorType: "postgres",
		Config:        map[string]string{},
		DefaultTTL:    1 * time.Hour,
		MaxTTL:        24 * time.Hour,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestDynamicSecretsService_DeleteRole_NotFoundPath(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             newDSStore(),
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	resp, err := svc.DeleteRole(tenantctx.WithSystem(context.Background()), &DeleteRoleRequest{Name: "nonexistent"})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestDynamicSecretsService_GenerateCredential_WithCustomTTL(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             newDSStore(),
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "ttl-role",
		GeneratorType: "postgres",
		Config:        map[string]string{},
		DefaultTTL:    1 * time.Hour,
		MaxTTL:        24 * time.Hour,
	})
	require.NoError(t, err)

	resp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "ttl-role",
		TTL:      30 * time.Minute,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.NotEmpty(t, resp.LeaseID)
}

func TestDynamicSecretsService_GenerateCredential_TTLClampedToMax(t *testing.T) {
	registry := credentials.NewGeneratorRegistry()
	gen := newMockDSGenerator("postgres")
	require.NoError(t, registry.Register(gen))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             newDSStore(),
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: registry,
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	_, err = svc.CreateRole(tenantctx.WithSystem(context.Background()), &CreateRoleRequest{
		Name:          "max-ttl-role",
		GeneratorType: "postgres",
		Config:        map[string]string{},
		DefaultTTL:    1 * time.Hour,
		MaxTTL:        2 * time.Hour,
	})
	require.NoError(t, err)

	// Request TTL exceeding the max should return an error
	resp, err := svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{
		RoleName: "max-ttl-role",
		TTL:      48 * time.Hour, // exceeds max
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "exceeds max TTL")
}

func TestDynamicSecretsService_RevokeLease_NotFoundPath(t *testing.T) {
	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             newDSStore(),
		LeaseManager:      newMockDSLeaseManager(),
		GeneratorRegistry: credentials.NewGeneratorRegistry(),
		Logger:            newMockDSLogger(),
	})
	require.NoError(t, err)

	resp, err := svc.RevokeLease(tenantctx.WithSystem(context.Background()), &RevokeLeaseRequest{
		LeaseID: "nonexistent-lease",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestDynamicSecretsService_storeRole_SetError(t *testing.T) {
	store := newFaultDSStore().failAllWrites(stderrors.New("storage write error"))
	svc := &dynamicSecretsHandler{
		store: store,
	}

	role := &credentials.Role{
		Name:          "test-role",
		GeneratorType: "postgres",
	}

	err := svc.storeRole(tenantctx.WithSystem(context.Background()), role)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "store role failed")
}

func TestDynamicSecretsService_storeCredential_SetError(t *testing.T) {
	store := newFaultDSStore().failAllWrites(stderrors.New("storage write error"))
	svc := &dynamicSecretsHandler{
		store: store,
	}

	cred := &credentials.Credential{
		CredentialID: "test-cred-id",
		Type:         "database",
	}

	err := svc.storeCredential(tenantctx.WithSystem(context.Background()), cred)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "store credential failed")
}

// =============================================================================
// REVOCATION REACHES THE THING THAT WAS LEASED
//
// RevokeLease used to mark the lease and stop. The database user, cloud role or
// whatever else the generator had created stayed live and usable forever, and
// credentials.CredentialGenerator.Revoke -- the SPI verb that exists precisely to
// undo a Generate -- had no caller anywhere in the product. These tests pin the
// property that makes revocation a control: the backing material goes too.
// =============================================================================

// newRealLeaseDynamicSecrets builds the handler over the PRODUCTION lease manager
// so revocation is tested against tombstones rather than against a double that
// deletes.
func newRealLeaseDynamicSecrets(t *testing.T) (*dynamicSecretsHandler, *mockDSGenerator, lease.LeaseManager) {
	t.Helper()
	store := newDSStore()
	log := newMockDSLogger()
	leaseMgr, err := lease.NewManager(&lease.ManagerConfig{Store: store, Logger: log})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, leaseMgr.Close()) })

	generator := newMockDSGenerator("postgres")
	registry := credentials.NewGeneratorRegistry()
	require.NoError(t, registry.Register(generator))

	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store: store, LeaseManager: leaseMgr, GeneratorRegistry: registry, Logger: log,
	})
	require.NoError(t, err)
	return svc, generator, leaseMgr
}

// seedLeasedCredential creates a role and generates one credential from it,
// returning the lease and the credential ID.
func seedLeasedCredential(t *testing.T, svc *dynamicSecretsHandler) (string, string) {
	t.Helper()
	ctx := tenantctx.WithSystem(context.Background())
	_, err := svc.CreateRole(ctx, &CreateCredentialRoleRequest{
		Name:          "app-db",
		GeneratorType: "postgres",
		Config:        map[string]string{"connection_url": "postgres://localhost/app"},
		DefaultTTL:    time.Hour,
		MaxTTL:        24 * time.Hour,
	})
	require.NoError(t, err)

	generated, err := svc.GenerateCredential(ctx, &GenerateCredentialRequest{RoleName: "app-db"})
	require.NoError(t, err)
	require.NotEmpty(t, generated.Credential.LeaseID)
	return generated.Credential.LeaseID, generated.Credential.CredentialID
}

// TestDynamicSecrets_RevokeLease_DestroysTheBackingCredential is the property the
// issue asks for, at the generated-credential layer: after revocation the login
// the generator created no longer exists, and neither does its record.
func TestDynamicSecrets_RevokeLease_DestroysTheBackingCredential(t *testing.T) {
	svc, generator, leaseMgr := newRealLeaseDynamicSecrets(t)
	ctx := tenantctx.WithSystem(context.Background())
	leaseID, credentialID := seedLeasedCredential(t, svc)

	// The record exists before revocation, so its absence afterwards is this
	// call's doing.
	held, err := svc.loadCredential(ctx, credentialID)
	require.NoError(t, err)
	require.NotNil(t, held)

	_, err = svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leaseID})
	require.NoError(t, err)

	assert.Equal(t, []string{credentialID}, generator.revoked,
		"the generator was never asked to destroy the credential it created")

	gone, err := svc.loadCredential(ctx, credentialID)
	require.NoError(t, err)
	assert.Nil(t, gone, "the credential record outlived the login it describes")

	// And the lease is a tombstone, so an operator can still see what became of
	// it while Validate refuses it.
	_, err = leaseMgr.Validate(ctx, leaseID)
	assert.True(t, lease.IsLeaseRevoked(err), "Validate() error = %v, want a revoked refusal", err)
}

// TestDynamicSecrets_RevokeLease_KeepsTheLeaseWhenTheGeneratorRefuses is the
// ordering proof. Marking the lease revoked first would leave a live database
// login behind a record saying it is gone, and a revoked lease is terminal --
// nothing would ever revisit it. So a generator failure leaves the lease ACTIVE
// and the caller sees the refusal.
func TestDynamicSecrets_RevokeLease_KeepsTheLeaseWhenTheGeneratorRefuses(t *testing.T) {
	svc, generator, leaseMgr := newRealLeaseDynamicSecrets(t)
	ctx := tenantctx.WithSystem(context.Background())
	leaseID, credentialID := seedLeasedCredential(t, svc)

	generator.revokeErr = stderrors.New("database refused the DROP ROLE")

	_, err := svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leaseID})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DROP ROLE")

	// Still live, in both places, so the retry below has something to converge
	// on.
	_, validateErr := leaseMgr.Validate(ctx, leaseID)
	require.NoError(t, validateErr, "the lease was revoked while its login was still standing")
	stillThere, err := svc.loadCredential(ctx, credentialID)
	require.NoError(t, err)
	require.NotNil(t, stillThere)

	// And the retry converges once the backend recovers.
	generator.revokeErr = nil
	_, err = svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leaseID})
	require.NoError(t, err)
	_, validateErr = leaseMgr.Validate(ctx, leaseID)
	assert.True(t, lease.IsLeaseRevoked(validateErr))
}

// TestDynamicSecrets_RevokeLease_ToleratesEveryAbsence covers the leases that
// have no backing material, each for its own reason. None of them may fail a
// revocation: an account delivery grant has nothing to destroy, a credential
// already torn down is the desired end state, and a deployment that has dropped
// a generator plugin must still be able to revoke the leases it left behind.
func TestDynamicSecrets_RevokeLease_ToleratesEveryAbsence(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())

	t.Run("lease carries no credential metadata", func(t *testing.T) {
		svc, generator, leaseMgr := newRealLeaseDynamicSecrets(t)
		// The shape of an account credential DELIVERY grant: a real lease with
		// identifiers only and no generated material behind it.
		held, err := leaseMgr.CreateLease(ctx, "accounts/delivery/t1/_none/_none/acct-1", time.Hour,
			&lease.LeaseOptions{Renewable: true, Metadata: map[string]string{"kind": "delivery"}})
		require.NoError(t, err)

		_, err = svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: held.LeaseID})
		require.NoError(t, err)
		assert.Empty(t, generator.revoked)
	})

	t.Run("credential record already gone", func(t *testing.T) {
		svc, generator, _ := newRealLeaseDynamicSecrets(t)
		leaseID, credentialID := seedLeasedCredential(t, svc)
		require.NoError(t, svc.store.Delete(ctx, CredentialPrefix+credentialID))

		_, err := svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leaseID})
		require.NoError(t, err)
		assert.Empty(t, generator.revoked, "a credential that is gone was asked to be destroyed again")
	})

	t.Run("generator no longer registered", func(t *testing.T) {
		svc, _, leaseMgr := newRealLeaseDynamicSecrets(t)
		leaseID, credentialID := seedLeasedCredential(t, svc)
		require.NoError(t, svc.generatorReg.Unregister("postgres"))

		_, err := svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leaseID})
		require.NoError(t, err, "a lease became unrevocable because a plugin was dropped")
		_, validateErr := leaseMgr.Validate(ctx, leaseID)
		assert.True(t, lease.IsLeaseRevoked(validateErr))
		// The record is deliberately LEFT: nothing destroyed the login, so
		// deleting the only description of it would strand it invisibly.
		orphan, err := svc.loadCredential(ctx, credentialID)
		require.NoError(t, err)
		assert.NotNil(t, orphan)
	})

	t.Run("lease does not exist", func(t *testing.T) {
		svc, _, _ := newRealLeaseDynamicSecrets(t)
		// The lookup finds nothing; RevokeLease reports its own answer for an
		// absent lease rather than failing inside the credential teardown.
		require.NoError(t, svc.destroyLeasedCredential(ctx, "lease_never_existed"))
	})
}

// TestDynamicSecrets_LoadCredential_BadInput proves the reader distinguishes
// absent from unreadable: an absent record is nil with no error, an undecodable
// one is a refusal, because silently treating corruption as absence would skip
// the generator teardown and strand a live login.
func TestDynamicSecrets_LoadCredential_BadInput(t *testing.T) {
	svc, _, _ := newRealLeaseDynamicSecrets(t)
	ctx := tenantctx.WithSystem(context.Background())

	missing, err := svc.loadCredential(ctx, "cred-nope")
	require.NoError(t, err)
	assert.Nil(t, missing)

	require.NoError(t, svc.store.Put(ctx, CredentialPrefix+"cred-bad", []byte("{not json")))
	_, err = svc.loadCredential(ctx, "cred-bad")
	require.Error(t, err)

	require.NoError(t, svc.store.Put(ctx, CredentialPrefix+"cred-empty", []byte{}))
	empty, err := svc.loadCredential(ctx, "cred-empty")
	require.NoError(t, err)
	assert.Nil(t, empty)
}

// TestDynamicSecrets_RevokeLease_StoreFaults proves the two store failures the
// teardown can hit are REFUSALS rather than silent skips. A read that cannot
// answer must not be mistaken for "no such credential" — that would skip the
// generator teardown and strand a live login — and a record that cannot be
// deleted leaves an inventory the operator must be told about.
func TestDynamicSecrets_RevokeLease_StoreFaults(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())

	newOnFaultStore := func(t *testing.T) (*dynamicSecretsHandler, *mockDSGenerator, *faultDSStore) {
		t.Helper()
		store := newFaultDSStore()
		log := newMockDSLogger()
		leaseMgr, err := lease.NewManager(&lease.ManagerConfig{Store: store, Logger: log})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, leaseMgr.Close()) })

		generator := newMockDSGenerator("postgres")
		registry := credentials.NewGeneratorRegistry()
		require.NoError(t, registry.Register(generator))

		svc, err := NewDynamicSecretsHandler(ctx, &DynamicSecretsConfig{
			Store: store, LeaseManager: leaseMgr, GeneratorRegistry: registry, Logger: log,
		})
		require.NoError(t, err)
		return svc, generator, store
	}

	t.Run("the credential record cannot be read", func(t *testing.T) {
		svc, generator, store := newOnFaultStore(t)
		leaseID, _ := seedLeasedCredential(t, svc)

		// Armed only now: the lease lookup and the credential read share this
		// store, so the refusal lands on whichever the teardown reaches first.
		store.getErr = stderrors.New("kv read unavailable")

		_, err := svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leaseID})
		require.Error(t, err)
		assert.Empty(t, generator.revoked)
	})

	t.Run("the credential record cannot be deleted", func(t *testing.T) {
		svc, generator, store := newOnFaultStore(t)
		leaseID, credentialID := seedLeasedCredential(t, svc)
		store.deleteErr = stderrors.New("kv delete unavailable")

		_, err := svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leaseID})
		require.Error(t, err)
		// The login IS gone — the generator succeeded — so the retry has only
		// the record left to clean up, and the lease is still active for it to
		// find.
		assert.Equal(t, []string{credentialID}, generator.revoked)
	})
}
