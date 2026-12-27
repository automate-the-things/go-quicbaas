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

package catalog

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/objectstore"
)

const encryptingStoreTestKey = "store-key"

// newEncryptionManagerForStore returns a real encryption manager over dek.
func newEncryptionManagerForStore(t *testing.T, dek DEKProvider) EncryptionManager {
	t.Helper()
	manager, err := NewEncryptionManager(dek, config.NewObjectStoreResolver(&config.ObjectStoreFullConfig{}, &config.NodeObjectStorageConfig{}))
	require.NoError(t, err)
	return manager
}

// newEncryptedBackend registers an encrypting memory backend named "primary"
// and returns its store and the raw store under it.
func newEncryptedBackend(t *testing.T, dek DEKProvider) (BackendManager, objectstore.Store, objectstore.Store) {
	t.Helper()
	mgr, err := NewBackendManager(nil)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, mgr.Close()) })
	require.NoError(t, mgr.RegisterBackend("primary", &BackendConfig{
		Type:       "memory",
		Enabled:    true,
		Encryption: &BackendEncryption{Manager: newEncryptionManagerForStore(t, dek), KeyID: encryptingStoreTestKey},
	}))
	store, err := mgr.GetBackend("primary")
	require.NoError(t, err)
	wrapped, ok := store.(*encryptingStore)
	require.True(t, ok, "RegisterBackend wraps the store")
	return mgr, store, wrapped.inner
}

func readObject(t *testing.T, store objectstore.Store, key string) []byte {
	t.Helper()
	r, err := store.GetWithContext(context.Background(), key)
	require.NoError(t, err)
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	return data
}

func TestEncryptingStore_StoresCiphertextAndReadsPlaintext(t *testing.T) {
	ctx := context.Background()
	_, store, raw := newEncryptedBackend(t, newMockDEKProvider())

	for name, content := range map[string]string{
		"text":  "plaintext-marker",
		"empty": "",
		"large": strings.Repeat("plaintext-marker", 1<<16),
	} {
		require.NoError(t, store.PutWithContext(ctx, name, strings.NewReader(content)))
		stored := readObject(t, raw, name)
		assert.True(t, bytes.HasPrefix(stored, encryptedObjectMagic), name)
		assert.NotContains(t, string(stored), "plaintext-marker", name)
		assert.True(t, content == string(readObject(t, store, name)), "%s reads back", name)
	}

	keys, err := store.ListWithContext(ctx, "")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"text", "empty", "large"}, keys)

	require.NoError(t, store.DeleteWithContext(ctx, "text"))
	_, err = store.GetWithContext(ctx, "text")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrObjectNotEncrypted, "a missing object is reported as the backend reports it")
}

// A put that cannot be encrypted, or could not be read back, writes nothing
// and leaves an object already stored as it was.
func TestEncryptingStore_RefusedPutWritesNothing(t *testing.T) {
	ctx := context.Background()
	errKey := errors.New("test: key unavailable")
	errRead := errors.New("test: read failed")
	noWrappedKey := func(ctx context.Context, req *GetDEKRequest) (*GetDEKResponse, error) {
		res, err := newMockDEKProvider().GetDEK(ctx, req)
		if err == nil {
			res.WrappedKey = nil
		}
		return res, err
	}
	keyGone := func(context.Context, *GetDEKRequest) (*GetDEKResponse, error) { return nil, errKey }

	tests := []struct {
		name string
		dek  func(context.Context, *GetDEKRequest) (*GetDEKResponse, error)
		data io.Reader
		want error
	}{
		{"key unavailable", keyGone, strings.NewReader("new"), errKey},
		{"no wrapped data key", noWrappedKey, strings.NewReader("new"), ErrObjectFrameInvalid},
		{"data cannot be read", nil, iotest.ErrReader(errRead), errRead},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dek := newMockDEKProvider()
			_, store, raw := newEncryptedBackend(t, dek)
			require.NoError(t, store.PutWithContext(ctx, "kept", strings.NewReader("old")))
			before := readObject(t, raw, "kept")

			dek.getDEKFunc = tt.dek
			require.ErrorIs(t, store.PutWithContext(ctx, "kept", tt.data), tt.want)
			require.Error(t, store.PutWithContext(ctx, "new", tt.data))

			keys, err := raw.ListWithContext(ctx, "")
			require.NoError(t, err)
			assert.Equal(t, []string{"kept"}, keys)
			assert.Equal(t, before, readObject(t, raw, "kept"))
		})
	}
}

func TestEncryptingStore_RefusesDataItDidNotSeal(t *testing.T) {
	ctx := context.Background()
	_, store, raw := newEncryptedBackend(t, newMockDEKProvider())
	require.NoError(t, store.PutWithContext(ctx, "source", strings.NewReader("content")))
	sealed := readObject(t, raw, "source")

	// frame builds a stored object from a header and a ciphertext.
	frame := func(enc *LocationEncryption, ciphertext []byte) []byte {
		header, err := msgpack.Marshal(enc)
		require.NoError(t, err)
		var b bytes.Buffer
		b.Write(encryptedObjectMagic)
		writeLengthPrefixed(&b, header)
		b.Write(ciphertext)
		return b.Bytes()
	}
	header, ciphertext, ok := cutLengthPrefixed(sealed[len(encryptedObjectMagic):])
	require.True(t, ok)
	altered := func(change func(*LocationEncryption)) []byte {
		var enc LocationEncryption
		require.NoError(t, msgpack.Unmarshal(header, &enc))
		change(&enc)
		return frame(&enc, ciphertext)
	}
	flipped := bytes.Clone(sealed)
	flipped[len(flipped)-1] ^= 1

	tests := []struct {
		name   string
		stored []byte
		want   error
	}{
		{"plaintext", []byte("content"), ErrObjectNotEncrypted},
		{"empty", nil, ErrObjectNotEncrypted},
		{"other frame version", append([]byte("QBENCOB\x02"), sealed[len(encryptedObjectMagic):]...), ErrObjectNotEncrypted},
		{"no header length", encryptedObjectMagic, ErrObjectFrameInvalid},
		{"header cut short", sealed[:len(encryptedObjectMagic)+lengthPrefixSize+3], ErrObjectFrameInvalid},
		{"null header", frame(nil, []byte("content")), ErrObjectFrameInvalid},
		{"header is no location", append(bytes.Clone(encryptedObjectMagic), 0, 0, 0, 1, 0x01), ErrObjectFrameInvalid},
		{"another store key", altered(func(e *LocationEncryption) { e.KeyID = "other" }), ErrObjectFrameInvalid},
		{"no wrapped key", altered(func(e *LocationEncryption) { e.WrappedKey = nil }), ErrObjectFrameInvalid},
		{"no nonce", altered(func(e *LocationEncryption) { e.Nonce = nil }), ErrObjectFrameInvalid},
		{"moved from another key", sealed, ErrObjectKeyMismatch},
		{"altered ciphertext", flipped, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, raw.PutWithContext(ctx, "target", bytes.NewReader(tt.stored)))
			r, err := store.GetWithContext(ctx, "target")
			require.Error(t, err)
			assert.Nil(t, r)
			if tt.want != nil {
				assert.ErrorIs(t, err, tt.want)
			}
		})
	}
}

// Replacing a backend's store, as an administrator's settings change does,
// keeps the encryption: also when the new configuration does not mention it.
func TestBackendManager_ReplaceKeepsEncryption(t *testing.T) {
	mgr, _, _ := newEncryptedBackend(t, newMockDEKProvider())
	kept, err := mgr.GetBackendConfig("primary")
	require.NoError(t, err)

	for name, next := range map[string]*BackendConfig{
		"registered configuration": kept,
		"new configuration":        {Type: "memory", Enabled: true},
	} {
		require.NoError(t, mgr.ReplaceBackend("primary", next), name)
		store, err := mgr.GetBackend("primary")
		require.NoError(t, err)
		assert.IsType(t, &encryptingStore{}, store, name)
	}
}

func TestBackendManager_EncryptionConfig(t *testing.T) {
	mgr, err := NewBackendManager(nil)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, mgr.Close()) })
	manager := newEncryptionManagerForStore(t, newMockDEKProvider())

	assert.ErrorIs(t, mgr.RegisterBackend("a", &BackendConfig{Type: "memory", Encryption: &BackendEncryption{KeyID: "k"}}), ErrEncryptionManagerNil)
	assert.ErrorIs(t, mgr.RegisterBackend("a", &BackendConfig{Type: "memory", Encryption: &BackendEncryption{Manager: manager}}), ErrKeyIDEmpty)

	require.NoError(t, mgr.RegisterBackend("plain", &BackendConfig{Type: "memory", Enabled: true}))
	store, err := mgr.GetBackend("plain")
	require.NoError(t, err)
	_, wrapped := store.(*encryptingStore)
	assert.False(t, wrapped, "a backend without encryption keeps its own store")
}
