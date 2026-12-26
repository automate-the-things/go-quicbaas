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

// cache_handler.go adapts the cache client's verbs to the quicbaas_cache_*
// MCP tools and decodes their results into the client/cache types the SDK
// client type-asserts on. A request option a tool cannot carry is refused
// before the tool is called.

package mcp

import (
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cache"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// cacheServiceName is the service name the cache client sends.
const cacheServiceName = "quicbaas.Cache"

// isMCPCacheService reports whether the service name targets the cache. It
// is false for quicbaas.Embedding, whose ClearCache is a different tool.
func isMCPCacheService(service string) bool {
	return service == cacheServiceName || service == "Cache"
}

// cacheVerbs is the closed set of cache methods served over MCP. Keep in
// sync with pkg/api/mcp/tools.go (executeCacheStats, executeCacheClear,
// executeCacheConfig and executeCacheConfigUpdate).
var cacheVerbs = map[string]toolVerb{
	"ClearCache": {
		tool:   "quicbaas_cache_clear",
		args:   cacheClearArgs,
		check:  requireCacheCount("EntriesCleared"),
		decode: decodeCacheClear,
	},
	"GetCacheStats": {
		tool:   "quicbaas_cache_stats",
		args:   cacheStatsArgs,
		check:  requireCacheCount("HitRate", "Size", "MaxSize", "Evictions", "Hits", "Misses"),
		decode: decodeCacheStats,
	},
	"GetCacheConfig": {
		tool:   "quicbaas_cache_config_get",
		args:   cacheConfigArgs,
		check:  checkCacheConfig,
		decode: decodeCacheConfig,
	},
	"UpdateCacheConfig": {
		tool:   "quicbaas_cache_config_update",
		args:   cacheConfigUpdateArgs,
		check:  checkCacheConfigUpdate,
		decode: decodeCacheConfigUpdate,
	},
}

// cacheClearArgs converts a *cache.ClearCacheRequest into the tool's
// arguments. The server ignores an entity type and clears every tenant's
// entries, so a filtered request is refused, as on gRPC.
func cacheClearArgs(req interface{}) (map[string]interface{}, error) {
	const op = "mcp.cache.ClearCache"
	r, ok := req.(*cache.ClearCacheRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "request must be a non-nil *cache.ClearCacheRequest")
	}
	if r.EntityType != "" {
		return nil, errors.NewUnimplemented(op, "ClearCacheRequest has no entity type filter")
	}
	return map[string]interface{}{"all": r.All}, nil
}

// cacheStatsArgs converts a *cache.GetCacheStatsRequest. The server returns
// whole-cache figures whatever the entity type, so a filtered request is
// refused.
func cacheStatsArgs(req interface{}) (map[string]interface{}, error) {
	const op = "mcp.cache.GetCacheStats"
	r, ok := req.(*cache.GetCacheStatsRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "request must be a non-nil *cache.GetCacheStatsRequest")
	}
	if r.EntityType != "" {
		return nil, errors.NewUnimplemented(op, "GetCacheStatsRequest has no entity type filter")
	}
	return map[string]interface{}{}, nil
}

func cacheConfigArgs(req interface{}) (map[string]interface{}, error) {
	const op = "mcp.cache.GetCacheConfig"
	if r, ok := req.(*cache.GetCacheConfigRequest); !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "request must be a non-nil *cache.GetCacheConfigRequest")
	}
	return map[string]interface{}{}, nil
}

// cacheConfigUpdateArgs converts a *cache.UpdateCacheConfigRequest, sending
// only the fields that are set. The tool has no cleanup interval argument
// and counts the TTL in whole seconds, so a request it cannot carry
// faithfully is refused.
func cacheConfigUpdateArgs(req interface{}) (map[string]interface{}, error) {
	const op = "mcp.cache.UpdateCacheConfig"
	r, ok := req.(*cache.UpdateCacheConfigRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "request must be a non-nil *cache.UpdateCacheConfigRequest")
	}
	if r.CleanupInterval != nil {
		return nil, errors.NewUnimplemented(op, "UpdateCacheConfigRequest has no cleanup interval field")
	}
	args := map[string]interface{}{}
	if r.L1Size != nil {
		args["l1_size"] = *r.L1Size
	}
	if r.L1TTL != nil {
		if *r.L1TTL < 0 || *r.L1TTL%time.Second != 0 {
			return nil, errors.NewInvalidInput(op, "L1 TTL must be a non-negative whole number of seconds")
		}
		args["l1_ttl_seconds"] = int64(*r.L1TTL / time.Second)
	}
	return args, nil
}

// requireCacheCount refuses a result where one of the named fields is
// missing, not a number or negative. Zero is a valid count, so
// requireResultFields, which refuses zero, does not fit. A key is the Go
// field name where the server's response type has no JSON tags.
func requireCacheCount(names ...string) func(op string, m map[string]interface{}) error {
	return func(op string, m map[string]interface{}) error {
		for _, name := range names {
			if v, ok := m[name].(float64); !ok || v < 0 {
				return errors.New(errors.CodeInternal, op, "tool result has no non-negative "+name)
			}
		}
		return nil
	}
}

// requireCacheBool refuses a result whose named field is missing or not a
// boolean.
func requireCacheBool(op string, m map[string]interface{}, name string) error {
	if _, ok := m[name].(bool); !ok {
		return errors.New(errors.CodeInternal, op, "tool result has no boolean "+name)
	}
	return nil
}

func checkCacheConfig(op string, m map[string]interface{}) error {
	if err := requireCacheCount("l1_size", "l1_ttl_seconds", "cleanup_interval_seconds")(op, m); err != nil {
		return err
	}
	return requireCacheBool(op, m, "enabled")
}

func checkCacheConfigUpdate(op string, m map[string]interface{}) error {
	if err := requireCacheBool(op, m, "Updated"); err != nil {
		return err
	}
	config := nestedResultMap(m, "NewConfig")
	if config == nil {
		return errors.New(errors.CodeInternal, op, "tool result has no NewConfig")
	}
	if err := requireCacheCount("L1Size", "L1TTL", "CleanupInterval")(op, config); err != nil {
		return err
	}
	return requireCacheBool(op, config, "Enabled")
}

func decodeCacheClear(m map[string]interface{}) interface{} {
	return &cache.ClearCacheResponse{EntriesCleared: getResultUint64(m, "EntriesCleared")}
}

func decodeCacheStats(m map[string]interface{}) interface{} {
	return &cache.GetCacheStatsResponse{
		HitRate:   getResultFloat64(m, "HitRate"),
		Size:      getResultUint64(m, "Size"),
		MaxSize:   getResultUint64(m, "MaxSize"),
		Evictions: getResultUint64(m, "Evictions"),
		Hits:      getResultUint64(m, "Hits"),
		Misses:    getResultUint64(m, "Misses"),
	}
}

// decodeCacheConfig reads the config tool's durations as whole seconds.
func decodeCacheConfig(m map[string]interface{}) interface{} {
	return &cache.GetCacheConfigResponse{
		L1Size:          int(getResultInt64(m, "l1_size")),
		L1TTL:           time.Duration(getResultInt64(m, "l1_ttl_seconds")) * time.Second,
		CleanupInterval: time.Duration(getResultInt64(m, "cleanup_interval_seconds")) * time.Second,
		Enabled:         getResultBool(m, "enabled"),
	}
}

// decodeCacheConfigUpdate reads the update tool's durations as nanoseconds:
// unlike the config tool, it returns the server's response type as is.
func decodeCacheConfigUpdate(m map[string]interface{}) interface{} {
	config := nestedResultMap(m, "NewConfig")
	return &cache.UpdateCacheConfigResponse{
		Updated: getResultBool(m, "Updated"),
		NewConfig: &cache.GetCacheConfigResponse{
			L1Size:          int(getResultInt64(config, "L1Size")),
			L1TTL:           time.Duration(getResultInt64(config, "L1TTL")),
			CleanupInterval: time.Duration(getResultInt64(config, "CleanupInterval")),
			Enabled:         getResultBool(config, "Enabled"),
		},
	}
}
