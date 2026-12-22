//go:build unix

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

package objectstorage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qbconfig "github.com/jeremyhahn/go-quicbaas/pkg/config"
	qblogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newIsolationObjectStorageUnix builds the real object-storage service over a
// real in-memory catalog and a memory backend.
func newIsolationObjectStorageUnix(t *testing.T) service.ObjectStorageService {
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

// isoUnix sends one request through the handler with caller's tenant bound.
func isoUnix(t *testing.T, h *Handler, caller string, op byte, req interface{}) *Response {
	t.Helper()
	payload, err := EncodePayload(req)
	require.NoError(t, err)
	return h.HandleRequest(tenantctx.WithTenant(context.Background(), caller), &Request{Opcode: op, Payload: payload})
}

// TestObjectStorageUnix_TenantIsolation drives the Unix-socket object handler
// over the real service with the caller's tenant bound: another tenant's
// object is not found on read and delete, is absent from list, naming another
// tenant is refused, and the owner still reads its object.
func TestObjectStorageUnix_TenantIsolation(t *testing.T) {
	svc := newIsolationObjectStorageUnix(t)
	const key = "docs:b/secret.txt"

	_, err := svc.PutObject(tenantctx.WithTenant(context.Background(), "tenant-b"),
		&service.PutObjectRequest{Key: key, Value: []byte("tenant-b data")})
	require.NoError(t, err)

	h, err := NewHandler(svc, nil, &testLogger{})
	require.NoError(t, err)

	resp := isoUnix(t, h, "tenant-a", OpGetObject, &service.GetObjectRequest{Key: key})
	assert.Equal(t, StatusNotFound, resp.Status, "own-tenant get of tenant-b's key: %s", resp.Payload)

	resp = isoUnix(t, h, "tenant-a", OpGetObject, &service.GetObjectRequest{Key: key, TenantID: "tenant-b"})
	assert.Equal(t, StatusForbidden, resp.Status, "get naming tenant-b: %s", resp.Payload)

	resp = isoUnix(t, h, "tenant-a", OpListObjects, &service.ListObjectsRequest{})
	require.Equal(t, StatusOK, resp.Status, "tenant-a list: %s", resp.Payload)
	var list service.ListObjectsResponse
	require.NoError(t, DecodePayload(resp.Payload, &list))
	assert.Empty(t, list.Objects, "tenant-a list sees tenant-b's objects")

	resp = isoUnix(t, h, "tenant-a", OpListByTenant, &service.ListByTenantRequest{TenantID: "tenant-b"})
	assert.Equal(t, StatusForbidden, resp.Status, "list by tenant-b: %s", resp.Payload)

	resp = isoUnix(t, h, "tenant-a", OpDeleteObject, &service.DeleteObjectRequest{Key: key})
	assert.Equal(t, StatusNotFound, resp.Status, "own-tenant delete of tenant-b's key: %s", resp.Payload)

	resp = isoUnix(t, h, "tenant-b", OpGetObject, &service.GetObjectRequest{Key: key})
	require.Equal(t, StatusOK, resp.Status, "owner get: %s", resp.Payload)
	var got service.GetObjectResponse
	require.NoError(t, DecodePayload(resp.Payload, &got))
	assert.Equal(t, []byte("tenant-b data"), got.Value)
}
