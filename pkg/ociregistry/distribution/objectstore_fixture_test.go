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

package distribution_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// newWireObjectStorage is registry storage over the object-storage
// service: a Pebble catalog under t.TempDir() and one memory backend named
// "primary", as docs/SPEC.md requires of registry blobs and metadata.
func newWireObjectStorage(t *testing.T) *ociregistry.QuicBaaSStorage {
	t.Helper()
	storage, err := ociregistry.NewObjectStorage(newWireObjects(t), nil)
	require.NoError(t, err)
	return storage
}

// newWireObjects returns an object-storage service over one memory backend.
func newWireObjects(t *testing.T) ociregistry.ObjectStore {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "ociregistry-wire"})
	require.NoError(t, err)
	logAdapter := logger.NewAdapter(log)

	catalogStorage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	require.NoError(t, err)
	catalogManager, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: catalogStorage, Logger: logAdapter})
	require.NoError(t, err)

	backendManager, err := catalog.NewBackendManager(catalog.DefaultBackendManagerConfig())
	require.NoError(t, err)
	require.NoError(t, backendManager.RegisterBackend("primary", &catalog.BackendConfig{
		Type: "memory", Enabled: true, Default: true, Tier: catalog.TierHot,
	}))
	resolver := config.NewObjectStoreResolver(&config.ObjectStoreFullConfig{
		Defaults: config.ObjectStoreDefaults{PrimaryBackend: "primary", Compression: "none"},
	}, nil)

	workerManager := catalog.NewWorkerManager(logAdapter)
	objects, err := service.NewObjectStorageService(catalogManager, backendManager, resolver, workerManager, logAdapter)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, workerManager.Close())
		assert.NoError(t, backendManager.Close())
		assert.NoError(t, catalogManager.Close())
	})

	return objects
}
