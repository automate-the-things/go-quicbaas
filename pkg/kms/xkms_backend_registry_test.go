package kms

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

func newRegistryTestBackend(t *testing.T, registry interfaces.KVStore) *XKMSBackend {
	t.Helper()
	b := newKeyNameTestBackend(t)
	b.SetKeyRegistry(registry)
	return b
}

// failOncePutKVStore is a KVStore whose next Put fails once armed.
type failOncePutKVStore struct {
	interfaces.KVStore
	mu   sync.Mutex
	fail bool
}

func (s *failOncePutKVStore) arm() {
	s.mu.Lock()
	s.fail = true
	s.mu.Unlock()
}

func (s *failOncePutKVStore) Put(ctx context.Context, key string, value []byte) error {
	s.mu.Lock()
	fail := s.fail
	s.fail = false
	s.mu.Unlock()
	if fail {
		return errors.New("registry: no leader")
	}
	return s.KVStore.Put(ctx, key, value)
}

// TestXKMSBackend_RotateFailedVersionRecordRollsBack: a rotation whose version
// record cannot be written deletes the new version from its backend and
// releases its ownership claim, so the next rotation takes the same version;
// a failed delete is reported with the record error.
func TestXKMSBackend_RotateFailedVersionRecordRollsBack(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	ownerRecordExists := func(t *testing.T, backend *XKMSBackend, keyID string) bool {
		t.Helper()
		attrs := backend.xkmsKeyAttributes(backend.buildVersionedKeyID(keyID, 2), AlgAES256GCM)
		ok, err := backend.keyNames.Exists(ctx, xkmsKeyOwnerRecord(backend.xkmsKeyIdentity(attrs)))
		require.NoError(t, err)
		return ok
	}

	t.Run("record write fails", func(t *testing.T) {
		const keyID = "rotate-record-fails"
		registry := &failOncePutKVStore{KVStore: kvstore.NewMemory()}
		backend := newRegistryTestBackend(t, registry)
		createKeyNameTestKey(t, backend, keyID)

		registry.arm()
		_, err := backend.RotateKey(ctx, keyID)
		require.Error(t, err)

		left, err := backend.listStoredKeyIDs(ctx, keyID+"_v")
		require.NoError(t, err)
		assert.Empty(t, left, "the unrecorded version is deleted from the backend")
		assert.False(t, ownerRecordExists(t, backend, keyID), "the unrecorded version's claim is released")

		meta, err := backend.RotateKey(ctx, keyID)
		require.NoError(t, err, "a later rotation is not blocked by the failed one")
		assert.Equal(t, 2, meta.Version)
		assert.True(t, ownerRecordExists(t, backend, keyID), "the recorded version holds its claim")
	})

	t.Run("delete fails", func(t *testing.T) {
		const keyID = "rotate-record-delete-fails"
		registry := &failOncePutKVStore{KVStore: kvstore.NewMemory()}
		backend := newRegistryTestBackend(t, registry)
		createKeyNameTestKey(t, backend, keyID)

		deleteErr := errors.New("xkms: storage unavailable")
		orig := deleteXKMSKey
		t.Cleanup(func() { deleteXKMSKey = orig })
		deleteXKMSKey = func(context.Context, *xkmssdk.KeyAttributes) error { return deleteErr }

		registry.arm()
		_, err := backend.RotateKey(ctx, keyID)
		require.Error(t, err)
		assert.True(t, errors.Is(err, deleteErr), "the delete failure is reported: %v", err)
		assert.Contains(t, err.Error(), "record version 2")
	})
}

// newSharedKeyNameStore returns one in-memory key-name ownership store for
// several test backends to share, as the nodes of a cluster share the
// persistent store in production.
func newSharedKeyNameStore(t *testing.T) xkmssdk.StorageBackend {
	t.Helper()
	store, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	return store
}

// newSharedRegistryTestBackend is newRegistryTestBackend over a key-name
// store the caller shares between backends, so an owner record one node
// writes (a rotated version naming its parent) is seen by the others.
func newSharedRegistryTestBackend(t *testing.T, registry interfaces.KVStore, keyNames xkmssdk.StorageBackend) *XKMSBackend {
	t.Helper()
	b, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType:  config.BackendTypeSoftware,
		Logger:       &mockLogger{},
		KeyNameStore: keyNames,
	})
	require.NoError(t, err)
	b.SetKeyRegistry(registry)
	return b
}

// A system key stored under the literal name that a tenant key ID encodes to
// is not that tenant's key: only a key whose owner record names the tenant key
// ID resolves for it.
func TestXKMSBackend_NativeEncodedNameNotResolvedForTenant(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newRegistryTestBackend(t, kvstore.NewMemory())
	const tenantKeyID = "tenant/alice/k1"
	literal := xkmsKeyName(tenantKeyID)

	// The legacy key, stored directly through the xkms service under the
	// literal encoded name, without any owner record.
	createRawKeyNameTestKey(t, backend, tenantKeyID)

	_, err := backend.GetKeyMetadata(ctx, tenantKeyID)
	assert.ErrorIs(t, err, ErrKeyNotFound)
	_, err = backend.Encrypt(ctx, tenantKeyID, []byte("p"), nil)
	assert.ErrorIs(t, err, ErrKeyNotFound)

	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:                 tenantKeyID,
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	})
	assert.Error(t, err, "a create colliding with an unowned stored name must be refused")
	_, err = backend.GetKeyMetadata(ctx, tenantKeyID)
	assert.ErrorIs(t, err, ErrKeyNotFound)

	// The legacy key stays reachable by its literal system name.
	kid := fmt.Sprintf("%s:encryption:aes256-gcm:%s", config.BackendTypeSoftware, literal)
	_, err = dbxkms.GetSymmetricKey(ctx, kid)
	assert.NoError(t, err)
}

// Deleting a key never deletes an independent key named like one of its
// versions: only versions recorded at rotation are deleted. RotateKey of the
// base key is refused while the independent key holds its next version's name.
func TestXKMSBackend_DeleteKeepsIndependentVersionNamedKey(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	registry := kvstore.NewMemory()
	backend := newRegistryTestBackend(t, registry)
	createKeyNameTestKey(t, backend, "report")
	createKeyNameTestKey(t, backend, "report_v2")

	_, err := backend.RotateKey(ctx, "report")
	require.ErrorIs(t, err, ErrVersionNameTaken, "rotation does not adopt the independent report_v2")
	exists, err := registry.Exists(ctx, backend.versionRecordKey("report"))
	require.NoError(t, err)
	assert.False(t, exists, "a refused rotation writes no version record")
	assertKeyRoundTrips(t, backend, "report_v2")
	meta, err := backend.GetKeyMetadata(ctx, "report")
	require.NoError(t, err)
	assert.Equal(t, 1, meta.Version)

	require.NoError(t, backend.DeleteKey(ctx, "report"))

	_, err = backend.GetKeyMetadata(ctx, "report_v2")
	require.NoError(t, err, "the independent key must survive the delete")
	assertKeyRoundTrips(t, backend, "report_v2")

	fresh := newRegistryTestBackend(t, registry)
	_, err = fresh.GetKeyMetadata(ctx, "report")
	assert.ErrorIs(t, err, ErrKeyNotFound)
	meta, err = fresh.GetKeyMetadata(ctx, "report_v2")
	require.NoError(t, err)
	assert.Equal(t, 1, meta.Version)
	assertKeyRoundTrips(t, fresh, "report_v2")
}

// TestXKMSBackend_MissingKeyWritesNoVersionRecord: a version lookup of a key
// that is not stored reports version 1 and records nothing for it.
func TestXKMSBackend_MissingKeyWritesNoVersionRecord(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	registry := kvstore.NewMemory()
	backend := newRegistryTestBackend(t, registry)
	version, err := backend.storedVersion(ctx, "absent")
	require.NoError(t, err)
	assert.Equal(t, 1, version)
	exists, err := registry.Exists(ctx, backend.versionRecordKey("absent"))
	require.NoError(t, err)
	assert.False(t, exists)
}

// TestXKMSBackend_NewKeyIsVersionOneWithoutRecord: a key that has never been
// rotated has no version record and is version 1; reading its version writes
// none, and RotateKey is what records "2".
func TestXKMSBackend_NewKeyIsVersionOneWithoutRecord(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	registry := kvstore.NewMemory()
	backend := newRegistryTestBackend(t, registry)
	createKeyNameTestKey(t, backend, "fresh")
	recordKey := backend.versionRecordKey("fresh")

	version, err := backend.CurrentVersion(ctx, "fresh")
	require.NoError(t, err)
	assert.Equal(t, 1, version)
	exists, err := registry.Exists(ctx, recordKey)
	require.NoError(t, err)
	assert.False(t, exists, "reading a never-rotated key's version must write no record")

	_, err = backend.RotateKey(ctx, "fresh")
	require.NoError(t, err)
	record, err := registry.Get(ctx, recordKey)
	require.NoError(t, err)
	assert.Equal(t, "2", string(record))
}

// Decrypt reads the cached version while RotateKey changes it.
func TestXKMSBackend_DecryptConcurrentRotate_RealXKMS(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newRegistryTestBackend(t, kvstore.NewMemory())
	const keyID = "rot-dec-race"
	createKeyNameTestKey(t, backend, keyID)

	const (
		decrypters = 4
		perWorker  = 15
		rotations  = 8
	)
	plaintext := []byte("sealed before rotation")
	blob, err := backend.Encrypt(ctx, keyID, plaintext, nil)
	require.NoError(t, err)

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for w := 0; w < decrypters; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				got, decErr := backend.Decrypt(ctx, keyID, blob, nil)
				mu.Lock()
				if decErr != nil {
					errs = append(errs, decErr)
				} else if string(got) != string(plaintext) {
					errs = append(errs, fmt.Errorf("plaintext mismatch: %q", got))
				}
				mu.Unlock()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for r := 0; r < rotations; r++ {
			if _, rotErr := backend.RotateKey(ctx, keyID); rotErr != nil {
				mu.Lock()
				errs = append(errs, rotErr)
				mu.Unlock()
			}
		}
	}()
	wg.Wait()
	require.Empty(t, errs)
}
