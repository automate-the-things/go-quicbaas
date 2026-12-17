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

	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// TestXKMSBackend_CreateKey_ConcurrentFileStore creates keys in parallel on
// one software backend over a file key store, wired as the server wires it
// (the same store holds the key material and the backend's ownership and
// exportability records). CreateKey lists the whole store before it writes,
// so one CreateKey's listing must never see another's write half done.
func TestXKMSBackend_CreateKey_ConcurrentFileStore(t *testing.T) {
	ctx := context.Background()

	dbxkms.Reset()
	t.Cleanup(dbxkms.Reset)

	fileStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), "keys"))
	require.NoError(t, err)
	certStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)

	swBackend, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{
		KeyStorage: fileStorage,
	})
	require.NoError(t, err)
	ks, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     swBackend,
		CertStorage: certStorage,
	})
	require.NoError(t, err)
	require.NoError(t, dbxkms.Initialize(&dbxkms.Config{
		DefaultBackend: "software",
		Backends:       map[string]xkmssdk.ServiceBackend{"software": ks},
		Logger:         &mockLogger{},
	}))

	kb := newOwnerTestBackend(t, ctx, fileStorage)

	const workers = 32
	const keysPerWorker = 4

	var (
		start = make(chan struct{})
		wg    sync.WaitGroup
		mu    sync.Mutex
		errs  []error
		ids   []string
	)
	for i := 0; i < workers; i++ {
		for j := 0; j < keysPerWorker; j++ {
			ids = append(ids, fmt.Sprintf("tenant/acme/conc-%d-%d", i, j))
		}
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			for j := 0; j < keysPerWorker; j++ {
				id := fmt.Sprintf("tenant/acme/conc-%d-%d", i, j)
				alg := AlgAES256GCM
				if j%2 == 1 {
					alg = AlgECDSAP256
				}
				if _, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, alg)); err != nil {
					mu.Lock()
					errs = append(errs, fmt.Errorf("create %s: %w", id, err))
					mu.Unlock()
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()

	require.Empty(t, errs)
	for _, id := range ids {
		_, err := kb.GetKeyMetadata(ctx, id)
		require.NoError(t, err, id)
	}
}
