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
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cache"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const (
	cacheStatsRoute        = "GET /api/v1/cache/stats"
	cacheClearRoute        = "POST /api/v1/cache/clear"
	cacheConfigRoute       = "GET /api/v1/cache/config"
	cacheUpdateConfigRoute = "PUT /api/v1/cache/config"

	cacheStatsReply  = `{"enabled":true,"l1_size":11,"l1_capacity":22,"l1_hits":33,"l1_misses":44,"l1_hit_rate":0.75,"l1_evictions":55}`
	cacheClearReply  = `{"success":true,"entries_cleared":66}`
	cacheConfigReply = `{"enabled":true,"l1_size":77,"l1_ttl_seconds":88,"cleanup_interval_seconds":99}`
	cacheUpdateReply = `{"success":true,"message":"Cache configuration updated successfully"}`
)

type cacheRecordedRequest struct {
	route string
	body  string
}

// cacheFakeServer answers only the four cache routes the server registers;
// anything else is a 404.
type cacheFakeServer struct {
	mu       sync.Mutex
	status   int
	replies  map[string]string
	requests []cacheRecordedRequest
}

func (f *cacheFakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	route := r.Method + " " + r.URL.Path
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, cacheRecordedRequest{route: route, body: string(body)})
	reply, ok := f.replies[route]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if f.status != 0 {
		http.Error(w, "cache failure", f.status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, reply)
}

func (f *cacheFakeServer) recorded() []cacheRecordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cacheRecordedRequest(nil), f.requests...)
}

// newCacheFake starts a fake server with well-formed replies; overrides
// replaces the reply of the routes it names.
func newCacheFake(t *testing.T, overrides map[string]string) (*cacheFakeServer, *Transport) {
	t.Helper()
	fake := &cacheFakeServer{replies: map[string]string{
		cacheStatsRoute:        cacheStatsReply,
		cacheClearRoute:        cacheClearReply,
		cacheConfigRoute:       cacheConfigReply,
		cacheUpdateConfigRoute: cacheUpdateReply,
	}}
	for route, reply := range overrides {
		fake.replies[route] = reply
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	tr := newTestTransport(t, server)
	t.Cleanup(func() { _ = tr.Close() })
	return fake, tr
}

func cachePtr[T any](v T) *T { return &v }

func cacheCallStats(c cache.Client) (interface{}, error) {
	return c.GetCacheStats(context.Background(), &cache.GetCacheStatsRequest{})
}

func cacheCallClear(c cache.Client) (interface{}, error) {
	return c.ClearCache(context.Background(), &cache.ClearCacheRequest{All: true})
}

func cacheCallConfig(c cache.Client) (interface{}, error) {
	return c.GetCacheConfig(context.Background(), &cache.GetCacheConfigRequest{})
}

func cacheCallUpdate(c cache.Client) (interface{}, error) {
	return c.UpdateCacheConfig(context.Background(), &cache.UpdateCacheConfigRequest{
		L1Size: cachePtr(123),
		L1TTL:  cachePtr(45 * time.Second),
	})
}

func TestCacheHandler_Verbs(t *testing.T) {
	tests := []struct {
		name  string
		call  func(cache.Client) (interface{}, error)
		route string
		body  string
		want  interface{}
	}{
		{
			name:  "GetCacheStats",
			call:  cacheCallStats,
			route: cacheStatsRoute,
			want: &cache.GetCacheStatsResponse{
				HitRate: 0.75, Size: 11, MaxSize: 22, Evictions: 55, Hits: 33, Misses: 44,
			},
		},
		{
			name:  "ClearCache",
			call:  cacheCallClear,
			route: cacheClearRoute,
			want:  &cache.ClearCacheResponse{EntriesCleared: 66},
		},
		{
			name:  "GetCacheConfig",
			call:  cacheCallConfig,
			route: cacheConfigRoute,
			want: &cache.GetCacheConfigResponse{
				L1Size: 77, L1TTL: 88 * time.Second, CleanupInterval: 99 * time.Second, Enabled: true,
			},
		},
		{
			name:  "UpdateCacheConfig",
			call:  cacheCallUpdate,
			route: cacheUpdateConfigRoute,
			body:  `{"l1_size":123,"l1_ttl_seconds":45}`,
			want:  &cache.UpdateCacheConfigResponse{Updated: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, tr := newCacheFake(t, nil)
			got, err := tt.call(cache.NewClient(tr))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("response = %+v, want %+v", got, tt.want)
			}
			want := []cacheRecordedRequest{{route: tt.route, body: tt.body}}
			if reqs := fake.recorded(); !reflect.DeepEqual(reqs, want) {
				t.Errorf("requests = %+v, want %+v", reqs, want)
			}
		})
	}
}

func TestCacheHandler_PresentZeroIsAValue(t *testing.T) {
	_, tr := newCacheFake(t, map[string]string{
		cacheStatsRoute:  `{"enabled":true,"l1_size":0,"l1_capacity":0,"l1_hits":0,"l1_misses":0,"l1_hit_rate":0,"l1_evictions":0}`,
		cacheClearRoute:  `{"success":true,"entries_cleared":0}`,
		cacheConfigRoute: `{"enabled":false,"l1_size":0,"l1_ttl_seconds":0,"cleanup_interval_seconds":0}`,
	})
	c := cache.NewClient(tr)
	tests := []struct {
		name string
		call func(cache.Client) (interface{}, error)
		want interface{}
	}{
		{"GetCacheStats", cacheCallStats, &cache.GetCacheStatsResponse{}},
		{"ClearCache", cacheCallClear, &cache.ClearCacheResponse{}},
		{"GetCacheConfig", cacheCallConfig, &cache.GetCacheConfigResponse{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.call(c)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("response = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCacheHandler_UpdateBodies(t *testing.T) {
	tests := []struct {
		name string
		req  *cache.UpdateCacheConfigRequest
		body string
	}{
		{"only size", &cache.UpdateCacheConfigRequest{L1Size: cachePtr(500)}, `{"l1_size":500}`},
		{"only TTL", &cache.UpdateCacheConfigRequest{L1TTL: cachePtr(2 * time.Minute)}, `{"l1_ttl_seconds":120}`},
		{
			"zero values",
			&cache.UpdateCacheConfigRequest{L1Size: cachePtr(0), L1TTL: cachePtr(time.Duration(0))},
			`{"l1_size":0,"l1_ttl_seconds":0}`,
		},
		{"largest size", &cache.UpdateCacheConfigRequest{L1Size: cachePtr(math.MaxInt32)}, `{"l1_size":2147483647}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, tr := newCacheFake(t, nil)
			resp, err := cache.NewClient(tr).UpdateCacheConfig(context.Background(), tt.req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !resp.Updated || resp.NewConfig != nil {
				t.Errorf("response = %+v, want Updated and no NewConfig", resp)
			}
			want := []cacheRecordedRequest{{route: cacheUpdateConfigRoute, body: tt.body}}
			if reqs := fake.recorded(); !reflect.DeepEqual(reqs, want) {
				t.Errorf("requests = %+v, want %+v", reqs, want)
			}
		})
	}
}

// The client refuses an update that names no field; the transport itself
// sends an empty object and leaves the decision to the server.
func TestCacheHandler_UpdateEmptyRequest(t *testing.T) {
	fake, tr := newCacheFake(t, nil)
	_, err := cache.NewClient(tr).UpdateCacheConfig(context.Background(), &cache.UpdateCacheConfigRequest{})
	if !errors.IsInvalidInput(err) {
		t.Errorf("client error = %v, want InvalidInput", err)
	}
	if reqs := fake.recorded(); len(reqs) != 0 {
		t.Fatalf("client sent %+v, want no request", reqs)
	}

	resp, err := tr.Request(context.Background(), "quicbaas.Cache", "UpdateCacheConfig", &cache.UpdateCacheConfigRequest{})
	if err != nil {
		t.Fatalf("transport error: %v", err)
	}
	if want := (&cache.UpdateCacheConfigResponse{Updated: true}); !reflect.DeepEqual(resp, want) {
		t.Errorf("response = %+v, want %+v", resp, want)
	}
	want := []cacheRecordedRequest{{route: cacheUpdateConfigRoute, body: `{}`}}
	if reqs := fake.recorded(); !reflect.DeepEqual(reqs, want) {
		t.Errorf("requests = %+v, want %+v", reqs, want)
	}
}

func TestCacheHandler_UpdateNotApplied(t *testing.T) {
	_, tr := newCacheFake(t, map[string]string{
		cacheUpdateConfigRoute: `{"success":false,"message":"Cache configuration unchanged"}`,
	})
	got, err := cacheCallUpdate(cache.NewClient(tr))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := (&cache.UpdateCacheConfigResponse{}); !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

func TestCacheHandler_RefusedBeforeHTTP(t *testing.T) {
	ctx := context.Background()
	update := func(req *cache.UpdateCacheConfigRequest) func(*Transport) error {
		return func(tr *Transport) error {
			_, err := cache.NewClient(tr).UpdateCacheConfig(ctx, req)
			return err
		}
	}
	raw := func(method string, req interface{}) func(*Transport) error {
		return func(tr *Transport) error {
			_, err := tr.Request(ctx, "quicbaas.Cache", method, req)
			return err
		}
	}
	tooLarge := int64(math.MaxInt32) + 1
	tooSmall := int64(math.MinInt32) - 1

	tests := []struct {
		name string
		call func(*Transport) error
		code errors.ErrorCode
	}{
		{"stats entity type", func(tr *Transport) error {
			_, err := cache.NewClient(tr).GetCacheStats(ctx, &cache.GetCacheStatsRequest{EntityType: "project"})
			return err
		}, errors.CodeUnimplemented},
		{"clear entity type", func(tr *Transport) error {
			_, err := cache.NewClient(tr).ClearCache(ctx, &cache.ClearCacheRequest{EntityType: "project"})
			return err
		}, errors.CodeUnimplemented},
		{"clear entity type with all", func(tr *Transport) error {
			_, err := cache.NewClient(tr).ClearCache(ctx, &cache.ClearCacheRequest{EntityType: "project", All: true})
			return err
		}, errors.CodeUnimplemented},
		{
			"cleanup interval",
			update(&cache.UpdateCacheConfigRequest{L1Size: cachePtr(1), CleanupInterval: cachePtr(time.Minute)}),
			errors.CodeUnimplemented,
		},
		{"sub-second TTL", update(&cache.UpdateCacheConfigRequest{L1TTL: cachePtr(500 * time.Millisecond)}), errors.CodeInvalidInput},
		{"fractional TTL", update(&cache.UpdateCacheConfigRequest{L1TTL: cachePtr(1500 * time.Millisecond)}), errors.CodeInvalidInput},
		{"size above int32", update(&cache.UpdateCacheConfigRequest{L1Size: cachePtr(int(tooLarge))}), errors.CodeInvalidInput},
		{
			"size below int32",
			raw("UpdateCacheConfig", &cache.UpdateCacheConfigRequest{L1Size: cachePtr(int(tooSmall))}),
			errors.CodeInvalidInput,
		},
		{"stats nil request", raw("GetCacheStats", nil), errors.CodeInvalidInput},
		{"clear typed nil request", raw("ClearCache", (*cache.ClearCacheRequest)(nil)), errors.CodeInvalidInput},
		{"config other type", raw("GetCacheConfig", map[string]interface{}{}), errors.CodeInvalidInput},
		{"update other type", raw("UpdateCacheConfig", &cache.GetCacheConfigRequest{}), errors.CodeInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, tr := newCacheFake(t, nil)
			err := tt.call(tr)
			if err == nil {
				t.Fatal("expected an error")
			}
			if code := errors.Code(err); code != tt.code {
				t.Errorf("code = %v, want %v (%v)", code, tt.code, err)
			}
			if reqs := fake.recorded(); len(reqs) != 0 {
				t.Errorf("server recorded %+v, want no request", reqs)
			}
		})
	}
}

func TestCacheHandler_InvalidReplies(t *testing.T) {
	tests := []struct {
		name  string
		call  func(cache.Client) (interface{}, error)
		route string
		reply string
	}{
		{
			"stats without evictions", cacheCallStats, cacheStatsRoute,
			`{"enabled":true,"l1_size":11,"l1_capacity":22,"l1_hits":33,"l1_misses":44,"l1_hit_rate":0.75}`,
		},
		{
			"stats without hit rate", cacheCallStats, cacheStatsRoute,
			`{"enabled":true,"l1_size":11,"l1_capacity":22,"l1_hits":33,"l1_misses":44,"l1_evictions":55}`,
		},
		{"clear without count", cacheCallClear, cacheClearRoute, `{"success":true}`},
		{
			"config without enabled", cacheCallConfig, cacheConfigRoute,
			`{"l1_size":77,"l1_ttl_seconds":88,"cleanup_interval_seconds":99}`,
		},
		{
			"config without TTL", cacheCallConfig, cacheConfigRoute,
			`{"enabled":true,"l1_size":77,"cleanup_interval_seconds":99}`,
		},
		{"update without success", cacheCallUpdate, cacheUpdateConfigRoute, `{"message":"ok"}`},
		{"empty reply", cacheCallStats, cacheStatsRoute, ``},
		{
			"stats negative count", cacheCallStats, cacheStatsRoute,
			`{"enabled":true,"l1_size":11,"l1_capacity":22,"l1_hits":-33,"l1_misses":44,"l1_hit_rate":0.75,"l1_evictions":55}`,
		},
		{"clear negative count", cacheCallClear, cacheClearRoute, `{"success":true,"entries_cleared":-1}`},
		{
			"config negative size", cacheCallConfig, cacheConfigRoute,
			`{"enabled":true,"l1_size":-77,"l1_ttl_seconds":88,"cleanup_interval_seconds":99}`,
		},
		{
			"config TTL beyond a duration", cacheCallConfig, cacheConfigRoute,
			`{"enabled":true,"l1_size":77,"l1_ttl_seconds":9223372036854775807,"cleanup_interval_seconds":99}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, tr := newCacheFake(t, map[string]string{tt.route: tt.reply})
			_, err := tt.call(cache.NewClient(tr))
			if err == nil {
				t.Fatal("expected an error")
			}
			if code := errors.Code(err); code != errors.CodeInternal {
				t.Errorf("code = %v, want Internal (%v)", code, err)
			}
			if reqs := fake.recorded(); len(reqs) != 1 || reqs[0].route != tt.route {
				t.Errorf("requests = %+v, want one %s", reqs, tt.route)
			}
		})
	}
}

func TestCacheHandler_ServerError(t *testing.T) {
	calls := map[string]struct {
		call  func(cache.Client) (interface{}, error)
		route string
	}{
		"GetCacheStats":     {cacheCallStats, cacheStatsRoute},
		"ClearCache":        {cacheCallClear, cacheClearRoute},
		"GetCacheConfig":    {cacheCallConfig, cacheConfigRoute},
		"UpdateCacheConfig": {cacheCallUpdate, cacheUpdateConfigRoute},
	}
	for name, tt := range calls {
		t.Run(name, func(t *testing.T) {
			fake, tr := newCacheFake(t, nil)
			fake.status = http.StatusInternalServerError
			if _, err := tt.call(cache.NewClient(tr)); err == nil {
				t.Fatal("expected the server's 500 as an error")
			}
			reqs := fake.recorded()
			if len(reqs) == 0 || reqs[0].route != tt.route {
				t.Errorf("requests = %+v, want %s", reqs, tt.route)
			}
		})
	}
}

// Method names outside the client's four keep the generic mapping and its
// untyped reply.
func TestCacheHandler_OtherMethodsStayGeneric(t *testing.T) {
	tests := []struct {
		method string
		route  string
		field  string
		want   float64
	}{
		{"GetStats", cacheStatsRoute, "l1_size", 11},
		{"Clear", cacheClearRoute, "entries_cleared", 66},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			fake, tr := newCacheFake(t, nil)
			resp, err := tr.Request(context.Background(), "quicbaas.Cache", tt.method, map[string]interface{}{})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			reply, ok := resp.(map[string]interface{})
			if !ok {
				t.Fatalf("response type = %T, want a map", resp)
			}
			if reply[tt.field] != tt.want {
				t.Errorf("%s = %v, want %v", tt.field, reply[tt.field], tt.want)
			}
			if reqs := fake.recorded(); len(reqs) != 1 || reqs[0].route != tt.route {
				t.Errorf("requests = %+v, want one %s", reqs, tt.route)
			}
		})
	}
}
