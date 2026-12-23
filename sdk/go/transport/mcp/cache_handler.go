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

// cache_handler.go adapts the cache client's ClearCache verb to the
// quicbaas_cache_clear MCP tool and decodes its result into the
// *cache.ClearCacheResponse the SDK client type-asserts on. The other cache
// verbs keep the generic path.

package mcp

import (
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

// cacheVerbs are the cache methods whose result needs the client type.
// Keep in sync with pkg/api/mcp/tools.go (executeCacheClear).
var cacheVerbs = map[string]toolVerb{
	"ClearCache": {
		tool:   "quicbaas_cache_clear",
		args:   cacheClearArgs,
		check:  requireCacheCount("EntriesCleared"),
		decode: decodeCacheClear,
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

// requireCacheCount refuses a result whose count field is missing, not a
// number or negative. Zero is a valid count, so requireResultFields, which
// refuses zero, does not fit. The key is the Go field name because the
// server's response type has no JSON tags.
func requireCacheCount(name string) func(op string, m map[string]interface{}) error {
	return func(op string, m map[string]interface{}) error {
		if v, ok := m[name].(float64); !ok || v < 0 {
			return errors.New(errors.CodeInternal, op, "tool result has no non-negative "+name)
		}
		return nil
	}
}

func decodeCacheClear(m map[string]interface{}) interface{} {
	return &cache.ClearCacheResponse{EntriesCleared: getResultUint64(m, "EntriesCleared")}
}
