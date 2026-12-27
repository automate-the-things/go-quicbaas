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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qbconfig "github.com/jeremyhahn/go-quicbaas/pkg/config"
	qblogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newRealObjectStorageService builds the real ObjectStorageService over a
// real catalog and an in-memory backend.
func newRealObjectStorageService(t *testing.T) service.ObjectStorageService {
	t.Helper()
	log, err := qblogger.New(qblogger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "objstore-grpc"})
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

// A tagged object stored through this server returns its tags on get, list
// and the tenant listing exactly when the request asks for metadata, over the
// real service.
func TestObjectStorageServer_TaggedObjectRoundTripsMetadata(t *testing.T) {
	srv := &objectStorageServer{service: newRealObjectStorageService(t)}
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	tags := map[string]string{"env": "prod"}

	_, err := srv.PutObject(ctx, &pb.PutObjectRequest{Key: "docs:a", Value: []byte("tagged"), ContentType: "text/plain", Tags: tags})
	require.NoError(t, err)

	got, err := srv.GetObject(ctx, &pb.GetObjectRequest{Key: "docs:a", IncludeMetadata: true})
	require.NoError(t, err)
	assert.Equal(t, []byte("tagged"), got.Value)
	assert.Equal(t, tags, got.Tags, "get with metadata")

	list, err := srv.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "docs:", IncludeMetadata: true})
	require.NoError(t, err)
	require.Len(t, list.Objects, 1)
	assert.Equal(t, tags, list.Objects[0].Tags, "list with metadata")
	list, err = srv.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "docs:"})
	require.NoError(t, err)
	require.Len(t, list.Objects, 1)
	assert.Empty(t, list.Objects[0].Tags, "list without metadata")

	byTenant, err := srv.ListByTenant(ctx, &pb.ListByTenantRequest{TenantId: "acme", IncludeMetadata: true})
	require.NoError(t, err)
	require.Len(t, byTenant.Objects, 1)
	assert.Equal(t, tags, byTenant.Objects[0].Tags, "tenant listing with metadata")
	assert.Equal(t, int64(len("tagged")), byTenant.Objects[0].Size)
}

// ListByTenant with include_metadata asks the service for tags and returns
// each object's summary with its key; without it the reply carries keys only.
func TestObjectStorageServer_ListByTenantHonorsIncludeMetadata(t *testing.T) {
	created := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	modified := created.Add(time.Hour)
	var got *service.ListByTenantRequest
	mock := &mockObjectStorageService{
		listByTenantFunc: func(_ context.Context, req *service.ListByTenantRequest) (*service.ListByTenantResponse, error) {
			got = req
			summary := &service.ObjectSummary{
				Key: "docs:a", Size: 42, ContentType: "text/plain", Version: 3, Status: "active",
				CreatedAt: created.UnixNano(), ModifiedAt: modified.UnixNano(),
			}
			if req.IncludeTags {
				summary.Tags = map[string]string{"env": "prod"}
			}
			return &service.ListByTenantResponse{
				Objects: []*service.ObjectSummary{summary}, NextCursor: "next", HasMore: true, TotalCount: 7,
			}, nil
		},
	}
	srv := &objectStorageServer{service: mock}
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	resp, err := srv.ListByTenant(ctx, &pb.ListByTenantRequest{TenantId: "acme", Limit: 5, Cursor: "c1", IncludeMetadata: true})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.IncludeTags, "include_metadata must ask the service for tags")
	assert.Equal(t, []string{"docs:a"}, resp.Keys)
	require.Len(t, resp.Objects, 1)
	obj := resp.Objects[0]
	assert.Equal(t, "docs:a", obj.Key)
	assert.Equal(t, int64(42), obj.Size)
	assert.Equal(t, "text/plain", obj.ContentType)
	assert.Equal(t, uint64(3), obj.Version)
	assert.Equal(t, pb.ObjectStatus_OBJECT_STATUS_ACTIVE, obj.Status)
	assert.Equal(t, map[string]string{"env": "prod"}, obj.Tags)
	assert.Equal(t, created, obj.CreatedAt.AsTime())
	assert.Equal(t, modified, obj.ModifiedAt.AsTime())
	assert.Equal(t, "next", resp.NextCursor)
	assert.True(t, resp.HasMore)
	assert.Equal(t, int64(7), resp.Total)

	resp, err = srv.ListByTenant(ctx, &pb.ListByTenantRequest{TenantId: "acme"})
	require.NoError(t, err)
	assert.False(t, got.IncludeTags)
	assert.Equal(t, []string{"docs:a"}, resp.Keys)
	assert.Empty(t, resp.Objects, "without include_metadata the reply carries keys only")
}
