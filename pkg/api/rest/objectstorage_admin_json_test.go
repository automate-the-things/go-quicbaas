//go:build rest && !integration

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

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Every field of each reply is set, so that each key is present even where
// the tag has omitempty.

var (
	jsonNamesBackendHealthKeys = []string{"healthy", "latency", "last_check", "error"}
	jsonNamesBackendInfoKeys   = []string{
		"name", "type", "enabled", "default", "tier", "region",
		"object_count", "total_size", "health",
	}
	jsonNamesTenantStatsKeys = []string{
		"tenant_id", "total_bytes", "object_count", "hot_bytes",
		"warm_bytes", "cold_bytes", "archive_bytes",
	}
)

func jsonNamesBackendInfo() *service.BackendInfo {
	return &service.BackendInfo{
		Name:        "b1",
		Type:        "local",
		Enabled:     true,
		Default:     true,
		Tier:        "hot",
		Region:      "r1",
		ObjectCount: 3,
		TotalSize:   4096,
		Health: &service.BackendHealthInfo{
			Healthy:   false,
			Latency:   7,
			LastCheck: 1700000000,
			Error:     "slow",
		},
	}
}

// jsonNamesBackendInfoWithoutHealth is a backend of a list without health.
func jsonNamesBackendInfoWithoutHealth() *service.BackendInfo {
	info := jsonNamesBackendInfo()
	info.Health = nil
	return info
}

// jsonNamesHealthyBackendInfo is a healthy backend, which has no error.
func jsonNamesHealthyBackendInfo() *service.BackendInfo {
	info := jsonNamesBackendInfo()
	info.Health.Healthy = true
	info.Health.Error = ""
	return info
}

// jsonNamesWithout returns keys without the key drop.
func jsonNamesWithout(keys []string, drop string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k != drop {
			out = append(out, k)
		}
	}
	return out
}

// requireExactJSONKeys fails unless m has exactly the keys want.
func requireExactJSONKeys(t *testing.T, m map[string]any, want []string) {
	t.Helper()
	got := make([]string, 0, len(m))
	for k := range m {
		got = append(got, k)
	}
	sort.Strings(got)
	w := append([]string(nil), want...)
	sort.Strings(w)
	require.Equal(t, w, got)
}

// requireJSONObject returns m[key] as an object.
func requireJSONObject(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	obj, ok := m[key].(map[string]any)
	require.Truef(t, ok, "%q is not an object: %v", key, m[key])
	return obj
}

// requireFirstJSONObject returns m[key][0] as an object.
func requireFirstJSONObject(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	arr, ok := m[key].([]any)
	require.Truef(t, ok, "%q is not an array: %v", key, m[key])
	require.NotEmpty(t, arr)
	obj, ok := arr[0].(map[string]any)
	require.Truef(t, ok, "%q[0] is not an object: %v", key, arr[0])
	return obj
}

type jsonNamesCase struct {
	name     string
	method   string
	pattern  string
	target   string
	body     string
	handler  func(s *Server) http.HandlerFunc
	status   int
	keys     []string
	checkSub func(t *testing.T, m map[string]any)
}

func runJSONNamesCase(t *testing.T, s *Server, tc jsonNamesCase) {
	t.Helper()
	r := chi.NewRouter()
	r.Method(tc.method, tc.pattern, tc.handler(s))

	var body io.Reader
	if tc.body != "" {
		body = bytes.NewReader([]byte(tc.body))
	}
	req := httptest.NewRequest(tc.method, tc.target, body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, tc.status, w.Code, w.Body.String())
	var m map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m), w.Body.String())
	requireExactJSONKeys(t, m, tc.keys)
	if tc.checkSub != nil {
		tc.checkSub(t, m)
	}
}

func TestObjectStorageAdminRepliesUseSnakeCaseJSONNames(t *testing.T) {
	mock := &mockObjectStorageAdminService{
		createBackendFunc: func(_ context.Context, _ *service.CreateBackendRequest) (*service.CreateBackendResponse, error) {
			return &service.CreateBackendResponse{Name: "b1", CreatedAt: 1}, nil
		},
		updateBackendFunc: func(_ context.Context, _ *service.UpdateBackendRequest) (*service.UpdateBackendResponse, error) {
			return &service.UpdateBackendResponse{Name: "b1", UpdatedAt: 2}, nil
		},
		deleteBackendFunc: func(_ context.Context, _ *service.DeleteBackendRequest) (*service.DeleteBackendResponse, error) {
			return &service.DeleteBackendResponse{Name: "b1", Deleted: true, MigratedObjects: 5}, nil
		},
		setBackendStatusFunc: func(_ context.Context, _ *service.SetBackendStatusRequest) (*service.SetBackendStatusResponse, error) {
			return &service.SetBackendStatusResponse{Name: "b1", Enabled: true, UpdatedAt: 3}, nil
		},
		getStorageStatsFunc: func(_ context.Context, _ *service.GetStorageStatsRequest) (*service.GetStorageStatsResponse, error) {
			return &service.GetStorageStatsResponse{
				TotalBytes:      100,
				TotalObjects:    10,
				TotalBackends:   2,
				HealthyBackends: 1,
				BackendStats:    []*service.BackendInfo{jsonNamesBackendInfo()},
				TenantStats: []*service.TenantStorageStats{{
					TenantID:     "t1",
					TotalBytes:   100,
					ObjectCount:  10,
					HotBytes:     40,
					WarmBytes:    30,
					ColdBytes:    20,
					ArchiveBytes: 10,
				}},
				CalculatedAt: 4,
			}, nil
		},
		runGarbageCollectionFunc: func(_ context.Context, _ *service.RunGarbageCollectionRequest) (*service.RunGarbageCollectionResponse, error) {
			return &service.RunGarbageCollectionResponse{OperationID: "gc-1", StartedAt: 5}, nil
		},
		getGarbageCollectionProgressFunc: func(_ context.Context, _ *service.GetGarbageCollectionProgressRequest) (*service.GetGarbageCollectionProgressResponse, error) {
			return &service.GetGarbageCollectionProgressResponse{
				OperationID:     "gc-1",
				Status:          service.GCStatus("failed"),
				ObjectsScanned:  9,
				ObjectsDeleted:  8,
				BytesReclaimed:  7,
				PercentComplete: 50,
				Error:           "boom",
				CompletedAt:     6,
			}, nil
		},
		repairObjectFunc: func(_ context.Context, _ *service.RepairObjectRequest) (*service.RepairObjectResponse, error) {
			return &service.RepairObjectResponse{
				Key:               "k1",
				Success:           false,
				RepairedLocations: []string{"primary"},
				Error:             "partial",
			}, nil
		},
		compactBackendFunc: func(_ context.Context, _ *service.CompactBackendRequest) (*service.CompactBackendResponse, error) {
			return &service.CompactBackendResponse{Name: "b1", OperationID: "c-1", StartedAt: 7}, nil
		},
	}
	s := newTestObjectStorageAdminServer(mock)

	cases := []jsonNamesCase{
		{
			name: "create", method: http.MethodPost,
			pattern: "/api/v1/admin/object-backends", target: "/api/v1/admin/object-backends",
			body:    `{"name":"b1","type":"local","tier":"hot","enabled":true,"config":{"path":"/data"}}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleCreateObjectBackend },
			status:  http.StatusCreated,
			keys:    []string{"name", "created_at"},
		},
		{
			name: "update", method: http.MethodPut,
			pattern: "/api/v1/admin/object-backends/{name}", target: "/api/v1/admin/object-backends/b1",
			body:    `{"config":{"k":"v"},"tier":"warm"}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleUpdateObjectBackend },
			status:  http.StatusOK,
			keys:    []string{"name", "updated_at"},
		},
		{
			name: "delete", method: http.MethodDelete,
			pattern: "/api/v1/admin/object-backends/{name}", target: "/api/v1/admin/object-backends/b1",
			body:    `{"force":true}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleDeleteObjectBackend },
			status:  http.StatusOK,
			keys:    []string{"name", "deleted", "migrated_objects"},
		},
		{
			name: "set status", method: http.MethodPut,
			pattern: "/api/v1/admin/object-backends/{name}/status", target: "/api/v1/admin/object-backends/b1/status",
			body:    `{"enabled":true}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleSetObjectBackendStatus },
			status:  http.StatusOK,
			keys:    []string{"name", "enabled", "updated_at"},
		},
		{
			name: "storage stats", method: http.MethodGet,
			pattern: "/api/v1/admin/storage/stats", target: "/api/v1/admin/storage/stats",
			handler: func(s *Server) http.HandlerFunc { return s.HandleGetStorageStats },
			status:  http.StatusOK,
			keys: []string{
				"total_bytes", "total_objects", "total_backends", "healthy_backends",
				"backend_stats", "tenant_stats", "calculated_at",
			},
			checkSub: func(t *testing.T, m map[string]any) {
				backend := requireFirstJSONObject(t, m, "backend_stats")
				requireExactJSONKeys(t, backend, jsonNamesBackendInfoKeys)
				requireExactJSONKeys(t, requireJSONObject(t, backend, "health"), jsonNamesBackendHealthKeys)
				requireExactJSONKeys(t, requireFirstJSONObject(t, m, "tenant_stats"), jsonNamesTenantStatsKeys)
			},
		},
		{
			name: "run garbage collection", method: http.MethodPost,
			pattern: "/api/v1/admin/storage/gc", target: "/api/v1/admin/storage/gc",
			body:    `{"backends":["b1"],"dry_run":false,"aggressive":true}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleRunGarbageCollection },
			status:  http.StatusAccepted,
			keys:    []string{"operation_id", "started_at"},
		},
		{
			name: "garbage collection progress", method: http.MethodGet,
			pattern: "/api/v1/admin/storage/gc/progress", target: "/api/v1/admin/storage/gc/progress?operation_id=gc-1",
			handler: func(s *Server) http.HandlerFunc { return s.HandleGetGarbageCollectionProgress },
			status:  http.StatusOK,
			keys: []string{
				"operation_id", "status", "objects_scanned", "objects_deleted",
				"bytes_reclaimed", "percent_complete", "error", "completed_at",
			},
		},
		{
			name: "repair", method: http.MethodPost,
			pattern: "/api/v1/admin/objects/repair", target: "/api/v1/admin/objects/repair",
			body:    `{"key":"k1","source_location":"primary","timeout_ms":5000}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleRepairObject },
			status:  http.StatusOK,
			keys:    []string{"key", "success", "repaired_locations", "error"},
		},
		{
			name: "compact", method: http.MethodPost,
			pattern: "/api/v1/admin/object-backends/{name}/compact", target: "/api/v1/admin/object-backends/b1/compact",
			body:    `{"aggressive":false}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleCompactObjectBackend },
			status:  http.StatusAccepted,
			keys:    []string{"name", "operation_id", "started_at"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runJSONNamesCase(t, s, tc)
		})
	}
}

func TestObjectBackendRepliesUseSnakeCaseJSONNames(t *testing.T) {
	mock := &mockObjectStorageService{
		listBackendsFunc: func(_ context.Context, _ *service.ListBackendsRequest) (*service.ListBackendsResponse, error) {
			return &service.ListBackendsResponse{
				Backends:  []*service.BackendInfo{jsonNamesBackendInfo()},
				Timestamp: 8,
			}, nil
		},
		getBackendHealthFunc: func(_ context.Context, _ *service.GetBackendHealthRequest) (*service.GetBackendHealthResponse, error) {
			return &service.GetBackendHealthResponse{
				Name:      "b1",
				Healthy:   false,
				Latency:   7,
				LastCheck: 9,
				Status:    "degraded",
				Error:     "slow",
			}, nil
		},
	}
	s := newTestObjectStorageServer(mock)

	cases := []jsonNamesCase{
		{
			name: "list with health", method: http.MethodGet,
			pattern: "/api/v1/object-backends", target: "/api/v1/object-backends?health=true",
			handler: func(s *Server) http.HandlerFunc { return s.HandleListObjectBackends },
			status:  http.StatusOK,
			keys:    []string{"backends", "timestamp"},
			checkSub: func(t *testing.T, m map[string]any) {
				backend := requireFirstJSONObject(t, m, "backends")
				requireExactJSONKeys(t, backend, jsonNamesBackendInfoKeys)
				requireExactJSONKeys(t, requireJSONObject(t, backend, "health"), jsonNamesBackendHealthKeys)
			},
		},
		{
			name: "health", method: http.MethodGet,
			pattern: "/api/v1/object-backends/{name}/health", target: "/api/v1/object-backends/b1/health",
			handler: func(s *Server) http.HandlerFunc { return s.HandleGetObjectBackendHealth },
			status:  http.StatusOK,
			keys:    []string{"name", "healthy", "latency", "last_check", "status", "error"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runJSONNamesCase(t, s, tc)
		})
	}
}

// An absent health and an empty error are left out of the reply, not sent as
// null or "".
func TestObjectBackendRepliesOmitAbsentHealthAndError(t *testing.T) {
	mock := &mockObjectStorageService{
		listBackendsFunc: func(_ context.Context, req *service.ListBackendsRequest) (*service.ListBackendsResponse, error) {
			info := jsonNamesBackendInfoWithoutHealth()
			if req.IncludeHealth {
				info = jsonNamesHealthyBackendInfo()
			}
			return &service.ListBackendsResponse{Backends: []*service.BackendInfo{info}, Timestamp: 8}, nil
		},
		getBackendHealthFunc: func(_ context.Context, _ *service.GetBackendHealthRequest) (*service.GetBackendHealthResponse, error) {
			return &service.GetBackendHealthResponse{
				Name: "b1", Healthy: true, Latency: 7, LastCheck: 9, Status: "healthy",
			}, nil
		},
	}
	s := newTestObjectStorageServer(mock)

	cases := []jsonNamesCase{
		{
			name: "list without health", method: http.MethodGet,
			pattern: "/api/v1/object-backends", target: "/api/v1/object-backends",
			handler: func(s *Server) http.HandlerFunc { return s.HandleListObjectBackends },
			status:  http.StatusOK,
			keys:    []string{"backends", "timestamp"},
			checkSub: func(t *testing.T, m map[string]any) {
				backend := requireFirstJSONObject(t, m, "backends")
				requireExactJSONKeys(t, backend, jsonNamesWithout(jsonNamesBackendInfoKeys, "health"))
			},
		},
		{
			name: "list with a healthy backend", method: http.MethodGet,
			pattern: "/api/v1/object-backends", target: "/api/v1/object-backends?health=true",
			handler: func(s *Server) http.HandlerFunc { return s.HandleListObjectBackends },
			status:  http.StatusOK,
			keys:    []string{"backends", "timestamp"},
			checkSub: func(t *testing.T, m map[string]any) {
				backend := requireFirstJSONObject(t, m, "backends")
				requireExactJSONKeys(t, backend, jsonNamesBackendInfoKeys)
				requireExactJSONKeys(t, requireJSONObject(t, backend, "health"),
					jsonNamesWithout(jsonNamesBackendHealthKeys, "error"))
			},
		},
		{
			name: "health of a healthy backend", method: http.MethodGet,
			pattern: "/api/v1/object-backends/{name}/health", target: "/api/v1/object-backends/b1/health",
			handler: func(s *Server) http.HandlerFunc { return s.HandleGetObjectBackendHealth },
			status:  http.StatusOK,
			keys:    []string{"name", "healthy", "latency", "last_check", "status"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runJSONNamesCase(t, s, tc)
		})
	}
}
