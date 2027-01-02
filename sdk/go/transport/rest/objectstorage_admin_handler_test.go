// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	osadmin "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorageadmin"
)

// objectStorageAdminCase is one verb: the route pkg/api/rest/routes.go
// serves for it, the service reply the handler writes and the typed reply
// the SDK must decode from it.
type objectStorageAdminCase struct {
	method     string
	req        interface{}
	httpMethod string
	path       string
	query      string
	status     int
	reply      interface{}
	want       interface{}
}

func objectStorageAdminCases() []objectStorageAdminCase {
	return []objectStorageAdminCase{
		{
			method: "CreateBackend",
			req: &osadmin.CreateBackendRequest{Name: "b1", Type: osadmin.BackendTypeS3, Tier: osadmin.StorageTierHot,
				Enabled: true, Config: map[string]string{"bucket": "x"}},
			httpMethod: http.MethodPost, path: "/api/v1/admin/object-backends", status: http.StatusCreated,
			reply: service.CreateBackendResponse{Name: "b1", CreatedAt: 7},
			want:  &osadmin.CreateBackendResponse{Name: "b1", CreatedAt: 7},
		},
		{
			method:     "UpdateBackend",
			req:        &osadmin.UpdateBackendRequest{Name: "b1", Tier: osadmin.StorageTierCold},
			httpMethod: http.MethodPut, path: "/api/v1/admin/object-backends/b1", status: http.StatusOK,
			reply: service.UpdateBackendResponse{Name: "b1", UpdatedAt: 8},
			want:  &osadmin.UpdateBackendResponse{Name: "b1", UpdatedAt: 8},
		},
		{
			method:     "DeleteBackend",
			req:        &osadmin.DeleteBackendRequest{Name: "b1", MigrateTo: "b2", Force: true},
			httpMethod: http.MethodDelete, path: "/api/v1/admin/object-backends/b1", query: "force=true&migrate_to=b2",
			status: http.StatusOK,
			reply:  service.DeleteBackendResponse{Name: "b1", Deleted: true, MigratedObjects: 3},
			want:   &osadmin.DeleteBackendResponse{Name: "b1", Deleted: true, MigratedObjects: 3},
		},
		{
			method:     "SetBackendStatus",
			req:        &osadmin.SetBackendStatusRequest{Name: "b1", Enabled: true},
			httpMethod: http.MethodPut, path: "/api/v1/admin/object-backends/b1/status", status: http.StatusOK,
			reply: service.SetBackendStatusResponse{Name: "b1", Enabled: true, UpdatedAt: 9},
			want:  &osadmin.SetBackendStatusResponse{Name: "b1", Enabled: true, UpdatedAt: 9},
		},
		{
			method:     "GetStorageStats",
			req:        &osadmin.GetStorageStatsRequest{IncludeBackends: true},
			httpMethod: http.MethodGet, path: "/api/v1/admin/storage/stats", query: "backends=true", status: http.StatusOK,
			reply: service.GetStorageStatsResponse{TotalBytes: 100, TotalBackends: 1,
				BackendStats: []*service.BackendInfo{{Name: "b1", Type: "gcs", Tier: "warm", TotalSize: 100}}},
			want: &osadmin.GetStorageStatsResponse{TotalBytes: 100, TotalBackends: 1,
				BackendStats: []*osadmin.BackendInfo{{Name: "b1", Type: osadmin.BackendTypeGCS,
					Tier: osadmin.StorageTierWarm, UsedBytes: 100}}},
		},
		{
			method:     "RunGarbageCollection",
			req:        &osadmin.RunGarbageCollectionRequest{DryRun: true},
			httpMethod: http.MethodPost, path: "/api/v1/admin/storage/gc", status: http.StatusAccepted,
			reply: service.RunGarbageCollectionResponse{OperationID: "gc-1", StartedAt: 11},
			want:  &osadmin.RunGarbageCollectionResponse{OperationID: "gc-1", StartedAt: 11},
		},
		{
			method:     "GetGarbageCollectionProgress",
			req:        &osadmin.GetGarbageCollectionProgressRequest{OperationID: "gc-1"},
			httpMethod: http.MethodGet, path: "/api/v1/admin/storage/gc/progress", query: "operation_id=gc-1",
			status: http.StatusOK,
			reply:  service.GetGarbageCollectionProgressResponse{OperationID: "gc-1", Status: "running", ObjectsScanned: 10},
			want: &osadmin.GetGarbageCollectionProgressResponse{OperationID: "gc-1",
				Status: osadmin.GarbageCollectionStatus("running"), ObjectsScanned: 10},
		},
		{
			method:     "RepairObject",
			req:        &osadmin.RepairObjectRequest{Key: "k1"},
			httpMethod: http.MethodPost, path: "/api/v1/admin/objects/repair", status: http.StatusOK,
			reply: service.RepairObjectResponse{Success: true, RepairedLocations: []string{"b1"}},
			want:  &osadmin.RepairObjectResponse{Success: true, RepairedLocations: []string{"b1"}},
		},
		{
			method:     "CompactBackend",
			req:        &osadmin.CompactBackendRequest{Name: "b1"},
			httpMethod: http.MethodPost, path: "/api/v1/admin/object-backends/b1/compact", status: http.StatusAccepted,
			reply: service.CompactBackendResponse{Name: "b1", OperationID: "c-1", StartedAt: 12},
			want:  &osadmin.CompactBackendResponse{Name: "b1", OperationID: "c-1", StartedAt: 12},
		},
	}
}

func TestObjectStorageAdminRESTRoutes(t *testing.T) {
	for _, tc := range objectStorageAdminCases() {
		t.Run(tc.method, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.httpMethod || r.URL.Path != tc.path || r.URL.RawQuery != tc.query {
					t.Errorf("request = %s %s?%s, want %s %s?%s",
						r.Method, r.URL.Path, r.URL.RawQuery, tc.httpMethod, tc.path, tc.query)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				if err := json.NewEncoder(w).Encode(tc.reply); err != nil {
					t.Errorf("encode reply: %v", err)
				}
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			got, err := tr.Request(context.Background(), "quicbaas.ObjectStorageAdmin", tc.method, tc.req)
			if err != nil {
				t.Fatalf("Request: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("reply = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestObjectStorageAdminRESTReadsSnakeCaseReplies answers each verb with the
// literal names of the API document, so the decoding does not depend on the
// JSON tags of the root module version that go.mod requires.
func TestObjectStorageAdminRESTReadsSnakeCaseReplies(t *testing.T) {
	cases := []struct {
		method string
		req    interface{}
		reply  string
		want   interface{}
	}{
		{
			method: "CreateBackend",
			req:    &osadmin.CreateBackendRequest{Name: "b1"},
			reply:  `{"name":"b1","created_at":7}`,
			want:   &osadmin.CreateBackendResponse{Name: "b1", CreatedAt: 7},
		},
		{
			method: "UpdateBackend",
			req:    &osadmin.UpdateBackendRequest{Name: "b1"},
			reply:  `{"name":"b1","updated_at":8}`,
			want:   &osadmin.UpdateBackendResponse{Name: "b1", UpdatedAt: 8},
		},
		{
			method: "DeleteBackend",
			req:    &osadmin.DeleteBackendRequest{Name: "b1"},
			reply:  `{"name":"b1","deleted":true,"migrated_objects":3}`,
			want:   &osadmin.DeleteBackendResponse{Name: "b1", Deleted: true, MigratedObjects: 3},
		},
		{
			method: "SetBackendStatus",
			req:    &osadmin.SetBackendStatusRequest{Name: "b1", Enabled: true},
			reply:  `{"name":"b1","enabled":true,"updated_at":9}`,
			want:   &osadmin.SetBackendStatusResponse{Name: "b1", Enabled: true, UpdatedAt: 9},
		},
		{
			method: "GetStorageStats",
			req:    &osadmin.GetStorageStatsRequest{IncludeBackends: true, IncludeTenants: true},
			reply: `{"total_bytes":100,"total_objects":10,"total_backends":2,"healthy_backends":1,
				"backend_stats":[
					{"name":"b1","type":"gcs","enabled":true,"default":true,"tier":"warm","region":"r1",
						"object_count":3,"total_size":60,
						"health":{"healthy":true,"latency":7,"last_check":5}},
					{"name":"b2","type":"s3","enabled":false,"default":false,"tier":"cold","region":"r2",
						"object_count":7,"total_size":40}],
				"tenant_stats":[{"tenant_id":"t1","total_bytes":100,"object_count":10,"hot_bytes":40,
					"warm_bytes":30,"cold_bytes":20,"archive_bytes":10}],
				"calculated_at":4}`,
			want: &osadmin.GetStorageStatsResponse{
				TotalBytes: 100, TotalObjects: 10, TotalBackends: 2, HealthyBackends: 1,
				BackendStats: []*osadmin.BackendInfo{
					{Name: "b1", Type: osadmin.BackendTypeGCS, Enabled: true, Tier: osadmin.StorageTierWarm,
						Region: "r1", ObjectCount: 3, UsedBytes: 60, Healthy: true},
					{Name: "b2", Type: osadmin.BackendTypeS3, Tier: osadmin.StorageTierCold,
						Region: "r2", ObjectCount: 7, UsedBytes: 40},
				},
				TenantStats: []*osadmin.TenantUsage{{TenantID: "t1", TotalBytes: 100, ObjectCount: 10,
					HotBytes: 40, WarmBytes: 30, ColdBytes: 20, ArchiveBytes: 10}},
				CalculatedAt: 4,
			},
		},
		{
			method: "RunGarbageCollection",
			req:    &osadmin.RunGarbageCollectionRequest{},
			reply:  `{"operation_id":"gc-1","started_at":11}`,
			want:   &osadmin.RunGarbageCollectionResponse{OperationID: "gc-1", StartedAt: 11},
		},
		{
			method: "GetGarbageCollectionProgress",
			req:    &osadmin.GetGarbageCollectionProgressRequest{OperationID: "gc-1"},
			reply: `{"operation_id":"gc-1","status":"failed","objects_scanned":9,"objects_deleted":8,
				"bytes_reclaimed":7,"percent_complete":50,"error":"boom","completed_at":6}`,
			want: &osadmin.GetGarbageCollectionProgressResponse{OperationID: "gc-1",
				Status: osadmin.GarbageCollectionStatus("failed"), ObjectsScanned: 9, ObjectsDeleted: 8,
				BytesReclaimed: 7, PercentComplete: 50, Error: "boom", CompletedAt: 6},
		},
		{
			method: "RepairObject",
			req:    &osadmin.RepairObjectRequest{Key: "k1"},
			reply:  `{"key":"k1","success":false,"repaired_locations":["b1"],"error":"partial"}`,
			want:   &osadmin.RepairObjectResponse{Key: "k1", RepairedLocations: []string{"b1"}, Error: "partial"},
		},
		{
			method: "CompactBackend",
			req:    &osadmin.CompactBackendRequest{Name: "b1"},
			reply:  `{"name":"b1","operation_id":"c-1","started_at":12}`,
			want:   &osadmin.CompactBackendResponse{Name: "b1", OperationID: "c-1", StartedAt: 12},
		},
	}
	if len(cases) != len(objectStorageAdminRequestHandlers) {
		t.Fatalf("%d cases for %d verbs", len(cases), len(objectStorageAdminRequestHandlers))
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if _, err := w.Write([]byte(tc.reply)); err != nil {
					t.Errorf("write: %v", err)
				}
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			got, err := tr.Request(context.Background(), "quicbaas.ObjectStorageAdmin", tc.method, tc.req)
			if err != nil {
				t.Fatalf("Request: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("reply = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestObjectStorageAdminRESTStorageStatsKeepArrayShape reads statistics
// replies without any entry: an empty array stays an empty array, and a field
// the server left out or answered with null stays nil.
func TestObjectStorageAdminRESTStorageStatsKeepArrayShape(t *testing.T) {
	cases := []struct {
		name     string
		reply    string
		wantNil  bool
		wantJSON string
	}{
		{name: "empty arrays", reply: `{"total_bytes":1,"backend_stats":[],"tenant_stats":[]}`, wantJSON: "[]"},
		{name: "null elements", reply: `{"total_bytes":1,"backend_stats":[null],"tenant_stats":[null]}`, wantJSON: "[]"},
		{name: "absent fields", reply: `{"total_bytes":1}`, wantNil: true, wantJSON: "null"},
		{name: "null fields", reply: `{"total_bytes":1,"backend_stats":null,"tenant_stats":null}`, wantNil: true, wantJSON: "null"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if _, err := w.Write([]byte(tc.reply)); err != nil {
					t.Errorf("write: %v", err)
				}
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			got, err := tr.Request(context.Background(), "quicbaas.ObjectStorageAdmin", "GetStorageStats",
				&osadmin.GetStorageStatsRequest{})
			if err != nil {
				t.Fatalf("Request: %v", err)
			}
			stats, ok := got.(*osadmin.GetStorageStatsResponse)
			if !ok {
				t.Fatalf("reply type = %T", got)
			}
			if stats.TotalBytes != 1 {
				t.Errorf("TotalBytes = %d, want 1", stats.TotalBytes)
			}
			if (stats.BackendStats == nil) != tc.wantNil || len(stats.BackendStats) != 0 {
				t.Errorf("BackendStats = %#v, want nil %t and no entry", stats.BackendStats, tc.wantNil)
			}
			if (stats.TenantStats == nil) != tc.wantNil || len(stats.TenantStats) != 0 {
				t.Errorf("TenantStats = %#v, want nil %t and no entry", stats.TenantStats, tc.wantNil)
			}

			encoded, err := json.Marshal(stats)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			for _, key := range []string{"BackendStats", "TenantStats"} {
				if string(fields[key]) != tc.wantJSON {
					t.Errorf("marshalled %s = %s, want %s", key, fields[key], tc.wantJSON)
				}
			}
		})
	}
}

func TestObjectStorageAdminRESTServerError(t *testing.T) {
	for _, tc := range objectStorageAdminCases() {
		t.Run(tc.method, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				if _, err := w.Write([]byte(`{"error":"conflict","code":"conflict"}`)); err != nil {
					t.Errorf("write: %v", err)
				}
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorageAdmin", tc.method, tc.req); err == nil {
				t.Fatal("server error status: want error")
			}
		})
	}
}

func TestObjectStorageAdminRESTRejectsBadRequests(t *testing.T) {
	tr := &Transport{}
	if _, err := tr.handleObjectStorageAdminRequest(context.Background(), "Rebalance", nil); err == nil {
		t.Fatal("unserved verb: want error")
	}
	if _, err := tr.handleObjectStorageAdminRequest(context.Background(), "CreateBackend", &osadmin.CompactBackendRequest{}); err == nil {
		t.Fatal("wrong request type: want error")
	}
}
