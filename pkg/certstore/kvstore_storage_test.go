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

package certstore

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errMockStorage is a sentinel error returned by the mock KVStore when
// configured to simulate failures.
var errMockStorage = errors.New("mock storage error")

// mockKVStore is go-qrdb's in-memory store with switchable failures.
type mockKVStore struct {
	qrdbsdk.KVStore
	atomic   qrdbsdk.AtomicKVStore
	failPut  bool
	failGet  bool
	failDel  bool
	failList bool
}

func newMockKVStore(t *testing.T) *mockKVStore {
	t.Helper()
	store := qrdbsdk.NewMemoryKVStore()
	return &mockKVStore{KVStore: store, atomic: store}
}

func (m *mockKVStore) Put(ctx context.Context, key string, value []byte) error {
	if m.failPut {
		return errMockStorage
	}
	return m.KVStore.Put(ctx, key, value)
}

func (m *mockKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if m.failPut {
		return false, errMockStorage
	}
	return m.atomic.PutIfAbsent(ctx, key, value)
}

func (m *mockKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return m.atomic.CompareAndSwap(ctx, key, expected, next)
}

func (m *mockKVStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return m.atomic.CompareAndDelete(ctx, key, expected)
}

func (m *mockKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	if m.failGet {
		return nil, errMockStorage
	}
	return m.KVStore.Get(ctx, key)
}

func (m *mockKVStore) Delete(ctx context.Context, key string) error {
	if m.failDel {
		return errMockStorage
	}
	return m.KVStore.Delete(ctx, key)
}

func (m *mockKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if m.failList {
		return errMockStorage
	}
	return m.KVStore.Scan(ctx, prefix, fn)
}

func (m *mockKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	if m.failList {
		return nil, errMockStorage
	}
	return m.KVStore.List(ctx, prefix)
}

// generateTestCert creates a self-signed x509 certificate for testing.
func generateTestCert(t *testing.T, cn string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(derBytes)
	require.NoError(t, err)
	return cert
}

// ---------------------------------------------------------------------------
// Constructor tests
// ---------------------------------------------------------------------------

func TestNewKVStoreCertStorage_Success(t *testing.T) {
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)
	assert.NotNil(t, cs)
}

func TestNewKVStoreCertStorage_NilKVStore(t *testing.T) {
	cs, err := NewKVStoreCertStorage(nil)
	assert.Nil(t, cs)
	assert.ErrorIs(t, err, ErrNilKVStore)
}

// ---------------------------------------------------------------------------
// SaveCert tests
// ---------------------------------------------------------------------------

func TestSaveCert_Success(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "test-save")
	err = cs.SaveCert(ctx, "cert-1", cert)
	require.NoError(t, err)

	// Another opening of the same store reads it.
	reopened, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)
	got, err := reopened.GetCert(ctx, "cert-1")
	require.NoError(t, err)
	assert.Equal(t, cert.Raw, got.Raw)
}

func TestSaveCert_EmptyID(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "test")
	err = cs.SaveCert(ctx, "", cert)
	assert.ErrorIs(t, err, ErrEmptyCertID)
}

func TestSaveCert_NilCert(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	err = cs.SaveCert(ctx, "cert-1", nil)
	assert.ErrorIs(t, err, ErrNilCertificate)
}

func TestSaveCert_StorageFailure(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	store.failPut = true
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "test")
	err = cs.SaveCert(ctx, "cert-1", cert)
	assert.ErrorIs(t, err, ErrStoragePut)
}

// ---------------------------------------------------------------------------
// GetCert tests
// ---------------------------------------------------------------------------

func TestGetCert_Success(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "test-get")
	err = cs.SaveCert(ctx, "cert-1", cert)
	require.NoError(t, err)

	retrieved, err := cs.GetCert(ctx, "cert-1")
	require.NoError(t, err)
	assert.Equal(t, cert.Raw, retrieved.Raw)
	assert.Equal(t, cert.Subject.CommonName, retrieved.Subject.CommonName)
}

func TestGetCert_NotFound(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	retrieved, err := cs.GetCert(ctx, "nonexistent")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrCertNotFound)
}

func TestGetCert_EmptyID(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	retrieved, err := cs.GetCert(ctx, "")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrEmptyCertID)
}

func TestGetCert_CorruptedData(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	require.NoError(t, cs.certs.Put(ctx, &certRecord{CertID: "corrupt", DER: []byte("not-a-certificate")}))

	retrieved, err := cs.GetCert(ctx, "corrupt")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrCertCorrupted)
}

// ---------------------------------------------------------------------------
// DeleteCert tests
// ---------------------------------------------------------------------------

func TestDeleteCert_Success(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "test-delete")
	err = cs.SaveCert(ctx, "cert-del", cert)
	require.NoError(t, err)

	err = cs.DeleteCert(ctx, "cert-del")
	require.NoError(t, err)

	// Verify it was removed.
	retrieved, err := cs.GetCert(ctx, "cert-del")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrCertNotFound)
}

func TestDeleteCert_EmptyID(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	err = cs.DeleteCert(ctx, "")
	assert.ErrorIs(t, err, ErrEmptyCertID)
}

func TestDeleteCert_StorageFailure(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	require.NoError(t, cs.SaveCert(ctx, "cert-1", generateTestCert(t, "test")))
	store.failDel = true

	err = cs.DeleteCert(ctx, "cert-1")
	assert.ErrorIs(t, err, ErrStorageDelete)
}

// ---------------------------------------------------------------------------
// SaveCertChain tests
// ---------------------------------------------------------------------------

func TestSaveCertChain_Success(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert1 := generateTestCert(t, "chain-leaf")
	cert2 := generateTestCert(t, "chain-root")
	chain := []*x509.Certificate{cert1, cert2}

	err = cs.SaveCertChain(ctx, "chain-1", chain)
	require.NoError(t, err)

	reopened, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)
	got, err := reopened.GetCertChain(ctx, "chain-1")
	require.NoError(t, err)
	assert.Len(t, got, 2)
}

func TestSaveCertChain_EmptyID(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "chain-cert")
	err = cs.SaveCertChain(ctx, "", []*x509.Certificate{cert})
	assert.ErrorIs(t, err, ErrEmptyCertID)
}

func TestSaveCertChain_EmptyChain(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	err = cs.SaveCertChain(ctx, "chain-1", nil)
	assert.ErrorIs(t, err, ErrEmptyCertChain)

	err = cs.SaveCertChain(ctx, "chain-1", []*x509.Certificate{})
	assert.ErrorIs(t, err, ErrEmptyCertChain)
}

func TestSaveCertChain_NilCertInChain(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "valid")
	err = cs.SaveCertChain(ctx, "chain-1", []*x509.Certificate{cert, nil})
	assert.ErrorIs(t, err, ErrNilCertInChain)
}

func TestSaveCertChain_StorageFailure(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	store.failPut = true
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "chain-cert")
	err = cs.SaveCertChain(ctx, "chain-1", []*x509.Certificate{cert})
	assert.ErrorIs(t, err, ErrStoragePut)
}

// ---------------------------------------------------------------------------
// GetCertChain tests
// ---------------------------------------------------------------------------

func TestGetCertChain_Success(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert1 := generateTestCert(t, "chain-leaf")
	cert2 := generateTestCert(t, "chain-intermediate")
	cert3 := generateTestCert(t, "chain-root")
	chain := []*x509.Certificate{cert1, cert2, cert3}

	err = cs.SaveCertChain(ctx, "chain-1", chain)
	require.NoError(t, err)

	retrieved, err := cs.GetCertChain(ctx, "chain-1")
	require.NoError(t, err)
	require.Len(t, retrieved, 3)
	assert.Equal(t, cert1.Raw, retrieved[0].Raw)
	assert.Equal(t, cert2.Raw, retrieved[1].Raw)
	assert.Equal(t, cert3.Raw, retrieved[2].Raw)
}

func TestGetCertChain_NotFound(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	retrieved, err := cs.GetCertChain(ctx, "nonexistent")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrCertChainNotFound)
}

func TestGetCertChain_EmptyID(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	retrieved, err := cs.GetCertChain(ctx, "")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrEmptyCertID)
}

func TestGetCertChain_CorruptedData(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	good := generateTestCert(t, "good").Raw
	require.NoError(t, cs.chains.Put(ctx, &chainRecord{CertID: "corrupt", DERs: [][]byte{good, []byte("bad")}}))

	retrieved, err := cs.GetCertChain(ctx, "corrupt")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrChainCorrupted)
}

func TestGetCertChain_EmptyRecord(t *testing.T) {
	ctx := context.Background()
	cs, err := NewKVStoreCertStorage(newMockKVStore(t))
	require.NoError(t, err)
	require.NoError(t, cs.chains.Put(ctx, &chainRecord{CertID: "empty"}))

	retrieved, err := cs.GetCertChain(ctx, "empty")
	assert.Nil(t, retrieved)
	assert.ErrorIs(t, err, ErrChainCorrupted)
}

// TestReads_StorageFailureIsNotAbsence: a store that cannot be read is an
// error with its cause, never "not found".
func TestReads_StorageFailureIsNotAbsence(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)
	store.failGet = true

	_, err = cs.GetCert(ctx, "cert-1")
	assert.ErrorIs(t, err, ErrStorageGet)
	assert.ErrorIs(t, err, errMockStorage)
	assert.NotErrorIs(t, err, ErrCertNotFound)

	_, err = cs.GetCertChain(ctx, "chain-1")
	assert.ErrorIs(t, err, ErrStorageGet)
	assert.NotErrorIs(t, err, ErrCertChainNotFound)

	exists, err := cs.CertExists(ctx, "cert-1")
	assert.False(t, exists)
	assert.ErrorIs(t, err, ErrStorageGet)
}

// TestCertAndChainShareAnID: the two are separate records.
func TestCertAndChainShareAnID(t *testing.T) {
	ctx := context.Background()
	cs, err := NewKVStoreCertStorage(newMockKVStore(t))
	require.NoError(t, err)
	leaf, root := generateTestCert(t, "leaf"), generateTestCert(t, "root")
	require.NoError(t, cs.SaveCert(ctx, "same", leaf))
	require.NoError(t, cs.SaveCertChain(ctx, "same", []*x509.Certificate{leaf, root}))
	require.NoError(t, cs.DeleteCert(ctx, "same"))

	chain, err := cs.GetCertChain(ctx, "same")
	require.NoError(t, err)
	assert.Len(t, chain, 2)
}

// ---------------------------------------------------------------------------
// ListCerts tests
// ---------------------------------------------------------------------------

func TestListCerts_Success(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert1 := generateTestCert(t, "list-1")
	cert2 := generateTestCert(t, "list-2")
	err = cs.SaveCert(ctx, "alpha", cert1)
	require.NoError(t, err)
	err = cs.SaveCert(ctx, "beta", cert2)
	require.NoError(t, err)

	// Also save a chain to verify it is excluded.
	err = cs.SaveCertChain(ctx, "gamma", []*x509.Certificate{cert1})
	require.NoError(t, err)

	ids, err := cs.ListCerts(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha", "beta"}, ids, "chains are not listed")
}

func TestListCerts_Empty(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	ids, err := cs.ListCerts(ctx)
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestListCerts_StorageFailure(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	store.failList = true
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	ids, err := cs.ListCerts(ctx)
	assert.Nil(t, ids)
	assert.ErrorIs(t, err, ErrStorageList)
}

// ---------------------------------------------------------------------------
// CertExists tests
// ---------------------------------------------------------------------------

func TestCertExists_True(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert := generateTestCert(t, "exists-test")
	err = cs.SaveCert(ctx, "exists-1", cert)
	require.NoError(t, err)

	exists, err := cs.CertExists(ctx, "exists-1")
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestCertExists_False(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	exists, err := cs.CertExists(ctx, "nonexistent")
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestCertExists_EmptyID(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	exists, err := cs.CertExists(ctx, "")
	assert.False(t, exists)
	assert.ErrorIs(t, err, ErrEmptyCertID)
}

// ---------------------------------------------------------------------------
// Close tests
// ---------------------------------------------------------------------------

func TestClose_Success(t *testing.T) {
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	err = cs.Close()
	assert.NoError(t, err)
}

func TestClose_Idempotent(t *testing.T) {
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	err = cs.Close()
	assert.NoError(t, err)
	err = cs.Close()
	assert.NoError(t, err)
}

// ---------------------------------------------------------------------------
// NilCertInChainError tests
// ---------------------------------------------------------------------------

func TestNilCertInChainError_ErrorMessage(t *testing.T) {
	err := &NilCertInChainError{Index: 2}
	assert.Equal(t, ErrNilCertInChain.Error(), err.Error())
}

func TestNilCertInChainError_Is(t *testing.T) {
	err := &NilCertInChainError{Index: 0}
	assert.ErrorIs(t, err, ErrNilCertInChain)
}

// ---------------------------------------------------------------------------
// SaveCert then overwrite test
// ---------------------------------------------------------------------------

func TestSaveCert_Overwrite(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert1 := generateTestCert(t, "original")
	cert2 := generateTestCert(t, "replacement")

	err = cs.SaveCert(ctx, "overwrite-1", cert1)
	require.NoError(t, err)

	err = cs.SaveCert(ctx, "overwrite-1", cert2)
	require.NoError(t, err)

	retrieved, err := cs.GetCert(ctx, "overwrite-1")
	require.NoError(t, err)
	assert.Equal(t, cert2.Raw, retrieved.Raw)
	assert.Equal(t, "replacement", retrieved.Subject.CommonName)
}

// ---------------------------------------------------------------------------
// SaveCertChain then overwrite test
// ---------------------------------------------------------------------------

func TestSaveCertChain_Overwrite(t *testing.T) {
	ctx := context.Background()
	store := newMockKVStore(t)
	cs, err := NewKVStoreCertStorage(store)
	require.NoError(t, err)

	cert1 := generateTestCert(t, "first-chain-cert")
	cert2 := generateTestCert(t, "second-chain-cert")
	cert3 := generateTestCert(t, "third-chain-cert")

	err = cs.SaveCertChain(ctx, "chain-overwrite", []*x509.Certificate{cert1})
	require.NoError(t, err)

	err = cs.SaveCertChain(ctx, "chain-overwrite", []*x509.Certificate{cert2, cert3})
	require.NoError(t, err)

	retrieved, err := cs.GetCertChain(ctx, "chain-overwrite")
	require.NoError(t, err)
	require.Len(t, retrieved, 2)
	assert.Equal(t, cert2.Raw, retrieved[0].Raw)
	assert.Equal(t, cert3.Raw, retrieved[1].Raw)
}
