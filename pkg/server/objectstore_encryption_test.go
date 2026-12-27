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

package server

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

func TestEnsureObjectStoreKey(t *testing.T) {
	errMiss := &qberrors.QBError{Code: qberrors.ErrNotFound, Op: "test", Err: kms.ErrKeyNotFound}
	errGet := errors.New("test: kms unreachable")
	errGen := errors.New("test: generate failed")
	tests := []struct {
		name string
		kms  *fakePolicyKMS
		want error
		gens []string
	}{
		{"existing key is kept", &fakePolicyKMS{}, nil, nil},
		{"missing key is created", &fakePolicyKMS{getErrs: []error{errMiss}}, nil, []string{"k"}},
		{"another lookup failure creates nothing", &fakePolicyKMS{getErrs: []error{errGet}}, errGet, nil},
		{"failed creation is returned", &fakePolicyKMS{getErrs: []error{errMiss}, genErr: errGen}, errGen, []string{"k"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			history := &fakeKeyHistory{}
			assert.ErrorIs(t, ensureObjectStoreKey(context.Background(), tt.kms, "hot", "k", history), tt.want)
			assert.Equal(t, tt.gens, tt.kms.gens)
			assert.Equal(t, tt.want == nil, history.recorded, "the key is recorded once it exists")
		})
	}
}

// fakeKeyHistory is an objectStoreKeyHistory that keeps its answers in memory.
type fakeKeyHistory struct {
	recorded bool
	usedErr  error
}

func (h *fakeKeyHistory) used(context.Context) (bool, error) { return h.recorded, h.usedErr }

func (h *fakeKeyHistory) record(context.Context) error {
	h.recorded = true
	return nil
}

func TestEnsureObjectStoreKey_HistoryDecidesACreation(t *testing.T) {
	miss := func() *fakePolicyKMS { return &fakePolicyKMS{getErrs: []error{kms.ErrKeyNotFound}} }

	used := miss()
	var missing *ObjectStoreKeyMissingError
	require.ErrorAs(t, ensureObjectStoreKey(context.Background(), used, "hot", "k", &fakeKeyHistory{recorded: true}), &missing)
	assert.Equal(t, ObjectStoreKeyMissingError{Backend: "hot", KeyID: "k"}, *missing)
	assert.Contains(t, missing.Error(), "restore the node's KMS keys")
	assert.Empty(t, used.gens, "no second key is created")

	errUsed := errors.New("test: history unavailable")
	unknown := miss()
	require.ErrorIs(t, ensureObjectStoreKey(context.Background(), unknown, "hot", "k", &fakeKeyHistory{usedErr: errUsed}), errUsed)
	assert.Empty(t, unknown.gens)
}

// A node restored without its KMS keys has a store that was used before, seen
// in the catalog's KV or in the backend's own objects. It refuses the start
// instead of creating a key that opens none of them.
func TestStartCatalogManager_MissingKeyOfAUsedBackendRefusesTheStart(t *testing.T) {
	ctx := context.Background()
	const keyID = "k"
	start := func(t *testing.T, kv catalog.KV, manager *kms.KMSService, dir string) (*Server, error) {
		t.Helper()
		original := newCatalogKV
		newCatalogKV = func(*Server) (catalog.KV, error) { return unclosedKV{kv}, nil }
		t.Cleanup(func() { newCatalogKV = original })
		srv := newPrimaryBackendTestServer(t, "hot", "hot")
		srv.kmsManager = manager
		srv.config.ObjectStorage.Backends["hot"].Type = "local"
		srv.config.ObjectStorage.Backends["hot"].Config = map[string]string{"path": dir}
		srv.config.ObjectStorage.Backends["hot"].SetEncryptionKey(keyID)
		return srv, srv.startCatalogManager()
	}
	kmsServer := newPrimaryBackendTestServer(t, "hot", "hot")
	kmsServer.config.KMS.Enabled = true
	require.NoError(t, kmsServer.startKMS())
	keys := kmsServer.kmsManager
	t.Cleanup(func() { assert.NoError(t, keys.Close()) })

	kv, dir := catalog.NewMemoryKV(), t.TempDir()
	srv, err := start(t, kv, keys, dir)
	require.NoError(t, err, "a new backend gets its key")
	store, err := srv.backendManager.GetBackend("hot")
	require.NoError(t, err)
	require.NoError(t, store.PutWithContext(ctx, "o", strings.NewReader("kept")))
	stopCatalogComponents(t, srv)

	srv, err = start(t, kv, keys, dir)
	require.NoError(t, err, "with its key the used store opens again")
	store, err = srv.backendManager.GetBackend("hot")
	require.NoError(t, err)
	r, err := store.GetWithContext(ctx, "o")
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Equal(t, "kept", string(got))
	stopCatalogComponents(t, srv)

	require.NoError(t, keys.DeleteKey(ctx, keyID))
	for name, restored := range map[string]struct {
		kv  catalog.KV
		dir string
	}{
		"catalog and objects": {kv, dir},
		"objects alone":       {catalog.NewMemoryKV(), dir},
		"catalog alone":       {kv, t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			srv, err := start(t, restored.kv, keys, restored.dir)
			var missing *ObjectStoreKeyMissingError
			require.ErrorAs(t, err, &missing)
			require.NoError(t, srv.stopCatalogManager())
			_, err = keys.GetKey(ctx, keyID)
			assert.Error(t, err, "the refused start created no key")
		})
	}
}

// unclosedKV is a KV that outlives the server that uses it, as the node's
// data does.
type unclosedKV struct{ catalog.KV }

func (unclosedKV) Close() error { return nil }

// A backend that must encrypt refuses the start when it cannot, where one
// without encryption is left out with a warning.
func TestStartCatalogManager_EncryptedBackend(t *testing.T) {
	useMemoryCatalogKV(t)

	t.Run("no KMS refuses the start", func(t *testing.T) {
		srv := newPrimaryBackendTestServer(t, "hot", "hot")
		srv.config.ObjectStorage.Backends["hot"].SetEncryptionKey("k")
		require.ErrorIs(t, srv.startCatalogManager(), errObjectStoreKMSUnavailable)
		assert.Nil(t, srv.backendManager)
		require.NoError(t, srv.stopCatalogManager())
	})

	for _, tt := range []struct {
		name    string
		backend string
		key     string
		refused bool
	}{
		{"encrypted backend opens", "memory", "k", false},
		{"encrypted backend that cannot open refuses the start", "no-such-type", "k", true},
		{"plain backend that cannot open is left out", "no-such-type", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := newPrimaryBackendTestServer(t, "hot", "hot")
			srv.config.KMS.Enabled = true
			require.NoError(t, srv.startKMS())
			t.Cleanup(func() { assert.NoError(t, srv.kmsManager.Close()) })
			srv.config.ObjectStorage.Backends["hot"].Type = tt.backend
			srv.config.ObjectStorage.Backends["hot"].SetEncryptionKey(tt.key)

			err := srv.startCatalogManager()
			if tt.refused {
				require.Error(t, err)
				assert.Nil(t, srv.backendManager)
				require.NoError(t, srv.stopCatalogManager())
				return
			}
			require.NoError(t, err)
			stopCatalogComponents(t, srv)
			if tt.key != "" {
				_, err := srv.kmsManager.GetKey(context.Background(), tt.key)
				assert.NoError(t, err, "the key was created")
			}
		})
	}
}
