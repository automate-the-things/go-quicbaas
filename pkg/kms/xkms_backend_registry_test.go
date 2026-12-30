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

// TestXKMSBackend_UpgradeMigratesKeyRotatedWithoutRegistry: a key rotated
// before versions were recorded (RotateKey without a registry writes
// keyID_v2..vN and no record) keeps its versions once a registry is set.
// The first read records the owned run, Encrypt seals with the last version,
// Decrypt opens every old version, and the next rotation takes N+1.
func TestXKMSBackend_UpgradeMigratesKeyRotatedWithoutRegistry(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	const keyID = "upgrade-rotated"
	keyNames := newSharedKeyNameStore(t)
	legacy, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType:  config.BackendTypeSoftware,
		Logger:       &mockLogger{},
		KeyNameStore: keyNames,
	})
	require.NoError(t, err)
	createKeyNameTestKey(t, legacy, keyID)

	sealed := map[uint64][]byte{}
	seal := func(version uint64) {
		blob, err := legacy.Encrypt(ctx, keyID, []byte(fmt.Sprintf("sealed under v%d", version)), nil)
		require.NoError(t, err)
		got, err := CiphertextKeyVersion(blob)
		require.NoError(t, err)
		require.Equal(t, version, got)
		sealed[version] = blob
	}
	seal(1)
	for v := uint64(2); v <= 3; v++ {
		_, err := legacy.RotateKey(ctx, keyID)
		require.NoError(t, err)
		seal(v)
	}

	registry := kvstore.NewMemory()
	upgraded := newSharedRegistryTestBackend(t, registry, keyNames)
	recordKey := upgraded.versionRecordKey(keyID)
	exists, err := registry.Exists(ctx, recordKey)
	require.NoError(t, err)
	require.False(t, exists, "the key was rotated before versions were recorded")

	version, err := upgraded.CurrentVersion(ctx, keyID)
	require.NoError(t, err)
	assert.Equal(t, 3, version, "the owned run keyID_v2..v3 is the key's version")
	record, err := registry.Get(ctx, recordKey)
	require.NoError(t, err)
	assert.Equal(t, "3", string(record), "the migrated version is recorded")

	blob, err := upgraded.Encrypt(ctx, keyID, []byte("after upgrade"), nil)
	require.NoError(t, err)
	got, err := CiphertextKeyVersion(blob)
	require.NoError(t, err)
	assert.Equal(t, uint64(3), got, "Encrypt seals with the migrated version, not the base key")

	for v, old := range sealed {
		plain, err := upgraded.Decrypt(ctx, keyID, old, nil)
		require.NoError(t, err, "a ciphertext sealed under kv=%d opens after the upgrade", v)
		assert.Equal(t, fmt.Sprintf("sealed under v%d", v), string(plain))
	}

	meta, err := upgraded.RotateKey(ctx, keyID)
	require.NoError(t, err, "rotation after the upgrade does not find its version's name taken")
	assert.Equal(t, 4, meta.Version)
	record, err = registry.Get(ctx, recordKey)
	require.NoError(t, err)
	assert.Equal(t, "4", string(record))

	// A node that starts after the migration reads the record.
	fresh := newSharedRegistryTestBackend(t, registry, keyNames)
	version, err = fresh.CurrentVersion(ctx, keyID)
	require.NoError(t, err)
	assert.Equal(t, 4, version)
}

// TestXKMSBackend_MigrationKeepsRotationRecord: a migration that finds a
// record written after its read (a rotation) returns that record and does
// not overwrite it.
func TestXKMSBackend_MigrationKeepsRotationRecord(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	const keyID = "upgrade-raced"
	keyNames := newSharedKeyNameStore(t)
	legacy, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType:  config.BackendTypeSoftware,
		Logger:       &mockLogger{},
		KeyNameStore: keyNames,
	})
	require.NoError(t, err)
	createKeyNameTestKey(t, legacy, keyID)
	_, err = legacy.RotateKey(ctx, keyID)
	require.NoError(t, err)

	registry := kvstore.NewMemory()
	upgraded := newSharedRegistryTestBackend(t, registry, keyNames)
	// The record a rotation on another node wrote between this node's
	// record read and its migration.
	require.NoError(t, registry.Put(ctx, upgraded.versionRecordKey(keyID), []byte("5")))

	version, err := upgraded.migrateVersionRecord(ctx, registry, keyID, AlgAES256GCM)
	require.NoError(t, err)
	assert.Equal(t, 5, version)
	record, err := registry.Get(ctx, upgraded.versionRecordKey(keyID))
	require.NoError(t, err)
	assert.Equal(t, "5", string(record), "the migration keeps the rotation's record")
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
