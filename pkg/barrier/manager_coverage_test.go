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

package barrier

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	"github.com/jeremyhahn/go-qrdb/pkg/seal/sealtest"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// Test doubles
// =============================================================================

// deleteFaultBackend wraps a real StorageBackend and forces Delete to return
// an injected (non-ErrSealed) error so the Manager's DeleteRecoveryKeys
// non-sealed error branch can be exercised. Every other method delegates to
// the wrapped backend so the real barrier crypto/state machine is preserved.
type deleteFaultBackend struct {
	inner     qrdbsdk.StorageBackend
	deleteErr error
}

// errDeleteFault is the injected I/O failure used by deleteFaultBackend.
var errDeleteFault = errors.New("barrier_test: injected delete failure")

func (b *deleteFaultBackend) Get(ctx context.Context, key string) ([]byte, error) {
	return b.inner.Get(ctx, key)
}

func (b *deleteFaultBackend) Put(ctx context.Context, key string, data []byte) error {
	return b.inner.Put(ctx, key, data)
}

func (b *deleteFaultBackend) PutIfAbsent(ctx context.Context, key string, data []byte) (bool, error) {
	return b.inner.PutIfAbsent(ctx, key, data)
}

func (b *deleteFaultBackend) Delete(ctx context.Context, key string) error {
	if b.deleteErr != nil {
		return b.deleteErr
	}
	return b.inner.Delete(ctx, key)
}

// CompareAndDelete forwards the guarded delete. The fault this double injects is
// on the unguarded Delete, so the guarded form must reach the real backend
// rather than inherit the fault and make an unrelated test look like a
// compare-and-delete failure.
func (b *deleteFaultBackend) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return b.inner.CompareAndDelete(ctx, key, expected)
}

func (b *deleteFaultBackend) List(ctx context.Context, prefix string) ([]string, error) {
	return b.inner.List(ctx, prefix)
}

func (b *deleteFaultBackend) Exists(ctx context.Context, key string) (bool, error) {
	return b.inner.Exists(ctx, key)
}

func (b *deleteFaultBackend) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	return b.inner.Scan(ctx, prefix, fn)
}

func (b *deleteFaultBackend) Close() error { return b.inner.Close() }

// fakeStrategy is a minimal injectable SealingStrategy used to drive the
// PKCS#11 branch of BuildStrategyChain. The chain builder only inspects
// ID()/Available() and threads the strategy into the returned slice; it never
// invokes the seal/unseal crypto methods, so a no-op implementation faithfully
// represents an externally-injected (go-xkms) strategy for this code path.
type fakeStrategy struct {
	id        qrdbsdk.StrategyID
	available bool
}

func (s *fakeStrategy) ID() qrdbsdk.StrategyID { return s.id }
func (s *fakeStrategy) Available() bool        { return s.available }
func (s *fakeStrategy) HardwareBacked() bool   { return true }

func (s *fakeStrategy) SealRootKey(_ context.Context, _ []byte, _ qrdbsdk.Credentials) (*qrdbsdk.SealedRootKey, error) {
	return nil, errors.New("fakeStrategy: SealRootKey not implemented")
}

func (s *fakeStrategy) UnsealRootKey(_ context.Context, _ *qrdbsdk.SealedRootKey, _ qrdbsdk.Credentials) ([]byte, error) {
	return nil, errors.New("fakeStrategy: UnsealRootKey not implemented")
}

func (s *fakeStrategy) BarrierEncryptor(_ context.Context, _ []byte) (qrdbsdk.SymmetricEncrypter, error) {
	return nil, nil
}

func (s *fakeStrategy) Close() error { return nil }

// newShamirBarrierWithBackend builds a shamir barrier wired to the supplied
// backend so tests can inject faults. It mirrors newShamirBarrier but lets the
// caller own the backend instance. Capture distributors are wired for both
// the ceremony (init/rekey) and recovery share-distribution paths and
// returned alongside the barrier so tests can pull the sealed shares.
func newShamirBarrierWithBackend(t *testing.T, backend qrdbsdk.StorageBackend) (*qrdbsdk.StorageBarrier, *sealtest.Custody) {
	t.Helper()
	soft, err := qrdbsdk.NewSoftwareStrategy(t.Context(), []byte("test-passphrase"))
	require.NoError(t, err)
	shamirStrat, err := qrdbsdk.NewShamirStrategy(2, 3)
	require.NoError(t, err)
	cfg := qrdbsdk.BarrierConfig{
		RootKeyPath:     "test/root-key",
		Shamir:          &qrdbsdk.ShamirConfig{Threshold: 2, TotalShares: 3},
		PreferenceOrder: []qrdbsdk.StrategyID{qrdbsdk.StrategyShamir},
	}
	b, err := qrdbsdk.NewStorageBarrier(slog.Default(), backend, cfg, shamirStrat, soft)
	require.NoError(t, err)
	custody := sealtest.NewCustody("so1", "so2", "so3")
	custody.Distributor.SetHolders(seal.DomainRecovery, "r1", "r2", "r3", "r4")
	custody.Install(b)
	return b, custody
}

// unsealShamir fully unseals a freshly initialized shamir barrier by
// submitting threshold shares. It returns the init shares for reuse.
func unsealShamir(t *testing.T, mgr *Manager, b *qrdbsdk.StorageBarrier, custody *sealtest.Custody) {
	t.Helper()
	_, err := custody.Quorum(t.Context(), b, seal.DomainUnseal, seal.OpUnseal, "so1", "so2")
	require.NoError(t, err)
	require.False(t, mgr.IsSealed(), "barrier should be unsealed after threshold shares")
}

// initAndCollectShares initializes a shamir barrier and returns the shares
// sealed to the ceremony distributor. Per the share-free contract the init
// response itself must carry no share material; this helper asserts that
// invariant on every initialization.
func initAndCollectShares(t *testing.T, mgr *Manager, custody *sealtest.Custody, total, threshold int) {
	t.Helper()
	resp, err := mgr.Initialize(context.Background(), total, threshold)
	require.NoError(t, err)
	// Share-free contract: SealInitResponse has no share fields by type, so
	// the init response cannot carry share material.
	require.IsType(t, (*service.SealInitResponse)(nil), resp)
	for _, h := range []string{"so1", "so2", "so3"} {
		require.NotEmpty(t, custody.Distributor.Share(seal.DomainUnseal, h), "shares must be sealed to the ceremony distributor")
	}
}

// =============================================================================
// Initialize error path
// =============================================================================

func TestManager_Initialize_InitializeShamirError(t *testing.T) {
	// A software-only barrier has no Shamir configuration, so InitializeShamir
	// must surface an error which Manager.Initialize propagates verbatim.
	b := newSoftwareBarrier(t)
	mgr, err := NewManager(b, DefaultConfig(), &testLogger{})
	require.NoError(t, err)

	_, err = mgr.Initialize(context.Background(), 3, 2)
	require.Error(t, err)
}

// =============================================================================
// Unseal error path
// =============================================================================

// =============================================================================
// Rekey default-parameter branches
// =============================================================================

// =============================================================================
// GenerateRecoveryKeys success path
// =============================================================================

func TestManager_GenerateRecoveryKeys_Success(t *testing.T) {
	b, custody := newShamirBarrier(t)
	logger := &testLogger{}
	mgr, err := NewManager(b, DefaultConfig(), logger)
	require.NoError(t, err)

	initAndCollectShares(t, mgr, custody, 3, 2)
	unsealShamir(t, mgr, b, custody)

	keys, err := mgr.GenerateRecoveryKeys(context.Background(), 2)
	require.NoError(t, err)
	assert.Empty(t, keys, "share-free contract: recovery key material must never be returned")
	for _, h := range []string{"r1", "r2", "r3", "r4"} {
		assert.NotEmpty(t, custody.Distributor.Share(seal.DomainRecovery, h), "recovery shares must be sealed to the recovery holders")
	}
	assert.NotEmpty(t, logger.infoFmt, "expected an audit log line on success")
}

// =============================================================================
// DeleteRecoveryKeys branches
// =============================================================================

func TestManager_DeleteRecoveryKeys_Success(t *testing.T) {
	b, custody := newShamirBarrier(t)
	mgr, err := NewManager(b, DefaultConfig(), &testLogger{})
	require.NoError(t, err)

	initAndCollectShares(t, mgr, custody, 3, 2)
	unsealShamir(t, mgr, b, custody)

	// Generate recovery metadata, then delete it on an unsealed barrier so the
	// real Delete call succeeds (not the sealed no-op shortcut).
	_, err = mgr.GenerateRecoveryKeys(context.Background(), 2)
	require.NoError(t, err)

	err = mgr.DeleteRecoveryKeys(context.Background())
	require.NoError(t, err)
}

func TestManager_DeleteRecoveryKeys_BackendError(t *testing.T) {
	backend := &deleteFaultBackend{inner: qrdbsdk.NewMemoryBackend(), deleteErr: errDeleteFault}
	b, custody := newShamirBarrierWithBackend(t, backend)
	mgr, err := NewManager(b, DefaultConfig(), &testLogger{})
	require.NoError(t, err)

	initAndCollectShares(t, mgr, custody, 3, 2)
	unsealShamir(t, mgr, b, custody)

	// Unsealed + injected Delete failure: the error must propagate (it is not
	// ErrSealed, so the idempotent no-op shortcut does not apply).
	err = mgr.DeleteRecoveryKeys(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, errDeleteFault)
}

// =============================================================================
// GenerateRootToken success path
// =============================================================================

// =============================================================================
// BuildStrategyChain PKCS#11 Available()-true / -false branches
// =============================================================================

func TestBuildStrategyChain_PKCS11_AvailableStrategy(t *testing.T) {
	pkcs := &fakeStrategy{id: xkmssdk.StrategyPKCS11, available: true}
	chain, err := BuildStrategyChain(&StrategyChainConfig{
		Kind:           StrategyPKCS11,
		PKCS11Strategy: pkcs,
	})
	require.NoError(t, err)
	require.Len(t, chain, 2)
	assert.Same(t, pkcs, chain[0])
	assert.Equal(t, qrdbsdk.StrategyPassphrase, chain[1].ID())
}

func TestBuildStrategyChain_PKCS11_UnavailableStrategy(t *testing.T) {
	pkcs := &fakeStrategy{id: xkmssdk.StrategyPKCS11, available: false}
	_, err := BuildStrategyChain(&StrategyChainConfig{
		Kind:           StrategyPKCS11,
		PKCS11Strategy: pkcs,
	})
	require.Error(t, err)
	var sue *StrategyUnsupportedError
	assert.True(t, errors.As(err, &sue), "expected StrategyUnsupportedError, got %T", err)
}
