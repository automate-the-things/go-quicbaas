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

package kms

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
	xkmsfilestore "github.com/jeremyhahn/go-quicbaas/sdk/go/xkms/storage/file"
)

// TestXKMSBackend_ConcurrentCreateKeyOnFileStore runs many CreateKey calls at
// once against a software backend over one file key store that also holds
// the ownership records, as a node does. Every creation lists the store while
// the others write key material and records into it, so a listing that a
// concurrent write's temp-file rename can fail makes a creation fail (#3462).
func TestXKMSBackend_ConcurrentCreateKeyOnFileStore(t *testing.T) {
	const creators = 24

	ctx := context.Background()

	dbxkms.Reset()
	t.Cleanup(dbxkms.Reset)

	keyStore, err := xkmsfilestore.New(filepath.Join(t.TempDir(), "keys"))
	require.NoError(t, err)
	certStore, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)

	swBackend, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{
		KeyStorage: keyStore,
	})
	require.NoError(t, err)
	service, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     swBackend,
		CertStorage: certStore,
	})
	require.NoError(t, err)
	require.NoError(t, dbxkms.Initialize(&dbxkms.Config{
		DefaultBackend: "software",
		Backends:       map[string]xkmssdk.ServiceBackend{"software": service},
		Logger:         &mockLogger{},
	}))

	kb, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType:  config.BackendTypeSoftware,
		Logger:       &mockLogger{},
		KeyNameStore: keyStore,
	})
	require.NoError(t, err)

	var wg sync.WaitGroup
	errs := make(chan error, creators)
	for i := 0; i < creators; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			keyID := fmt.Sprintf("concurrent-%d", i)
			if _, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(keyID, AlgAES256GCM)); err != nil {
				errs <- fmt.Errorf("create %s: %w", keyID, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	keys, _, err := kb.ListKeys(ctx, "concurrent-", 0)
	require.NoError(t, err)
	require.Len(t, keys, creators)
}
