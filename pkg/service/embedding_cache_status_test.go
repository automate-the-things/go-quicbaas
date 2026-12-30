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
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// generatedCacheHit generates one embedding and returns its cache_hit.
func generatedCacheHit(t *testing.T, svc EmbeddingService, text string) bool {
	t.Helper()
	resp, err := svc.GenerateEmbedding(systemTenantCtx(), &GenerateEmbeddingRequest{Text: text})
	require.NoError(t, err)
	return resp.Metadata.CacheHit
}

// TestEmbeddingService_CacheHit_NotTakenFromAnotherCall holds one call inside
// the provider while another call is answered from the cache. The first call
// reached the provider, so it is no hit, whatever the server counted meanwhile.
func TestEmbeddingService_CacheHit_NotTakenFromAnotherCall(t *testing.T) {
	mgr, provider := createTestManager(t, "openai")
	svc := NewEmbeddingService(mgr, newMockEmbeddingLogger())

	reached := make(chan struct{})
	release := make(chan struct{})
	provider.embedFunc = func(ctx context.Context, text string) ([]float32, error) {
		if text == "cold" {
			close(reached)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return []float32{0.1, 0.2, 0.3}, nil
	}

	require.False(t, generatedCacheHit(t, svc, "warm"), "the first call fills the cache")

	type answer struct {
		resp *GenerateEmbeddingResponse
		err  error
	}
	cold := make(chan answer, 1)
	ctx, cancel := context.WithTimeout(systemTenantCtx(), 30*time.Second)
	defer cancel()
	go func() {
		resp, err := svc.GenerateEmbedding(ctx, &GenerateEmbeddingRequest{Text: "cold"})
		cold <- answer{resp, err}
	}()

	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("the cold call did not reach the provider")
	}
	assert.True(t, generatedCacheHit(t, svc, "warm"), "the warm text comes from the cache")
	close(release)

	got := <-cold
	require.NoError(t, got.err)
	assert.False(t, got.resp.Metadata.CacheHit, "a call that reached the provider is no cache hit")
}

// TestEmbeddingService_CacheHit_Parallel runs cached and new texts at the same
// time and checks the answer of every call. Half the workers send new texts;
// all of them together stay under half the cache's capacity, so no new text can
// push the warm entry out.
func TestEmbeddingService_CacheHit_Parallel(t *testing.T) {
	const (
		workers    = 8
		newWorkers = workers / 2
		rounds     = testManagerCacheSize / 2 / newWorkers
	)
	require.Less(t, newWorkers*rounds+1, testManagerCacheSize/2+1, "the distinct texts stay well under the capacity")

	mgr, _ := createTestManager(t, "openai")
	svc := NewEmbeddingService(mgr, newMockEmbeddingLogger())
	require.False(t, generatedCacheHit(t, svc, "warm"))

	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for r := range rounds {
				text, want := "warm", true
				if w%2 == 0 {
					text, want = fmt.Sprintf("new text %d of worker %d", r, w), false
				}
				resp, err := svc.GenerateEmbedding(systemTenantCtx(), &GenerateEmbeddingRequest{Text: text})
				if !assert.NoError(t, err) {
					return
				}
				assert.Equal(t, want, resp.Metadata.CacheHit, "cache_hit of %q", text)
			}
		})
	}
	wg.Wait()
}
