// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cache"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestToolName_CacheRegisteredNames pins every Cache client method onto the
// tool name the MCP server registers (pkg/api/mcp/tools.go is the source of
// the expected names). A derived name such as quicbaas_cache_clear_cache
// matches no registered tool, so the verb is unreachable over MCP.
func TestToolName_CacheRegisteredNames(t *testing.T) {
	cases := []struct {
		method string
		want   string
	}{
		{"GetCacheStats", "quicbaas_cache_stats"},
		{"ClearCache", "quicbaas_cache_clear"},
		{"GetCacheConfig", "quicbaas_cache_config_get"},
		{"UpdateCacheConfig", "quicbaas_cache_config_update"},
		// Legacy method names keep their mapping.
		{"GetStats", "quicbaas_cache_stats"},
		{"Clear", "quicbaas_cache_clear"},
	}
	for _, tc := range cases {
		if got := ToolName("quicbaas.Cache", tc.method); got != tc.want {
			t.Errorf("ToolName(quicbaas.Cache, %s) = %q, want %q", tc.method, got, tc.want)
		}
	}
}

// TestCacheArguments pins the argument keys the server's cache tools read:
// entityType and all for stats and clear, l1_size and l1_ttl_seconds for the
// config update. A key the tool does not read would be dropped silently.
func TestCacheArguments(t *testing.T) {
	size := 10
	ttl := 90 * time.Second
	cases := []struct {
		name   string
		method string
		req    interface{}
		want   map[string]interface{}
	}{
		{"clear all", "ClearCache", &cache.ClearCacheRequest{All: true},
			map[string]interface{}{"all": true}},
		{"clear entity type", "ClearCache", &cache.ClearCacheRequest{EntityType: "users"},
			map[string]interface{}{"entityType": "users"}},
		{"clear value form", "ClearCache", cache.ClearCacheRequest{All: true},
			map[string]interface{}{"all": true}},
		{"stats entity type", "GetCacheStats", &cache.GetCacheStatsRequest{EntityType: "users"},
			map[string]interface{}{"entityType": "users"}},
		{"config get", "GetCacheConfig", &cache.GetCacheConfigRequest{},
			map[string]interface{}{}},
		{"config update", "UpdateCacheConfig", &cache.UpdateCacheConfigRequest{L1Size: &size, L1TTL: &ttl},
			map[string]interface{}{"l1_size": 10, "l1_ttl_seconds": int64(90)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cacheArguments(tc.method, tc.req)
			if err != nil {
				t.Fatalf("cacheArguments: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("cacheArguments = %#v, want %#v", got, tc.want)
			}
		})
	}

	t.Run("cleanup interval refused", func(t *testing.T) {
		interval := time.Minute
		_, err := cacheArguments("UpdateCacheConfig", &cache.UpdateCacheConfigRequest{CleanupInterval: &interval})
		if !errors.IsInvalidInput(err) {
			t.Fatalf("err = %v, want INVALID_INPUT", err)
		}
		if !strings.Contains(err.Error(), "cleanup") {
			t.Errorf("err = %v, want it to name the cleanup interval", err)
		}
	})
}
