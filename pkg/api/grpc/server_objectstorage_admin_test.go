//go:build !integration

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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Mock Object Storage Admin Service
// =============================================================================

type mockObjectStorageAdminService struct {
	createBackendFunc                func(ctx context.Context, req *service.CreateBackendRequest) (*service.CreateBackendResponse, error)
	updateBackendFunc                func(ctx context.Context, req *service.UpdateBackendRequest) (*service.UpdateBackendResponse, error)
	deleteBackendFunc                func(ctx context.Context, req *service.DeleteBackendRequest) (*service.DeleteBackendResponse, error)
	setBackendStatusFunc             func(ctx context.Context, req *service.SetBackendStatusRequest) (*service.SetBackendStatusResponse, error)
	getStorageStatsFunc              func(ctx context.Context, req *service.GetStorageStatsRequest) (*service.GetStorageStatsResponse, error)
	runGarbageCollectionFunc         func(ctx context.Context, req *service.RunGarbageCollectionRequest) (*service.RunGarbageCollectionResponse, error)
	getGarbageCollectionProgressFunc func(ctx context.Context, req *service.GetGarbageCollectionProgressRequest) (*service.GetGarbageCollectionProgressResponse, error)
	repairObjectFunc                 func(ctx context.Context, req *service.RepairObjectRequest) (*service.RepairObjectResponse, error)
	compactBackendFunc               func(ctx context.Context, req *service.CompactBackendRequest) (*service.CompactBackendResponse, error)
}

func (m *mockObjectStorageAdminService) CreateBackend(ctx context.Context, req *service.CreateBackendRequest) (*service.CreateBackendResponse, error) {
	if m.createBackendFunc != nil {
		return m.createBackendFunc(ctx, req)
	}
	return &service.CreateBackendResponse{
		Name:      req.Name,
		CreatedAt: time.Now().UnixNano(),
	}, nil
}

func (m *mockObjectStorageAdminService) UpdateBackend(ctx context.Context, req *service.UpdateBackendRequest) (*service.UpdateBackendResponse, error) {
	if m.updateBackendFunc != nil {
		return m.updateBackendFunc(ctx, req)
	}
	return &service.UpdateBackendResponse{
		Name:      req.Name,
		UpdatedAt: time.Now().UnixNano(),
	}, nil
}

func (m *mockObjectStorageAdminService) DeleteBackend(ctx context.Context, req *service.DeleteBackendRequest) (*service.DeleteBackendResponse, error) {
	if m.deleteBackendFunc != nil {
		return m.deleteBackendFunc(ctx, req)
	}
	return &service.DeleteBackendResponse{
		Name:            req.Name,
		Deleted:         true,
		MigratedObjects: 0,
	}, nil
}

func (m *mockObjectStorageAdminService) SetBackendStatus(ctx context.Context, req *service.SetBackendStatusRequest) (*service.SetBackendStatusResponse, error) {
	if m.setBackendStatusFunc != nil {
		return m.setBackendStatusFunc(ctx, req)
	}
	return &service.SetBackendStatusResponse{
		Name:      req.Name,
		Enabled:   req.Enabled,
		UpdatedAt: time.Now().UnixNano(),
	}, nil
}

func (m *mockObjectStorageAdminService) GetStorageStats(ctx context.Context, req *service.GetStorageStatsRequest) (*service.GetStorageStatsResponse, error) {
	if m.getStorageStatsFunc != nil {
		return m.getStorageStatsFunc(ctx, req)
	}
	return &service.GetStorageStatsResponse{
		TotalBytes:      1000000,
		TotalObjects:    100,
		TotalBackends:   2,
		HealthyBackends: 2,
		CalculatedAt:    time.Now().UnixNano(),
	}, nil
}

func (m *mockObjectStorageAdminService) RunGarbageCollection(ctx context.Context, req *service.RunGarbageCollectionRequest) (*service.RunGarbageCollectionResponse, error) {
	if m.runGarbageCollectionFunc != nil {
		return m.runGarbageCollectionFunc(ctx, req)
	}
	return &service.RunGarbageCollectionResponse{
		OperationID: "gc-operation-123",
		StartedAt:   time.Now().UnixNano(),
	}, nil
}

func (m *mockObjectStorageAdminService) GetGarbageCollectionProgress(ctx context.Context, req *service.GetGarbageCollectionProgressRequest) (*service.GetGarbageCollectionProgressResponse, error) {
	if m.getGarbageCollectionProgressFunc != nil {
		return m.getGarbageCollectionProgressFunc(ctx, req)
	}
	return &service.GetGarbageCollectionProgressResponse{
		OperationID:     req.OperationID,
		Status:          service.GCStatusRunning,
		ObjectsScanned:  50,
		ObjectsDeleted:  5,
		BytesReclaimed:  50000,
		PercentComplete: 50.0,
	}, nil
}

func (m *mockObjectStorageAdminService) RepairObject(ctx context.Context, req *service.RepairObjectRequest) (*service.RepairObjectResponse, error) {
	if m.repairObjectFunc != nil {
		return m.repairObjectFunc(ctx, req)
	}
	return &service.RepairObjectResponse{
		Key:               req.Key,
		Success:           true,
		RepairedLocations: []string{"replica1", "replica2"},
	}, nil
}

func (m *mockObjectStorageAdminService) CompactBackend(ctx context.Context, req *service.CompactBackendRequest) (*service.CompactBackendResponse, error) {
	if m.compactBackendFunc != nil {
		return m.compactBackendFunc(ctx, req)
	}
	return &service.CompactBackendResponse{
		Name:        req.Name,
		OperationID: "compact-operation-123",
		StartedAt:   time.Now().UnixNano(),
	}, nil
}

// =============================================================================
// Test Helper Functions
// =============================================================================

func newTestObjectStorageAdminServer(svc service.ObjectStorageAdminService) *objectStorageAdminServer {
	return &objectStorageAdminServer{service: svc}
}

// retiredMinIOBackendType is the number MinIO had in the BackendType enum. An
// older client still sends it.
const retiredMinIOBackendType = pb.BackendType(5)

// =============================================================================
// NewObjectStorageAdminServer Tests
// =============================================================================

func TestNewObjectStorageAdminServer_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := NewObjectStorageAdminServer(mockSvc)
	assert.NotNil(t, server)
}

// TestObjectStorageAdmin_gRPC_Guards covers every verb's request guards: a nil
// request, a missing required field, and a server built without a service.
func TestObjectStorageAdmin_gRPC_Guards(t *testing.T) {
	ctx := context.Background()
	available := newTestObjectStorageAdminServer(&mockObjectStorageAdminService{})
	unavailable := NewObjectStorageAdminServer(nil)

	tests := []struct {
		name string
		call func() error
		want codes.Code
	}{
		{"CreateBackend/NilRequest", func() error {
			_, err := available.CreateBackend(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"CreateBackend/EmptyName", func() error {
			_, err := available.CreateBackend(ctx, &pb.CreateBackendRequest{
				Type: pb.BackendType_BACKEND_TYPE_LOCAL,
				Tier: pb.StorageTier_STORAGE_TIER_HOT,
			})
			return err
		}, codes.InvalidArgument},
		{"CreateBackend/ServiceUnavailable", func() error {
			_, err := unavailable.CreateBackend(ctx, &pb.CreateBackendRequest{Name: "test-backend"})
			return err
		}, codes.Unavailable},
		{"UpdateBackend/NilRequest", func() error {
			_, err := available.UpdateBackend(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"UpdateBackend/EmptyName", func() error {
			_, err := available.UpdateBackend(ctx, &pb.UpdateBackendRequest{Config: map[string]string{"key": "value"}})
			return err
		}, codes.InvalidArgument},
		{"UpdateBackend/ServiceUnavailable", func() error {
			_, err := unavailable.UpdateBackend(ctx, &pb.UpdateBackendRequest{Name: "test-backend"})
			return err
		}, codes.Unavailable},
		{"DeleteBackend/NilRequest", func() error {
			_, err := available.DeleteBackend(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"DeleteBackend/EmptyName", func() error {
			_, err := available.DeleteBackend(ctx, &pb.DeleteBackendRequest{Force: true})
			return err
		}, codes.InvalidArgument},
		{"DeleteBackend/ServiceUnavailable", func() error {
			_, err := unavailable.DeleteBackend(ctx, &pb.DeleteBackendRequest{Name: "test-backend"})
			return err
		}, codes.Unavailable},
		{"SetBackendStatus/NilRequest", func() error {
			_, err := available.SetBackendStatus(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"SetBackendStatus/EmptyName", func() error {
			_, err := available.SetBackendStatus(ctx, &pb.SetBackendStatusRequest{Enabled: true})
			return err
		}, codes.InvalidArgument},
		{"SetBackendStatus/ServiceUnavailable", func() error {
			_, err := unavailable.SetBackendStatus(ctx, &pb.SetBackendStatusRequest{Name: "test-backend"})
			return err
		}, codes.Unavailable},
		{"GetStorageStats/NilRequest", func() error {
			_, err := available.GetStorageStats(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"GetStorageStats/ServiceUnavailable", func() error {
			_, err := unavailable.GetStorageStats(ctx, &pb.GetStorageStatsRequest{})
			return err
		}, codes.Unavailable},
		{"RunGarbageCollection/NilRequest", func() error {
			_, err := available.RunGarbageCollection(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"RunGarbageCollection/ServiceUnavailable", func() error {
			_, err := unavailable.RunGarbageCollection(ctx, &pb.RunGarbageCollectionRequest{})
			return err
		}, codes.Unavailable},
		{"GetGarbageCollectionProgress/NilRequest", func() error {
			_, err := available.GetGarbageCollectionProgress(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"GetGarbageCollectionProgress/EmptyOperationID", func() error {
			_, err := available.GetGarbageCollectionProgress(ctx, &pb.GetGarbageCollectionProgressRequest{})
			return err
		}, codes.InvalidArgument},
		{"GetGarbageCollectionProgress/ServiceUnavailable", func() error {
			_, err := unavailable.GetGarbageCollectionProgress(ctx, &pb.GetGarbageCollectionProgressRequest{OperationId: "gc-operation-123"})
			return err
		}, codes.Unavailable},
		{"RepairObject/NilRequest", func() error {
			_, err := available.RepairObject(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"RepairObject/EmptyKey", func() error {
			_, err := available.RepairObject(ctx, &pb.RepairObjectRequest{})
			return err
		}, codes.InvalidArgument},
		{"RepairObject/ServiceUnavailable", func() error {
			_, err := unavailable.RepairObject(ctx, &pb.RepairObjectRequest{Key: "test-key"})
			return err
		}, codes.Unavailable},
		{"CompactBackend/NilRequest", func() error {
			_, err := available.CompactBackend(ctx, nil)
			return err
		}, codes.InvalidArgument},
		{"CompactBackend/EmptyName", func() error {
			_, err := available.CompactBackend(ctx, &pb.CompactBackendRequest{})
			return err
		}, codes.InvalidArgument},
		{"CompactBackend/ServiceUnavailable", func() error {
			_, err := unavailable.CompactBackend(ctx, &pb.CompactBackendRequest{Name: "test-backend"})
			return err
		}, codes.Unavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			require.Error(t, err)
			assert.Equal(t, tt.want, status.Code(err))
		})
	}
}

// =============================================================================
// CreateBackend Tests
// =============================================================================

func TestCreateBackend_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.CreateBackendRequest{
		Name:    "test-backend",
		Type:    pb.BackendType_BACKEND_TYPE_LOCAL,
		Tier:    pb.StorageTier_STORAGE_TIER_HOT,
		Config:  map[string]string{"path": "/data"},
		Enabled: true,
	}

	resp, err := server.CreateBackend(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "test-backend", resp.Name)
	assert.NotNil(t, resp.CreatedAt)
}

func TestCreateBackend_gRPC_ServiceError(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		createBackendFunc: func(ctx context.Context, req *service.CreateBackendRequest) (*service.CreateBackendResponse, error) {
			return nil, &dberrors.QBError{
				Code: dberrors.ErrAlreadyExists,
				Op:   "test",
				Err:  nil,
			}
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.CreateBackendRequest{
		Name: "test-backend",
		Type: pb.BackendType_BACKEND_TYPE_LOCAL,
		Tier: pb.StorageTier_STORAGE_TIER_HOT,
	}

	resp, err := server.CreateBackend(context.Background(), req)
	assert.Nil(t, resp)
	assert.Error(t, err)
}

// TestCreateBackend_gRPC_RetiredMinIOType checks that the number MinIO had is
// refused, not taken for another backend type, and that the enum keeps the
// number and the name reserved so neither is given to a new type.
func TestCreateBackend_gRPC_RetiredMinIOType(t *testing.T) {
	server := newTestObjectStorageAdminServer(&mockObjectStorageAdminService{
		createBackendFunc: func(_ context.Context, req *service.CreateBackendRequest) (*service.CreateBackendResponse, error) {
			if err := req.Validate(); err != nil {
				return nil, err
			}
			return &service.CreateBackendResponse{Name: req.Name}, nil
		},
	})

	resp, err := server.CreateBackend(context.Background(), &pb.CreateBackendRequest{
		Name: "test-backend",
		Type: retiredMinIOBackendType,
		Tier: pb.StorageTier_STORAGE_TIER_HOT,
	})
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Contains(t, err.Error(), "backend type")

	enum := pb.BackendType_BACKEND_TYPE_UNSPECIFIED.Descriptor()
	assert.True(t, enum.ReservedRanges().Has(retiredMinIOBackendType.Number()), "number 5 is not reserved")
	assert.True(t, enum.ReservedNames().Has("BACKEND_TYPE_MINIO"), "the name is not reserved")
}

// =============================================================================
// UpdateBackend Tests
// =============================================================================

func TestUpdateBackend_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.UpdateBackendRequest{
		Name:   "test-backend",
		Config: map[string]string{"new-setting": "value"},
		Tier:   pb.StorageTier_STORAGE_TIER_WARM,
	}

	resp, err := server.UpdateBackend(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "test-backend", resp.Name)
	assert.NotNil(t, resp.UpdatedAt)
}

func TestUpdateBackend_gRPC_NotFound(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		updateBackendFunc: func(ctx context.Context, req *service.UpdateBackendRequest) (*service.UpdateBackendResponse, error) {
			return nil, &dberrors.QBError{
				Code: dberrors.ErrNotFound,
				Op:   "test",
				Err:  nil,
			}
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.UpdateBackendRequest{
		Name:   "nonexistent",
		Config: map[string]string{"key": "value"},
	}

	resp, err := server.UpdateBackend(context.Background(), req)
	assert.Nil(t, resp)
	assert.Error(t, err)
}

// =============================================================================
// DeleteBackend Tests
// =============================================================================

func TestDeleteBackend_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.DeleteBackendRequest{
		Name:  "test-backend",
		Force: true,
	}

	resp, err := server.DeleteBackend(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "test-backend", resp.Name)
	assert.True(t, resp.Deleted)
}

func TestDeleteBackend_gRPC_WithMigration(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		deleteBackendFunc: func(ctx context.Context, req *service.DeleteBackendRequest) (*service.DeleteBackendResponse, error) {
			return &service.DeleteBackendResponse{
				Name:            req.Name,
				Deleted:         true,
				MigratedObjects: 50,
			}, nil
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.DeleteBackendRequest{
		Name:      "test-backend",
		MigrateTo: "target-backend",
	}

	resp, err := server.DeleteBackend(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, int64(50), resp.MigratedObjects)
}

// =============================================================================
// SetBackendStatus Tests
// =============================================================================

func TestSetBackendStatus_gRPC_Success(t *testing.T) {
	for name, enabled := range map[string]bool{"Enable": true, "Disable": false} {
		t.Run(name, func(t *testing.T) {
			server := newTestObjectStorageAdminServer(&mockObjectStorageAdminService{})

			req := &pb.SetBackendStatusRequest{
				Name:    "test-backend",
				Enabled: enabled,
			}

			resp, err := server.SetBackendStatus(context.Background(), req)
			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, "test-backend", resp.Name)
			assert.Equal(t, enabled, resp.Enabled)
			assert.NotNil(t, resp.UpdatedAt)
		})
	}
}

// =============================================================================
// GetStorageStats Tests
// =============================================================================

func TestGetStorageStats_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.GetStorageStatsRequest{
		IncludeBackends: true,
		IncludeTenants:  true,
	}

	resp, err := server.GetStorageStats(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, int64(1000000), resp.TotalBytes)
	assert.Equal(t, int64(100), resp.TotalObjects)
	assert.Equal(t, int32(2), resp.TotalBackends)
	assert.Equal(t, int32(2), resp.HealthyBackends)
}

func TestGetStorageStats_gRPC_WithBackendStats(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		getStorageStatsFunc: func(ctx context.Context, req *service.GetStorageStatsRequest) (*service.GetStorageStatsResponse, error) {
			return &service.GetStorageStatsResponse{
				TotalBytes:      1000000,
				TotalObjects:    100,
				TotalBackends:   2,
				HealthyBackends: 2,
				BackendStats: []*service.BackendInfo{
					{Name: "backend1", Type: "local", Enabled: true, ObjectCount: 50},
					{Name: "backend2", Type: "s3", Enabled: true, ObjectCount: 50},
				},
				CalculatedAt: time.Now().UnixNano(),
			}, nil
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.GetStorageStatsRequest{
		IncludeBackends: true,
	}

	resp, err := server.GetStorageStats(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Len(t, resp.BackendStats, 2)
}

// =============================================================================
// RunGarbageCollection Tests
// =============================================================================

func TestRunGarbageCollection_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.RunGarbageCollectionRequest{
		Backends:   []string{"backend1", "backend2"},
		DryRun:     false,
		Aggressive: true,
	}

	resp, err := server.RunGarbageCollection(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.NotEmpty(t, resp.OperationId)
	assert.NotNil(t, resp.StartedAt)
}

// =============================================================================
// GetGarbageCollectionProgress Tests
// =============================================================================

func TestGetGarbageCollectionProgress_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.GetGarbageCollectionProgressRequest{
		OperationId: "gc-operation-123",
	}

	resp, err := server.GetGarbageCollectionProgress(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "gc-operation-123", resp.OperationId)
	assert.Equal(t, "running", resp.Status)
	assert.Equal(t, int64(50), resp.ObjectsScanned)
}

func TestGetGarbageCollectionProgress_gRPC_Completed(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		getGarbageCollectionProgressFunc: func(ctx context.Context, req *service.GetGarbageCollectionProgressRequest) (*service.GetGarbageCollectionProgressResponse, error) {
			return &service.GetGarbageCollectionProgressResponse{
				OperationID:     req.OperationID,
				Status:          service.GCStatusCompleted,
				ObjectsScanned:  100,
				ObjectsDeleted:  10,
				BytesReclaimed:  100000,
				PercentComplete: 100.0,
				CompletedAt:     time.Now().UnixNano(),
			}, nil
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.GetGarbageCollectionProgressRequest{
		OperationId: "gc-operation-123",
	}

	resp, err := server.GetGarbageCollectionProgress(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "completed", resp.Status)
	assert.NotNil(t, resp.CompletedAt)
}

func TestGetGarbageCollectionProgress_gRPC_NotFound(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		getGarbageCollectionProgressFunc: func(ctx context.Context, req *service.GetGarbageCollectionProgressRequest) (*service.GetGarbageCollectionProgressResponse, error) {
			return nil, &dberrors.QBError{
				Code: dberrors.ErrNotFound,
				Op:   "test",
				Err:  nil,
			}
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.GetGarbageCollectionProgressRequest{
		OperationId: "nonexistent",
	}

	resp, err := server.GetGarbageCollectionProgress(context.Background(), req)
	assert.Nil(t, resp)
	assert.Error(t, err)
}

// =============================================================================
// RepairObject Tests
// =============================================================================

func TestRepairObject_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.RepairObjectRequest{
		Key:            "test-key",
		SourceLocation: "primary",
		TimeoutMs:      5000,
	}

	resp, err := server.RepairObject(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "test-key", resp.Key)
	assert.True(t, resp.Success)
	assert.NotEmpty(t, resp.RepairedLocations)
}

func TestRepairObject_gRPC_ObjectNotFound(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		repairObjectFunc: func(ctx context.Context, req *service.RepairObjectRequest) (*service.RepairObjectResponse, error) {
			return nil, &dberrors.QBError{
				Code: dberrors.ErrNotFound,
				Op:   "test",
				Err:  nil,
			}
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.RepairObjectRequest{
		Key: "nonexistent-key",
	}

	resp, err := server.RepairObject(context.Background(), req)
	assert.Nil(t, resp)
	assert.Error(t, err)
}

// A repair is an object call of the admin service: it reads the tenant named
// in the metadata too, and a refused one does not reach the service.
func TestObjectStorageAdminGRPC_RepairReadsTheNamedTenant(t *testing.T) {
	var tenants []string
	server := NewObjectStorageAdminServer(&mockObjectStorageAdminService{
		repairObjectFunc: func(ctx context.Context, req *service.RepairObjectRequest) (*service.RepairObjectResponse, error) {
			tenant, err := tenantctx.FromContext(ctx, "test.RepairObject")
			if err != nil {
				return nil, err
			}
			tenants = append(tenants, tenant)
			return &service.RepairObjectResponse{Key: req.Key, Success: true}, nil
		},
	})
	call := func(named string) error {
		ctx := metadata.NewIncomingContext(tenantctx.WithTenant(context.Background(), "acme"),
			metadata.Pairs(namedTenantMetadataKey, named))
		_, err := server.RepairObject(ctx, &pb.RepairObjectRequest{Key: "docs:a"})
		return err
	}
	assert.Equal(t, codes.PermissionDenied, status.Code(call("globex")))
	assert.Empty(t, tenants)
	require.NoError(t, call("acme"))
	assert.Equal(t, []string{"acme"}, tenants)
}

// =============================================================================
// CompactBackend Tests
// =============================================================================

func TestCompactBackend_gRPC_Success(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.CompactBackendRequest{
		Name:       "test-backend",
		Aggressive: false,
	}

	resp, err := server.CompactBackend(context.Background(), req)
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, "test-backend", resp.Name)
	assert.NotEmpty(t, resp.OperationId)
	assert.NotNil(t, resp.StartedAt)
}

func TestCompactBackend_gRPC_BackendNotFound(t *testing.T) {
	mockSvc := &mockObjectStorageAdminService{
		compactBackendFunc: func(ctx context.Context, req *service.CompactBackendRequest) (*service.CompactBackendResponse, error) {
			return nil, &dberrors.QBError{
				Code: dberrors.ErrNotFound,
				Op:   "test",
				Err:  nil,
			}
		},
	}
	server := newTestObjectStorageAdminServer(mockSvc)

	req := &pb.CompactBackendRequest{
		Name: "nonexistent",
	}

	resp, err := server.CompactBackend(context.Background(), req)
	assert.Nil(t, resp)
	assert.Error(t, err)
}

// =============================================================================
// Proto Conversion Tests
// =============================================================================

func TestProtoBackendTypeToService(t *testing.T) {
	tests := []struct {
		input    pb.BackendType
		expected service.BackendType
	}{
		{pb.BackendType_BACKEND_TYPE_LOCAL, service.BackendTypeLocal},
		{pb.BackendType_BACKEND_TYPE_S3, service.BackendTypeS3},
		{pb.BackendType_BACKEND_TYPE_GCS, service.BackendTypeGCS},
		{pb.BackendType_BACKEND_TYPE_AZURE, service.BackendTypeAzure},
		{retiredMinIOBackendType, service.BackendTypeUnspecified},
		{pb.BackendType_BACKEND_TYPE_PEBBLE, service.BackendTypeLocal},
		{pb.BackendType_BACKEND_TYPE_RAFT, service.BackendTypeLocal},
		{pb.BackendType_BACKEND_TYPE_UNSPECIFIED, service.BackendTypeUnspecified},
	}

	for _, tt := range tests {
		t.Run(tt.input.String(), func(t *testing.T) {
			result := protoBackendTypeToService(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestProtoStorageTierToService(t *testing.T) {
	tests := []struct {
		input    pb.StorageTier
		expected service.StorageTier
	}{
		{pb.StorageTier_STORAGE_TIER_HOT, service.StorageTierHot},
		{pb.StorageTier_STORAGE_TIER_WARM, service.StorageTierWarm},
		{pb.StorageTier_STORAGE_TIER_COLD, service.StorageTierCold},
		{pb.StorageTier_STORAGE_TIER_ARCHIVE, service.StorageTierCold},
		{pb.StorageTier_STORAGE_TIER_UNSPECIFIED, service.StorageTierUnspecified},
	}

	for _, tt := range tests {
		t.Run(tt.input.String(), func(t *testing.T) {
			result := protoStorageTierToService(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestServiceBackendInfoToProto(t *testing.T) {
	// Test with nil input
	result := serviceBackendInfoToProto(nil)
	assert.Nil(t, result)

	// Test with valid input
	info := &service.BackendInfo{
		Name:        "test-backend",
		Type:        "local",
		Enabled:     true,
		Tier:        "hot",
		Region:      "us-west-2",
		ObjectCount: 100,
		TotalSize:   10000,
		Health: &service.BackendHealthInfo{
			Healthy:   true,
			Latency:   10,
			LastCheck: time.Now().UnixNano(),
		},
	}

	result = serviceBackendInfoToProto(info)
	assert.NotNil(t, result)
	assert.Equal(t, "test-backend", result.Name)
	assert.True(t, result.Enabled)
	assert.True(t, result.Healthy)
	assert.Equal(t, "us-west-2", result.Region)
	assert.Equal(t, int64(100), result.ObjectCount)
}

func TestServiceTenantStatsToProto(t *testing.T) {
	// Test with nil input
	result := serviceTenantStatsToProto(nil)
	assert.Nil(t, result)

	// Test with valid input
	stats := &service.TenantStorageStats{
		TenantID:     "tenant1",
		TotalBytes:   100000,
		ObjectCount:  100,
		HotBytes:     50000,
		WarmBytes:    30000,
		ColdBytes:    15000,
		ArchiveBytes: 5000,
	}

	result = serviceTenantStatsToProto(stats)
	assert.NotNil(t, result)
	assert.Equal(t, "tenant1", result.TenantId)
	assert.Equal(t, int64(100000), result.TotalBytes)
	assert.Equal(t, int64(100), result.ObjectCount)
	assert.Equal(t, int64(50000), result.HotBytes)
}
