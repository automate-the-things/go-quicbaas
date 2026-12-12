//go:build mcp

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

package mcp

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qbconfig "github.com/jeremyhahn/go-quicbaas/pkg/config"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	qblogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newIsolationObjectStorageMCP builds the real object-storage service over a
// real in-memory catalog and a memory backend.
func newIsolationObjectStorageMCP(t *testing.T) service.ObjectStorageService {
	t.Helper()

	log, err := qblogger.New(qblogger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "objstore-isolation"})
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

// TestObjectStorageMCP_TenantIsolation drives the MCP object tools over the
// real service with the caller's tenant bound: another tenant's object is not
// found on read and delete, is absent from list, naming another tenant is
// refused, and the owner still reads its object.
func TestObjectStorageMCP_TenantIsolation(t *testing.T) {
	svc := newIsolationObjectStorageMCP(t)
	const key = "docs:b/secret.txt"

	_, err := svc.PutObject(tenantctx.WithTenant(context.Background(), "tenant-b"),
		&service.PutObjectRequest{Key: key, Value: []byte("tenant-b data")})
	require.NoError(t, err)

	m := &MockQuicBaaS{}
	m.objectStorageSvc = svc
	reg := &ToolRegistry{service: m}

	a := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err = reg.executeObjectGet(a, map[string]interface{}{"key": key})
	require.Error(t, err)
	assert.True(t, qberrors.IsNotFound(err), "own-tenant get of tenant-b's key: %v", err)

	_, err = reg.executeObjectGet(a, map[string]interface{}{"key": key, "tenant_id": "tenant-b"})
	require.Error(t, err)
	assert.Equal(t, qberrors.ErrForbidden, qberrors.Code(err), "get naming tenant-b: %v", err)

	res, err := reg.executeObjectList(a, map[string]interface{}{})
	require.NoError(t, err)
	resMap, ok := res.(map[string]interface{})
	require.True(t, ok, "list result type %T", res)
	assert.Empty(t, resMap["objects"], "tenant-a list sees tenant-b's objects")

	_, err = reg.executeObjectListByTenant(a, map[string]interface{}{"tenant_id": "tenant-b"})
	require.Error(t, err)
	assert.Equal(t, qberrors.ErrForbidden, qberrors.Code(err), "list by tenant-b: %v", err)

	_, err = reg.executeObjectDelete(a, map[string]interface{}{"key": key})
	require.Error(t, err)
	assert.True(t, qberrors.IsNotFound(err), "own-tenant delete of tenant-b's key: %v", err)

	b := tenantctx.WithTenant(context.Background(), "tenant-b")
	res, err = reg.executeObjectGet(b, map[string]interface{}{"key": key})
	require.NoError(t, err)
	resMap, ok = res.(map[string]interface{})
	require.True(t, ok, "get result type %T", res)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("tenant-b data")), resMap["value"])
}
