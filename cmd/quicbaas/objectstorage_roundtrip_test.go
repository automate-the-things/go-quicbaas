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

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qbconfig "github.com/jeremyhahn/go-quicbaas/pkg/config"
	qblogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	objclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

// objectOnlyQuicBaaS serves only the object-storage service; any other
// service call panics through the nil embedded interface.
type objectOnlyQuicBaaS struct {
	service.QuicBaaS
	objects service.ObjectStorageService
}

func (o *objectOnlyQuicBaaS) ObjectStorageService() service.ObjectStorageService { return o.objects }

// newRealCatalogObjectService builds the real ObjectStorageService over an
// in-memory catalog and a memory backend.
func newRealCatalogObjectService(t *testing.T) service.ObjectStorageService {
	t.Helper()
	log, err := qblogger.New(qblogger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "cli-object-roundtrip"})
	require.NoError(t, err)
	logAdapter := qblogger.NewAdapter(log)

	storage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	require.NoError(t, err)
	cat, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: storage, Logger: logAdapter})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cat.Close() })

	bm, err := catalog.NewBackendManager(catalog.DefaultBackendManagerConfig())
	require.NoError(t, err)
	t.Cleanup(func() { _ = bm.Close() })
	require.NoError(t, bm.RegisterBackend("primary", &catalog.BackendConfig{
		Type: "memory", Enabled: true, Default: true, Tier: catalog.TierHot, Region: "us-east-1",
	}))

	resolver := qbconfig.NewObjectStoreResolver(&qbconfig.ObjectStoreFullConfig{
		Defaults: qbconfig.ObjectStoreDefaults{PrimaryBackend: "primary", ValueThreshold: 1024, Compression: "none"},
	}, nil)
	svc, err := service.NewObjectStorageService(cat, bm, resolver, nil, logAdapter)
	require.NoError(t, err)
	return svc
}

// The documented bucket/key spelling round-trips through the CLI verbs
// against the real catalog: put, get, head, list by bucket and a permanent
// delete all reach the same object, and the canonical namespace:path
// spelling names it too.
func TestObjectCLI_BucketKeyRoundTripOnRealCatalog(t *testing.T) {
	restore := saveAndRestoreObjectGlobals(t)
	defer restore()

	tr, err := embedded.New(&objectOnlyQuicBaaS{objects: newRealCatalogObjectService(t)}, embedded.WithDefaultTenant("tenant-a"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	client := objclient.NewClient(tr)

	putCmd, getCmd, listCmd, deleteCmd := newObjectPutCommand(), newObjectGetCommand(), newObjectListCommand(), newObjectDeleteCommand()
	fake := &fakeObjectSDK{}
	useFakeObjectSDK(t, fake)
	objectSDKClientFactory = func() (quicbaas.ObjectStorageClient, func(), error) { return client, func() {}, nil }
	globalTenantID = "tenant-a"
	globalTimeout = 10 * time.Second

	dir := t.TempDir()
	objectFile = filepath.Join(dir, "report.pdf")
	require.NoError(t, os.WriteFile(objectFile, []byte("quarterly numbers"), 0600))
	objectContentType = "application/pdf"
	out := captureStdoutOutput(func() { err = runObjectPutCommand(putCmd, []string{"docs/2026/report.pdf"}) })
	require.NoError(t, err, out)
	assert.Contains(t, out, "docs/2026/report.pdf")
	assert.NotContains(t, out, "docs:2026/report.pdf")
	objectFile = ""

	objectOutputPath = filepath.Join(dir, "got.pdf")
	out = captureStdoutOutput(func() { err = runObjectGetCommand(getCmd, []string{"docs/2026/report.pdf"}) })
	require.NoError(t, err, out)
	got, err := os.ReadFile(objectOutputPath)
	require.NoError(t, err)
	assert.Equal(t, "quarterly numbers", string(got))

	objectOutputPath = filepath.Join(dir, "canonical.pdf")
	out = captureStdoutOutput(func() { err = runObjectGetCommand(getCmd, []string{"docs:2026/report.pdf"}) })
	require.NoError(t, err, out)
	got, err = os.ReadFile(objectOutputPath)
	require.NoError(t, err)
	assert.Equal(t, "quarterly numbers", string(got))
	objectOutputPath = ""

	out = captureStdoutOutput(func() { err = runObjectHeadCommand(nil, []string{"docs/2026/report.pdf"}) })
	require.NoError(t, err, out)
	assert.Contains(t, out, "docs/2026/report.pdf")
	assert.NotContains(t, out, "docs:2026/report.pdf")

	objectPrefix = "2026/"
	out = captureStdoutOutput(func() { err = runObjectListCommand(listCmd, []string{"docs"}) })
	require.NoError(t, err, out)
	assert.Contains(t, out, "docs/2026/report.pdf")
	assert.NotContains(t, out, "docs:2026/report.pdf")
	objectPrefix = ""

	objectDeletePermanent = true
	out = captureStdoutOutput(func() { err = runObjectDeleteCommand(deleteCmd, []string{"docs/2026/report.pdf"}) })
	require.NoError(t, err, out)
	assert.Contains(t, out, "Deletion type: permanent")

	objectOutputPath = filepath.Join(dir, "gone.pdf")
	_ = captureStdoutOutput(func() { err = runObjectGetCommand(getCmd, []string{"docs/2026/report.pdf"}) })
	require.Error(t, err)
	assert.Equal(t, sdkerrors.CodeNotFound, sdkerrors.Code(err))
}
