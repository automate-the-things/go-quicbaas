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
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cache"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// assertClearAllArgs checks the clear tool is called with exactly
// {"all": true}.
func assertClearAllArgs(t *testing.T, args map[string]interface{}) {
	t.Helper()
	want := map[string]interface{}{"all": true}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("cache clear args = %v, want %v", args, want)
	}
}

// The server's ClearCacheResponse carries no JSON tags, so the key is the Go
// field name. Zero is a valid count.
func TestCacheMCP_ClearCache_All(t *testing.T) {
	for _, count := range []uint64{7, 0} {
		tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
			wantTool:   "quicbaas_cache_clear",
			assertArgs: assertClearAllArgs,
			result:     map[string]interface{}{"EntriesCleared": count},
		})

		got, err := cache.NewClient(tr).ClearCache(context.Background(), &cache.ClearCacheRequest{All: true})
		cleanup()
		if err != nil {
			t.Fatalf("ClearCache(count=%d): %v", count, err)
		}
		want := &cache.ClearCacheResponse{EntriesCleared: count}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ClearCache = %+v, want %+v", got, want)
		}
	}
}

// A result whose count is missing, not a number or negative is an error.
func TestCacheMCP_ClearCache_BadCount(t *testing.T) {
	cases := map[string]map[string]interface{}{
		"missing":  {},
		"string":   {"EntriesCleared": "7"},
		"negative": {"EntriesCleared": -1},
	}
	for name, result := range cases {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: "quicbaas_cache_clear", result: result})
			defer cleanup()
			got, err := cache.NewClient(tr).ClearCache(context.Background(), &cache.ClearCacheRequest{All: true})
			if err == nil {
				t.Errorf("no error for result %v, got %+v", result, got)
			}
		})
	}
}

// The server ignores an entity type and clears every tenant's entries, so a
// filtered request is refused before the tool is called.
func TestCacheMCP_ClearCache_EntityTypeUnimplemented(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_cache_clear",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			t.Helper()
			t.Errorf("tool called with %v for an entity type request", args)
		},
		result: map[string]interface{}{"EntriesCleared": 1},
	})
	defer cleanup()

	_, err := cache.NewClient(tr).ClearCache(context.Background(), &cache.ClearCacheRequest{EntityType: "users"})
	if !errors.IsUnimplemented(err) {
		t.Errorf("err = %v, want unimplemented", err)
	}
}

func TestCacheMCP_ClearCache_BadRequest(t *testing.T) {
	cases := map[string]interface{}{
		"wrong type": &cache.GetCacheStatsRequest{},
		"nil":        (*cache.ClearCacheRequest)(nil),
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: "quicbaas_cache_clear",
				result:   map[string]interface{}{"EntriesCleared": 1},
			})
			defer cleanup()
			_, err := tr.Request(context.Background(), cacheServiceName, "ClearCache", req)
			if !errors.IsInvalidInput(err) {
				t.Errorf("err = %v, want invalid input", err)
			}
		})
	}
}

// A permission denial from the server, in the flat quicbaas shape or in
// go-qrdb's nested {"error": {...}} shape, is a forbidden error.
func TestCacheMCP_ClearCache_Forbidden(t *testing.T) {
	const message = "permission denied"
	cases := map[string]mcpToolExpectation{
		"flat": {
			wantTool:      "quicbaas_cache_clear",
			result:        map[string]interface{}{"error": message},
			toolError:     true,
			toolErrorCode: -32003,
		},
		"nested": {
			wantTool:  "quicbaas_cache_clear",
			result:    map[string]interface{}{"error": message},
			toolError: true,
			toolErrorStructured: map[string]interface{}{"error": map[string]interface{}{
				"code": -32003, "status": 403, "message": message, "tool": "quicbaas_cache_clear",
			}},
		},
	}
	for name, exp := range cases {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, exp)
			defer cleanup()
			_, err := cache.NewClient(tr).ClearCache(context.Background(), &cache.ClearCacheRequest{All: true})
			if !errors.IsForbidden(err) {
				t.Errorf("err = %v, want forbidden", err)
			}
		})
	}
}

// assertCacheArgs checks a cache tool is called with exactly want.
func assertCacheArgs(want map[string]interface{}) func(t *testing.T, args map[string]interface{}) {
	return func(t *testing.T, args map[string]interface{}) {
		t.Helper()
		if len(args) == 0 && len(want) == 0 {
			return
		}
		if !reflect.DeepEqual(args, want) {
			t.Errorf("cache tool args = %v, want %v", args, want)
		}
	}
}

func cacheStatsResult() map[string]interface{} {
	return map[string]interface{}{
		"HitRate": 0.75, "Size": 10, "MaxSize": 100, "Evictions": 3, "Hits": 30, "Misses": 11,
	}
}

func cacheConfigResult() map[string]interface{} {
	return map[string]interface{}{
		"l1_size": 500, "l1_ttl_seconds": 90, "cleanup_interval_seconds": 45, "enabled": true,
	}
}

// cacheNewConfigResult is the update tool's NewConfig: the server's type has
// no JSON tags, so its durations are nanoseconds.
func cacheNewConfigResult() map[string]interface{} {
	return map[string]interface{}{
		"L1Size":          500,
		"L1TTL":           int64(90 * time.Second),
		"CleanupInterval": int64(45 * time.Second),
		"Enabled":         true,
	}
}

func cacheUpdateResult() map[string]interface{} {
	return map[string]interface{}{"Updated": true, "NewConfig": cacheNewConfigResult()}
}

func TestCacheMCP_GetCacheStats(t *testing.T) {
	cases := map[string]struct {
		result map[string]interface{}
		want   *cache.GetCacheStatsResponse
	}{
		"counts": {
			result: cacheStatsResult(),
			want: &cache.GetCacheStatsResponse{
				HitRate: 0.75, Size: 10, MaxSize: 100, Evictions: 3, Hits: 30, Misses: 11,
			},
		},
		"all zero": {
			result: map[string]interface{}{
				"HitRate": 0, "Size": 0, "MaxSize": 0, "Evictions": 0, "Hits": 0, "Misses": 0,
			},
			want: &cache.GetCacheStatsResponse{},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool:   "quicbaas_cache_stats",
				assertArgs: assertCacheArgs(nil),
				result:     tc.result,
			})
			defer cleanup()
			got, err := cache.NewClient(tr).GetCacheStats(context.Background(), &cache.GetCacheStatsRequest{})
			if err != nil {
				t.Fatalf("GetCacheStats: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GetCacheStats = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCacheMCP_GetCacheConfig(t *testing.T) {
	cases := map[string]struct {
		result map[string]interface{}
		want   *cache.GetCacheConfigResponse
	}{
		"set": {
			result: cacheConfigResult(),
			want: &cache.GetCacheConfigResponse{
				L1Size: 500, L1TTL: 90 * time.Second, CleanupInterval: 45 * time.Second, Enabled: true,
			},
		},
		"zero and disabled": {
			result: map[string]interface{}{
				"l1_size": 0, "l1_ttl_seconds": 0, "cleanup_interval_seconds": 0, "enabled": false,
			},
			want: &cache.GetCacheConfigResponse{},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool:   "quicbaas_cache_config_get",
				assertArgs: assertCacheArgs(nil),
				result:     tc.result,
			})
			defer cleanup()
			got, err := cache.NewClient(tr).GetCacheConfig(context.Background(), &cache.GetCacheConfigRequest{})
			if err != nil {
				t.Fatalf("GetCacheConfig: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GetCacheConfig = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Each argument is sent only when its pointer is set; a set zero is sent.
func TestCacheMCP_UpdateCacheConfig(t *testing.T) {
	size, zeroSize := 500, 0
	ttl, zeroTTL := 90*time.Second, time.Duration(0)
	cases := map[string]struct {
		req  *cache.UpdateCacheConfigRequest
		args map[string]interface{}
	}{
		"both": {
			req:  &cache.UpdateCacheConfigRequest{L1Size: &size, L1TTL: &ttl},
			args: map[string]interface{}{"l1_size": float64(500), "l1_ttl_seconds": float64(90)},
		},
		"size only": {
			req:  &cache.UpdateCacheConfigRequest{L1Size: &size},
			args: map[string]interface{}{"l1_size": float64(500)},
		},
		"ttl only": {
			req:  &cache.UpdateCacheConfigRequest{L1TTL: &ttl},
			args: map[string]interface{}{"l1_ttl_seconds": float64(90)},
		},
		"zeros": {
			req:  &cache.UpdateCacheConfigRequest{L1Size: &zeroSize, L1TTL: &zeroTTL},
			args: map[string]interface{}{"l1_size": float64(0), "l1_ttl_seconds": float64(0)},
		},
	}
	want := &cache.UpdateCacheConfigResponse{
		Updated: true,
		NewConfig: &cache.GetCacheConfigResponse{
			L1Size: 500, L1TTL: 90 * time.Second, CleanupInterval: 45 * time.Second, Enabled: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool:   "quicbaas_cache_config_update",
				assertArgs: assertCacheArgs(tc.args),
				result:     cacheUpdateResult(),
			})
			defer cleanup()
			got, err := cache.NewClient(tr).UpdateCacheConfig(context.Background(), tc.req)
			if err != nil {
				t.Fatalf("UpdateCacheConfig: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("UpdateCacheConfig = %+v, want %+v", got, want)
			}
		})
	}
}

// A request the tool cannot carry is refused before any tool call. The
// requests go to the transport directly, past the client's own validation.
func TestCacheMCP_StatsAndConfig_Refused(t *testing.T) {
	const (
		statsTool  = "quicbaas_cache_stats"
		getTool    = "quicbaas_cache_config_get"
		updateTool = "quicbaas_cache_config_update"
	)
	interval, negative, fraction := time.Minute, -time.Second, 1500*time.Millisecond
	cases := map[string]struct {
		method, tool string
		req          interface{}
		code         errors.ErrorCode
	}{
		"stats entity type": {
			"GetCacheStats", statsTool, &cache.GetCacheStatsRequest{EntityType: "users"}, errors.CodeUnimplemented,
		},
		"stats nil": {
			"GetCacheStats", statsTool, (*cache.GetCacheStatsRequest)(nil), errors.CodeInvalidInput,
		},
		"stats wrong type": {
			"GetCacheStats", statsTool, &cache.ClearCacheRequest{}, errors.CodeInvalidInput,
		},
		"config nil": {
			"GetCacheConfig", getTool, (*cache.GetCacheConfigRequest)(nil), errors.CodeInvalidInput,
		},
		"config wrong type": {
			"GetCacheConfig", getTool, &cache.ClearCacheRequest{}, errors.CodeInvalidInput,
		},
		"update nil": {
			"UpdateCacheConfig", updateTool, (*cache.UpdateCacheConfigRequest)(nil), errors.CodeInvalidInput,
		},
		"update wrong type": {
			"UpdateCacheConfig", updateTool, &cache.ClearCacheRequest{}, errors.CodeInvalidInput,
		},
		"update cleanup interval": {
			"UpdateCacheConfig", updateTool,
			&cache.UpdateCacheConfigRequest{CleanupInterval: &interval}, errors.CodeUnimplemented,
		},
		"update negative ttl": {
			"UpdateCacheConfig", updateTool,
			&cache.UpdateCacheConfigRequest{L1TTL: &negative}, errors.CodeInvalidInput,
		},
		"update fractional ttl": {
			"UpdateCacheConfig", updateTool,
			&cache.UpdateCacheConfigRequest{L1TTL: &fraction}, errors.CodeInvalidInput,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool,
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					t.Helper()
					t.Errorf("tool called with %v for a refused request", args)
				},
				result: map[string]interface{}{},
			})
			defer cleanup()
			_, err := tr.Request(context.Background(), cacheServiceName, tc.method, tc.req)
			if err == nil || errors.Code(err) != tc.code {
				t.Errorf("err = %v, want code %v", err, tc.code)
			}
		})
	}
}

// A result whose required field is missing, of another type or negative is
// an internal error that names the field.
func TestCacheMCP_StatsAndConfig_BadResult(t *testing.T) {
	size := 500
	verbs := []struct {
		method, tool string
		req          interface{}
		result       func() map[string]interface{}
		// nested names the object holding the fields; empty is the result.
		nested  string
		numbers []string
		others  []string
	}{
		{
			method: "GetCacheStats", tool: "quicbaas_cache_stats", req: &cache.GetCacheStatsRequest{},
			result:  cacheStatsResult,
			numbers: []string{"HitRate", "Size", "MaxSize", "Evictions", "Hits", "Misses"},
		},
		{
			method: "GetCacheConfig", tool: "quicbaas_cache_config_get", req: &cache.GetCacheConfigRequest{},
			result:  cacheConfigResult,
			numbers: []string{"l1_size", "l1_ttl_seconds", "cleanup_interval_seconds"},
			others:  []string{"enabled"},
		},
		{
			method: "UpdateCacheConfig", tool: "quicbaas_cache_config_update",
			req:    &cache.UpdateCacheConfigRequest{L1Size: &size},
			result: cacheUpdateResult,
			others: []string{"Updated", "NewConfig"},
		},
		{
			method: "UpdateCacheConfig", tool: "quicbaas_cache_config_update",
			req:     &cache.UpdateCacheConfigRequest{L1Size: &size},
			result:  cacheUpdateResult,
			nested:  "NewConfig",
			numbers: []string{"L1Size", "L1TTL", "CleanupInterval"},
			others:  []string{"Enabled"},
		},
	}
	for _, verb := range verbs {
		check := func(field, fault string, change func(fields map[string]interface{})) {
			t.Run(verb.method+"/"+field+"/"+fault, func(t *testing.T) {
				result := verb.result()
				fields := result
				if verb.nested != "" {
					fields = result[verb.nested].(map[string]interface{})
				}
				change(fields)
				tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: verb.tool, result: result})
				defer cleanup()
				got, err := tr.Request(context.Background(), cacheServiceName, verb.method, verb.req)
				if err == nil || errors.Code(err) != errors.CodeInternal {
					t.Fatalf("result %v: got %+v, err = %v, want an internal error", result, got, err)
				}
				if !strings.Contains(err.Error(), field) {
					t.Errorf("err = %v, want it to name %s", err, field)
				}
			})
		}
		for _, field := range append(append([]string{}, verb.numbers...), verb.others...) {
			check(field, "missing", func(m map[string]interface{}) { delete(m, field) })
			check(field, "string", func(m map[string]interface{}) { m[field] = "1" })
			check(field, "null", func(m map[string]interface{}) { m[field] = nil })
		}
		for _, field := range verb.numbers {
			check(field, "negative", func(m map[string]interface{}) { m[field] = -1 })
		}
	}
}

func TestCacheMCP_ToolNames(t *testing.T) {
	tools := map[string]string{
		"ClearCache":        "quicbaas_cache_clear",
		"GetCacheStats":     "quicbaas_cache_stats",
		"GetCacheConfig":    "quicbaas_cache_config_get",
		"UpdateCacheConfig": "quicbaas_cache_config_update",
	}
	for _, service := range []string{cacheServiceName, "Cache"} {
		for method, want := range tools {
			if got := ToolName(service, method); got != want {
				t.Errorf("ToolName(%q, %s) = %q, want %s", service, method, got, want)
			}
		}
	}
	embeddingClear := derivedToolName(pb.EmbeddingService_EmbeddingClearCache_FullMethodName)
	if got := ToolName("quicbaas.Embedding", "ClearCache"); got != embeddingClear {
		t.Errorf("ToolName(quicbaas.Embedding, ClearCache) = %q, want %q", got, embeddingClear)
	}
	if isMCPCacheService("quicbaas.Embedding") {
		t.Error("isMCPCacheService accepts the embedding service")
	}
}
