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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qbconfig "github.com/jeremyhahn/go-quicbaas/pkg/config"
	qblogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newIsolationObjectStorageGRPC builds the real ObjectStorageService over a
// real catalog and an in-memory backend.
func newIsolationObjectStorageGRPC(t *testing.T) service.ObjectStorageService {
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
		Type:    "memory",
		Enabled: true,
		Default: true,
		Tier:    catalog.TierHot,
		Region:  "us-east-1",
	}))

	resolver := qbconfig.NewObjectStoreResolver(&qbconfig.ObjectStoreFullConfig{
		Defaults: qbconfig.ObjectStoreDefaults{PrimaryBackend: "primary", ValueThreshold: 1024, Compression: "none"},
	}, nil)

	svc, err := service.NewObjectStorageService(cat, bm, resolver, nil, logAdapter)
	require.NoError(t, err)
	return svc
}

func TestObjectStorageGRPC_TenantIsolation(t *testing.T) {
	svc := newIsolationObjectStorageGRPC(t)
	const key = "docs:b/secret.txt"

	_, err := svc.PutObject(tenantctx.WithTenant(context.Background(), "tenant-b"), &service.PutObjectRequest{
		Key:   key,
		Value: []byte("tenant-b data"),
	})
	require.NoError(t, err)

	srv := NewObjectStorageServer(svc)
	a := tenantctx.WithTenant(context.Background(), "tenant-a")

	// tenant-a reading tenant-b's key resolves into tenant-a's own namespace.
	_, err = srv.GetObject(a, &pb.GetObjectRequest{Key: key})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// Naming tenant-b explicitly is refused.
	_, err = srv.GetObject(a, &pb.GetObjectRequest{Key: key, TenantId: "tenant-b"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)

	// tenant-a's list sees none of tenant-b's keys.
	list, err := srv.ListObjects(a, &pb.ListObjectsRequest{})
	require.NoError(t, err)
	assert.Empty(t, list.Objects)

	// Listing by tenant-b is refused.
	_, err = srv.ListByTenant(a, &pb.ListByTenantRequest{TenantId: "tenant-b"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)

	// tenant-a deleting tenant-b's key finds nothing.
	_, err = srv.DeleteObject(a, &pb.DeleteObjectRequest{Permanent: true, Key: key})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// The owner's object survives.
	got, err := srv.GetObject(tenantctx.WithTenant(context.Background(), "tenant-b"), &pb.GetObjectRequest{Key: key})
	require.NoError(t, err)
	assert.Equal(t, "tenant-b data", string(got.Value))
}

// A delete with permanent=false asks for a soft delete, which the service does
// not keep: the server refuses it before anything is removed, and the object
// still reads back afterward.
func TestObjectStorageGRPC_SoftDeleteRefusedBeforeMutation(t *testing.T) {
	svc := newIsolationObjectStorageGRPC(t)
	const key = "docs:keep.txt"
	owner := tenantctx.WithTenant(context.Background(), "tenant-b")
	_, err := svc.PutObject(owner, &service.PutObjectRequest{Key: key, Value: []byte("kept")})
	require.NoError(t, err)

	srv := NewObjectStorageServer(svc)
	_, err = srv.DeleteObject(owner, &pb.DeleteObjectRequest{Key: key})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)

	got, err := srv.GetObject(owner, &pb.GetObjectRequest{Key: key})
	require.NoError(t, err, "the refused soft delete removed nothing")
	assert.Equal(t, "kept", string(got.Value))

	_, err = srv.DeleteObject(owner, &pb.DeleteObjectRequest{Key: key, Permanent: true})
	require.NoError(t, err)
	_, err = srv.GetObject(owner, &pb.GetObjectRequest{Key: key})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}
