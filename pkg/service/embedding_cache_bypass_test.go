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
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bypassFixture is a service over a real manager with a cache, and the number
// of calls that reached its provider.
type bypassFixture struct {
	svc   EmbeddingService
	stats func() (size int, hits, misses uint64)
	calls atomic.Int64
}

func newBypassFixture(t *testing.T) *bypassFixture {
	t.Helper()
	mgr, provider := createTestManager(t, "openai")
	f := &bypassFixture{svc: NewEmbeddingService(mgr, newMockEmbeddingLogger())}
	f.stats = func() (int, uint64, uint64) {
		st := mgr.GetStats()
		return st.CacheSize, st.CacheHits, st.CacheMisses
	}
	// Every call gets a vector of its own, so a cached answer is told apart.
	provider.embedFunc = func(context.Context, string) ([]float32, error) {
		return []float32{float32(f.calls.Add(1))}, nil
	}
	provider.embedBatchFunc = func(_ context.Context, texts []string) ([][]float32, error) {
		out := make([][]float32, len(texts))
		for i := range texts {
			out[i] = []float32{float32(f.calls.Add(1))}
		}
		return out, nil
	}
	return f
}

func (f *bypassFixture) generate(ctx context.Context, provider EmbeddingProvider, bypass bool) (*GenerateEmbeddingResponse, error) {
	return f.svc.GenerateEmbedding(ctx, &GenerateEmbeddingRequest{Text: "text", Provider: provider, CacheBypass: bypass})
}

func (f *bypassFixture) batch(ctx context.Context, provider EmbeddingProvider, bypass bool) (*BatchGenerateEmbeddingsResponse, error) {
	return f.svc.BatchGenerateEmbeddings(ctx, &BatchGenerateEmbeddingsRequest{
		Items:       []*BatchEmbeddingItem{{ID: "1", Text: "text"}},
		Provider:    provider,
		CacheBypass: bypass,
	})
}

func TestEmbeddingService_CacheBypass_ReachesProviderAndLeavesCache(t *testing.T) {
	f := newBypassFixture(t)
	ctx := systemTenantCtx()

	// Nothing is written to an empty cache.
	size, hits, misses := f.stats()
	resp, err := f.generate(ctx, "", true)
	require.NoError(t, err)
	assert.Equal(t, []float32{1}, resp.Embedding)
	assert.False(t, resp.Metadata.CacheHit)
	assert.Positive(t, resp.Metadata.Dimensions)
	gotSize, gotHits, gotMisses := f.stats()
	assert.Equal(t, size, gotSize, "the bypassed call wrote no entry")
	assert.Equal(t, hits, gotHits)
	assert.Equal(t, misses, gotMisses, "the bypassed call did not read the cache")

	// Nothing is read from a warm cache, and its entry stays.
	resp, err = f.generate(ctx, "", false)
	require.NoError(t, err)
	assert.Equal(t, []float32{2}, resp.Embedding)
	size, hits, misses = f.stats()
	require.Equal(t, 1, size)

	resp, err = f.generate(ctx, "", true)
	require.NoError(t, err)
	assert.Equal(t, []float32{3}, resp.Embedding, "the bypassed call reached the provider")
	assert.False(t, resp.Metadata.CacheHit)
	batch, err := f.batch(ctx, "", true)
	require.NoError(t, err)
	assert.Equal(t, []float32{4}, batch.Results[0].Embedding, "the bypassed batch reached the provider")

	gotSize, gotHits, gotMisses = f.stats()
	assert.Equal(t, size, gotSize)
	assert.Equal(t, hits, gotHits)
	assert.Equal(t, misses, gotMisses)

	resp, err = f.generate(ctx, "", false)
	require.NoError(t, err)
	assert.Equal(t, []float32{2}, resp.Embedding, "the cached entry is the one from before")
	assert.True(t, resp.Metadata.CacheHit)
}

// directPaths are the requests that reach a provider without the manager.
var directPaths = []struct {
	name     string
	provider EmbeddingProvider
	bypass   bool
}{
	{"cache bypass", "", true},
	{"named provider", "openai", false},
	{"named provider and cache bypass", "openai", true},
}

func TestEmbeddingService_DirectPaths_NeedTenant(t *testing.T) {
	for _, tc := range directPaths {
		t.Run(tc.name, func(t *testing.T) {
			f := newBypassFixture(t)

			_, err := f.generate(context.Background(), tc.provider, tc.bypass)
			assert.Error(t, err, "a call without a tenant is refused")
			_, err = f.batch(context.Background(), tc.provider, tc.bypass)
			assert.Error(t, err, "a batch without a tenant is refused")
			assert.Zero(t, f.calls.Load(), "a refused call does not reach the provider")

			_, err = f.generate(systemTenantCtx(), tc.provider, tc.bypass)
			require.NoError(t, err)
			_, err = f.batch(systemTenantCtx(), tc.provider, tc.bypass)
			require.NoError(t, err)
			assert.EqualValues(t, 2, f.calls.Load())
		})
	}
}

func TestEmbeddingService_DirectPaths_RefuseDisabledProvider(t *testing.T) {
	for _, tc := range directPaths {
		t.Run(tc.name, func(t *testing.T) {
			f := newBypassFixture(t)
			ctx := systemTenantCtx()
			_, err := f.svc.SetProviderStatus(ctx, &SetProviderStatusRequest{Name: "openai", Enabled: false})
			require.NoError(t, err)

			_, err = f.generate(ctx, tc.provider, tc.bypass)
			var disabled *ProviderDisabledError
			require.ErrorAs(t, err, &disabled)
			assert.Equal(t, "openai", disabled.Provider)

			_, err = f.batch(ctx, tc.provider, tc.bypass)
			disabled = nil
			require.ErrorAs(t, err, &disabled)
			assert.Equal(t, "openai", disabled.Provider)
			assert.Zero(t, f.calls.Load(), "a refused call does not reach the provider")
		})
	}
}
