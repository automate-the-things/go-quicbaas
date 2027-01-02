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

// Package secrets provides secret storage and retrieval functionality for QuicBaaS.
package secrets

import (
	"context"
	"encoding/base64"
	stderrors "errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const atRestCanary = "plaintext-canary-7f3a"

// assertSealRequired checks err is the precondition refusal that names the seal settings.
func assertSealRequired(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, ErrAtRestEncryptionRequired)
	var qb *errors.QBError
	require.True(t, stderrors.As(err, &qb))
	assert.Equal(t, errors.ErrPreconditionFailed, qb.Code)
	assert.Contains(t, err.Error(), "seal.enabled")
}

func TestManager_WithoutSealRefusesEveryWrite(t *testing.T) {
	store := newTestMockKVStore()
	m, err := NewManager(&ManagerOptions{Backend: NewKVBackend(store)})
	require.NoError(t, err)

	ctx := context.Background()
	data := func() map[string][]byte {
		return map[string][]byte{"password": []byte(atRestCanary)}
	}
	spec := &SecretSpec{Length: 32, Encoding: EncodingHex}

	writes := []struct {
		name string
		call func() error
	}{
		{"Store", func() error { return m.Store(ctx, "app/db", data(), nil) }},
		{"StoreWithOptions", func() error {
			return m.StoreWithOptions(ctx, "app/db", data(), nil, &interfaces.StoreOptions{})
		}},
		{"StoreVersion", func() error {
			_, err := m.StoreVersion(ctx, "app/db", data(), nil)
			return err
		}},
		{"StoreVersionWithOptions", func() error {
			_, err := m.StoreVersionWithOptions(ctx, "app/db", data(), nil, &interfaces.StoreOptions{})
			return err
		}},
		{"Rollback", func() error { return m.Rollback(ctx, "app/db", 1) }},
		{"EnsureSecret", func() error {
			_, _, err := m.EnsureSecret(ctx, "app/db", spec)
			return err
		}},
		{"EnsureSecretVersion", func() error {
			_, _, _, err := m.EnsureSecretVersion(ctx, "app/db", spec)
			return err
		}},
		{"StoreVersionIfCurrent", func() error {
			_, err := m.StoreVersionIfCurrent(ctx, "app/db", ReadVersion{Version: 1}, data(), nil)
			return err
		}},
		{"StoreVersionIfAbsent", func() error {
			_, err := m.StoreVersionIfAbsent(ctx, "app/db", data(), nil)
			return err
		}},
	}
	for _, w := range writes {
		t.Run(w.name, func(t *testing.T) {
			assertSealRequired(t, w.call())
		})
	}

	encoded := base64.StdEncoding.EncodeToString([]byte(atRestCanary))
	store.mu.RLock()
	defer store.mu.RUnlock()
	assert.Empty(t, store.data)
	for key, value := range store.data {
		assert.False(t, strings.Contains(string(value), atRestCanary), "plaintext stored at %s", key)
		assert.False(t, strings.Contains(string(value), encoded), "base64 plaintext stored at %s", key)
	}
}

func TestManager_WithoutSealRefusesReadsOfAStoredSecret(t *testing.T) {
	ctx := context.Background()
	backend := NewKVBackend(newInMemKV())

	sealed, err := NewManager(&ManagerOptions{Backend: backend, AtRestEncrypted: true})
	require.NoError(t, err)
	require.NoError(t, sealed.Store(ctx, "app/db", map[string][]byte{"password": []byte("v1")}, nil))
	require.NoError(t, sealed.Store(ctx, "app/db", map[string][]byte{"password": []byte("v2")}, nil))

	open, err := NewManager(&ManagerOptions{Backend: backend})
	require.NoError(t, err)

	t.Run("Get", func(t *testing.T) {
		_, _, err := open.Get(ctx, "app/db")
		assertSealRequired(t, err)
	})
	t.Run("GetVersion", func(t *testing.T) {
		_, _, err := open.GetVersion(ctx, "app/db", 1)
		assertSealRequired(t, err)
	})
	t.Run("UseSecret", func(t *testing.T) {
		err := open.UseSecret(ctx, "app/db", "password", func([]byte) error {
			t.Fatal("callback ran")
			return nil
		})
		assertSealRequired(t, err)
	})
	t.Run("List", func(t *testing.T) {
		_, err := open.List(ctx, "app/")
		assertSealRequired(t, err)
	})
	t.Run("EnsureSecret", func(t *testing.T) {
		_, _, err := open.EnsureSecret(ctx, "app/db", &SecretSpec{Length: 32, Encoding: EncodingHex})
		assertSealRequired(t, err)
	})
	t.Run("Rollback", func(t *testing.T) {
		assertSealRequired(t, open.Rollback(ctx, "app/db", 1))
	})
	t.Run("ListVersions", func(t *testing.T) {
		versions, err := open.ListVersions(ctx, "app/db")
		require.NoError(t, err)
		assert.Len(t, versions, 2)
	})
	t.Run("Delete", func(t *testing.T) {
		require.NoError(t, open.Delete(ctx, "app/db"))
	})
	t.Run("Destroy", func(t *testing.T) {
		require.NoError(t, open.Destroy(ctx, "app/db"))
	})
}

func TestManager_WithSealStores(t *testing.T) {
	ctx := context.Background()
	m, err := NewManager(&ManagerOptions{Backend: NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)

	require.NoError(t, m.Store(ctx, "app/db", map[string][]byte{"password": []byte("v")}, nil))
	data, _, err := m.Get(ctx, "app/db")
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), data["password"])
}
