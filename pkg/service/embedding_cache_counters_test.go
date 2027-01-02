//go:build vector && qrdb_vector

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

package service

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/metrics"
)

// embeddingCacheCounters returns the values of the two cache counters of the
// embedding service.
func embeddingCacheCounters(t *testing.T) (hits, misses float64) {
	t.Helper()
	families, err := metrics.Registry().Gather()
	require.NoError(t, err)
	var foundHits, foundMisses bool
	for _, family := range families {
		switch family.GetName() {
		case "quicbaas_embeddings_cache_hits_total":
			foundHits = true
			hits = family.GetMetric()[0].GetCounter().GetValue()
		case "quicbaas_embeddings_cache_misses_total":
			foundMisses = true
			misses = family.GetMetric()[0].GetCounter().GetValue()
		}
	}
	require.True(t, foundHits && foundMisses, "both cache counters are registered")
	return hits, misses
}

// requireCountersUnchanged generates through call and checks that neither cache
// counter moved.
func requireCountersUnchanged(t *testing.T, call func()) {
	t.Helper()
	hits, misses := embeddingCacheCounters(t)
	call()
	gotHits, gotMisses := embeddingCacheCounters(t)
	assert.Equal(t, hits, gotHits, "cache hits counter")
	assert.Equal(t, misses, gotMisses, "cache misses counter")
}

// mainMethodsManager offers only the method set of interfaces.EmbeddingManager,
// so it cannot report the cache status of a call.
type mainMethodsManager struct {
	interfaces.EmbeddingManager
}

// embedCountingProvider counts the calls that reach its provider.
type embedCountingProvider struct {
	mu    sync.Mutex
	texts []string
}

func (c *embedCountingProvider) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

func (c *embedCountingProvider) record(_ context.Context, text string) ([]float32, error) {
	c.mu.Lock()
	c.texts = append(c.texts, text)
	c.mu.Unlock()
	return []float32{float32(len(text)), 1, 2}, nil
}

func generateText(t *testing.T, svc EmbeddingService, ctx context.Context, req *GenerateEmbeddingRequest) *GenerateEmbeddingResponse {
	t.Helper()
	resp, err := svc.GenerateEmbedding(ctx, req)
	require.NoError(t, err)
	return resp
}

// TestEmbeddingService_CacheCounters_CountOnlyCallsThatAskedTheCache: a call
// that did not ask the cache, or whose answer is unknown, is neither a hit nor
// a miss.
func TestEmbeddingService_CacheCounters_CountOnlyCallsThatAskedTheCache(t *testing.T) {
	ctx := systemTenantCtx()

	t.Run("cache_bypass", func(t *testing.T) {
		mgr, _ := createTestManager(t, "openai")
		svc := NewEmbeddingService(mgr, newMockEmbeddingLogger())
		requireCountersUnchanged(t, func() {
			for range 2 {
				resp := generateText(t, svc, ctx, &GenerateEmbeddingRequest{Text: "text", CacheBypass: true})
				assert.False(t, resp.Metadata.CacheHit)
			}
		})
	})

	t.Run("routed to a named provider", func(t *testing.T) {
		mgr, _ := createTestManager(t, "openai")
		svc := NewEmbeddingService(mgr, newMockEmbeddingLogger())
		requireCountersUnchanged(t, func() {
			for range 2 {
				resp := generateText(t, svc, ctx, &GenerateEmbeddingRequest{Text: "text", Provider: "openai"})
				assert.False(t, resp.Metadata.CacheHit)
			}
		})
	})

	t.Run("cache switched off", func(t *testing.T) {
		mgr, _ := createTestManagerWithoutCache(t, "openai")
		svc := NewEmbeddingService(mgr, newMockEmbeddingLogger())
		requireCountersUnchanged(t, func() {
			for range 2 {
				resp := generateText(t, svc, ctx, &GenerateEmbeddingRequest{Text: "text"})
				assert.False(t, resp.Metadata.CacheHit)
			}
		})
	})

	t.Run("status unknown", func(t *testing.T) {
		mgr, provider := createTestManager(t, "openai")
		counting := &embedCountingProvider{}
		provider.embedFunc = counting.record
		svc := NewEmbeddingService(mainMethodsManager{mgr}, newMockEmbeddingLogger())
		requireCountersUnchanged(t, func() {
			for range 2 {
				resp := generateText(t, svc, ctx, &GenerateEmbeddingRequest{Text: "text"})
				assert.False(t, resp.Metadata.CacheHit, "an unknown status is reported as no hit")
				assert.Equal(t, []float32{4, 1, 2}, resp.Embedding, "the manager serves the call through Embed")
			}
		})
		assert.Equal(t, []string{"text"}, counting.seen(), "the second call came from the cache, unreported")
	})
}

// TestEmbeddingService_CacheCounters_AgreeWithCacheStats: for a mix of calls,
// the two counters move as the cache's own statistics do.
func TestEmbeddingService_CacheCounters_AgreeWithCacheStats(t *testing.T) {
	ctx := systemTenantCtx()
	mgr, _ := createTestManager(t, "openai")
	svc := NewEmbeddingService(mgr, newMockEmbeddingLogger())

	stats := func() (float64, float64) {
		resp, err := svc.GetCacheStats(ctx, &GetEmbeddingCacheStatsRequest{})
		require.NoError(t, err)
		return float64(resp.Hits), float64(resp.Misses)
	}
	statHits, statMisses := stats()
	counterHits, counterMisses := embeddingCacheCounters(t)

	for _, req := range []*GenerateEmbeddingRequest{
		{Text: "a"},                     // miss
		{Text: "a"},                     // hit
		{Text: "a", CacheBypass: true},  // not asked
		{Text: "b"},                     // miss
		{Text: "a", Provider: "openai"}, // not asked
		{Text: "b"},                     // hit
		{Text: "a"},                     // hit
		{Text: "c", CacheBypass: true},  // not asked
		{Text: "c", Provider: "openai"}, // not asked
		{Text: "c"},                     // miss
	} {
		generateText(t, svc, ctx, req)
	}

	gotStatHits, gotStatMisses := stats()
	gotCounterHits, gotCounterMisses := embeddingCacheCounters(t)
	assert.Equal(t, 3.0, gotStatHits-statHits, "hits in the cache statistics")
	assert.Equal(t, 3.0, gotStatMisses-statMisses, "misses in the cache statistics")
	assert.Equal(t, gotStatHits-statHits, gotCounterHits-counterHits, "the hits counter agrees with the statistics")
	assert.Equal(t, gotStatMisses-statMisses, gotCounterMisses-counterMisses, "the misses counter agrees with the statistics")
}

// TestEmbeddingService_CacheIsPerTenant: through the service, one tenant's
// entry never answers another tenant, and the provider gets the caller's text.
func TestEmbeddingService_CacheIsPerTenant(t *testing.T) {
	mgr, provider := createTestManager(t, "openai")
	counting := &embedCountingProvider{}
	provider.embedFunc = counting.record
	svc := NewEmbeddingService(mgr, newMockEmbeddingLogger())

	acme := tenantctx.WithTenant(context.Background(), "acme")
	globex := tenantctx.WithTenant(context.Background(), "globex")
	assert.False(t, generateText(t, svc, acme, &GenerateEmbeddingRequest{Text: "hello"}).Metadata.CacheHit)
	assert.False(t, generateText(t, svc, globex, &GenerateEmbeddingRequest{Text: "hello"}).Metadata.CacheHit)
	assert.True(t, generateText(t, svc, acme, &GenerateEmbeddingRequest{Text: "hello"}).Metadata.CacheHit)
	assert.False(t, generateText(t, svc, systemTenantCtx(), &GenerateEmbeddingRequest{Text: "hello"}).Metadata.CacheHit)
	assert.Equal(t, []string{"hello", "hello", "hello"}, counting.seen())
}
