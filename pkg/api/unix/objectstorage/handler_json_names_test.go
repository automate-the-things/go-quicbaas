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
	"encoding/json"
	"sort"
	"testing"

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

func TestHandlerRepliesUseSnakeCaseJSONNames(t *testing.T) {
	objSvc := &mockObjectStorageService{
		listBackendsFunc: func(_ context.Context, _ *service.ListBackendsRequest) (*service.ListBackendsResponse, error) {
			return &service.ListBackendsResponse{
				Backends:  []*service.BackendInfo{jsonNamesBackendInfo()},
				Timestamp: 8,
			}, nil
		},
	}
	adminSvc := &mockAdminService{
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
	}
	handler, err := NewHandler(objSvc, adminSvc, &testLogger{})
	require.NoError(t, err)

	cases := []struct {
		name     string
		op       byte
		req      any
		keys     []string
		checkSub func(t *testing.T, m map[string]any)
	}{
		{
			name: "admin storage stats",
			op:   OpAdminGetStorageStats,
			req:  &service.GetStorageStatsRequest{IncludeBackends: true, IncludeTenants: true},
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
			name: "list backends with health",
			op:   OpListBackends,
			req:  &service.ListBackendsRequest{IncludeHealth: true},
			keys: []string{"backends", "timestamp"},
			checkSub: func(t *testing.T, m map[string]any) {
				backend := requireFirstJSONObject(t, m, "backends")
				requireExactJSONKeys(t, backend, jsonNamesBackendInfoKeys)
				requireExactJSONKeys(t, requireJSONObject(t, backend, "health"), jsonNamesBackendHealthKeys)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqPayload, err := EncodePayload(tc.req)
			require.NoError(t, err)

			resp, err := handler.Handle(context.Background(), tc.op, reqPayload)
			require.NoError(t, err)

			var m map[string]any
			require.NoError(t, json.Unmarshal(resp, &m), string(resp))
			requireExactJSONKeys(t, m, tc.keys)
			tc.checkSub(t, m)
		})
	}
}
