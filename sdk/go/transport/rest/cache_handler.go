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

package rest

import (
	"context"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cache"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// isCacheService reports whether the service name is the Cache service.
func isCacheService(service string) bool {
	svc := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		svc = service[idx+1:]
	}
	return svc == "Cache"
}

type cacheMethodHandler func(t *Transport, ctx context.Context, req interface{}) (interface{}, error)

// cacheMethods dispatches the cache client's methods onto the /api/v1/cache
// routes. A Cache method outside this map keeps the generic endpoint mapping.
var cacheMethods = map[string]cacheMethodHandler{
	"GetCacheStats":     (*Transport).handleCacheGetStats,
	"ClearCache":        (*Transport).handleCacheClear,
	"GetCacheConfig":    (*Transport).handleCacheGetConfig,
	"UpdateCacheConfig": (*Transport).handleCacheUpdateConfig,
}

// Wire shapes of the /api/v1/cache routes (pkg/api/rest/handlers_cache.go).
// Replies decode through pointers, so an absent field is told from a zero.
type (
	cacheStatsWireResponse struct {
		L1Size      *int64   `json:"l1_size"`
		L1Capacity  *int64   `json:"l1_capacity"`
		L1Hits      *int64   `json:"l1_hits"`
		L1Misses    *int64   `json:"l1_misses"`
		L1HitRate   *float64 `json:"l1_hit_rate"`
		L1Evictions *int64   `json:"l1_evictions"`
	}
	cacheClearWireResponse struct {
		EntriesCleared *int64 `json:"entries_cleared"`
	}
	cacheConfigWireResponse struct {
		Enabled                *bool  `json:"enabled"`
		L1Size                 *int32 `json:"l1_size"`
		L1TTLSeconds           *int64 `json:"l1_ttl_seconds"`
		CleanupIntervalSeconds *int64 `json:"cleanup_interval_seconds"`
	}
	cacheUpdateConfigWireRequest struct {
		L1Size       *int32 `json:"l1_size,omitempty"`
		L1TTLSeconds *int64 `json:"l1_ttl_seconds,omitempty"`
	}
	cacheUpdateConfigWireResponse struct {
		Success *bool `json:"success"`
	}
)

// cacheRequest asserts the SDK request type of a method.
func cacheRequest[T any](op string, req interface{}) (*T, error) {
	r, ok := req.(*T)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "invalid request type")
	}
	return r, nil
}

func (t *Transport) handleCacheGetStats(ctx context.Context, req interface{}) (interface{}, error) {
	const op = "rest.cache.GetCacheStats"
	r, err := cacheRequest[cache.GetCacheStatsRequest](op, req)
	if err != nil {
		return nil, err
	}
	if r.EntityType != "" {
		return nil, errors.NewUnimplemented(op, "the cache stats route has no entity type filter")
	}
	var wire cacheStatsWireResponse
	if err := t.doJSONRequest(ctx, http.MethodGet, "/api/v1/cache/stats", nil, &wire); err != nil {
		return nil, err
	}
	if wire.L1HitRate == nil {
		return nil, cacheMissingField(op, "l1_hit_rate")
	}
	resp := &cache.GetCacheStatsResponse{HitRate: *wire.L1HitRate}
	for _, count := range []struct {
		field string
		value *int64
		out   *uint64
	}{
		{"l1_size", wire.L1Size, &resp.Size},
		{"l1_capacity", wire.L1Capacity, &resp.MaxSize},
		{"l1_evictions", wire.L1Evictions, &resp.Evictions},
		{"l1_hits", wire.L1Hits, &resp.Hits},
		{"l1_misses", wire.L1Misses, &resp.Misses},
	} {
		if *count.out, err = cacheCount(op, count.field, count.value); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// handleCacheClear serves only a clear of every entry: the route reads no
// body and clears the whole cache.
func (t *Transport) handleCacheClear(ctx context.Context, req interface{}) (interface{}, error) {
	const op = "rest.cache.ClearCache"
	r, err := cacheRequest[cache.ClearCacheRequest](op, req)
	if err != nil {
		return nil, err
	}
	if r.EntityType != "" {
		return nil, errors.NewUnimplemented(op, "the cache clear route has no entity type filter")
	}
	var wire cacheClearWireResponse
	if err := t.doJSONRequest(ctx, http.MethodPost, "/api/v1/cache/clear", nil, &wire); err != nil {
		return nil, err
	}
	cleared, err := cacheCount(op, "entries_cleared", wire.EntriesCleared)
	if err != nil {
		return nil, err
	}
	return &cache.ClearCacheResponse{EntriesCleared: cleared}, nil
}

func (t *Transport) handleCacheGetConfig(ctx context.Context, req interface{}) (interface{}, error) {
	const op = "rest.cache.GetCacheConfig"
	if _, err := cacheRequest[cache.GetCacheConfigRequest](op, req); err != nil {
		return nil, err
	}
	var wire cacheConfigWireResponse
	if err := t.doJSONRequest(ctx, http.MethodGet, "/api/v1/cache/config", nil, &wire); err != nil {
		return nil, err
	}
	if wire.Enabled == nil {
		return nil, cacheMissingField(op, "enabled")
	}
	if wire.L1Size == nil {
		return nil, cacheMissingField(op, "l1_size")
	}
	if *wire.L1Size < 0 {
		return nil, errors.NewInternal(op, "server returned a negative l1_size")
	}
	ttl, err := cacheSeconds(op, "l1_ttl_seconds", wire.L1TTLSeconds)
	if err != nil {
		return nil, err
	}
	cleanup, err := cacheSeconds(op, "cleanup_interval_seconds", wire.CleanupIntervalSeconds)
	if err != nil {
		return nil, err
	}
	return &cache.GetCacheConfigResponse{
		L1Size:          int(*wire.L1Size),
		L1TTL:           ttl,
		CleanupInterval: cleanup,
		Enabled:         *wire.Enabled,
	}, nil
}

// handleCacheUpdateConfig carries the L1 size and TTL. The route has no
// cleanup interval and counts the TTL in whole seconds, so a request it
// cannot carry faithfully is refused. A nil field is left out of the body; a
// zero is sent, and the server decides. The reply holds no configuration, so
// NewConfig stays nil.
func (t *Transport) handleCacheUpdateConfig(ctx context.Context, req interface{}) (interface{}, error) {
	const op = "rest.cache.UpdateCacheConfig"
	r, err := cacheRequest[cache.UpdateCacheConfigRequest](op, req)
	if err != nil {
		return nil, err
	}
	if r.CleanupInterval != nil {
		return nil, errors.NewUnimplemented(op, "the cache config route has no cleanup interval field")
	}
	body := &cacheUpdateConfigWireRequest{}
	if r.L1Size != nil {
		if int64(*r.L1Size) < math.MinInt32 || int64(*r.L1Size) > math.MaxInt32 {
			return nil, errors.NewInvalidInput(op, "L1 size must fit a 32-bit integer")
		}
		size := int32(*r.L1Size)
		body.L1Size = &size
	}
	if r.L1TTL != nil {
		if *r.L1TTL%time.Second != 0 {
			return nil, errors.NewInvalidInput(op, "L1 TTL must be a whole number of seconds")
		}
		seconds := int64(*r.L1TTL / time.Second)
		body.L1TTLSeconds = &seconds
	}
	var wire cacheUpdateConfigWireResponse
	if err := t.doJSONRequest(ctx, http.MethodPut, "/api/v1/cache/config", body, &wire); err != nil {
		return nil, err
	}
	if wire.Success == nil {
		return nil, cacheMissingField(op, "success")
	}
	return &cache.UpdateCacheConfigResponse{Updated: *wire.Success}, nil
}

func cacheMissingField(op, field string) error {
	return errors.NewInternal(op, "server reply has no "+field)
}

// cacheCount converts a reply counter, refusing an absent or negative one.
func cacheCount(op, field string, v *int64) (uint64, error) {
	if v == nil {
		return 0, cacheMissingField(op, field)
	}
	if *v < 0 {
		return 0, errors.NewInternal(op, "server returned a negative "+field)
	}
	return uint64(*v), nil
}

// cacheSeconds converts a reply's seconds, refusing an absent or negative
// value and one a time.Duration cannot hold.
func cacheSeconds(op, field string, v *int64) (time.Duration, error) {
	seconds, err := cacheCount(op, field, v)
	if err != nil {
		return 0, err
	}
	if seconds > uint64(math.MaxInt64/time.Second) {
		return 0, errors.NewInternal(op, "server returned an out-of-range "+field)
	}
	return time.Duration(seconds) * time.Second, nil
}
