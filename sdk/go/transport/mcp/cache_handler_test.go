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
	"testing"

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

func TestCacheMCP_ToolNames(t *testing.T) {
	for _, service := range []string{cacheServiceName, "Cache"} {
		if got := ToolName(service, "ClearCache"); got != "quicbaas_cache_clear" {
			t.Errorf("ToolName(%q, ClearCache) = %q, want quicbaas_cache_clear", service, got)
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
