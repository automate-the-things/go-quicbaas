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

//go:build rag

package pipeline_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/rag/adapters"
	"github.com/jeremyhahn/go-quicbaas/pkg/rag/pipeline"
	"github.com/jeremyhahn/go-quicbaas/pkg/rag/ranking"
)

type weightsQueryHandler struct{}

func (weightsQueryHandler) Process(_ context.Context, q string) (*pipeline.ProcessedQuery, error) {
	return &pipeline.ProcessedQuery{Original: q, Cleaned: q, Embedding: []float32{0.1, 0.2}}, nil
}
func (weightsQueryHandler) Close() error { return nil }

// weightsSearcher returns "vector-first", which leads on vector rank but
// shares no term with the query, then "keyword-first", which leads on BM25.
type weightsSearcher struct{}

func (weightsSearcher) Search(context.Context, []float32, pipeline.SearchOptions) ([]pipeline.Result, error) {
	return []pipeline.Result{
		{ID: "vector-first", Content: "unrelated prose about gardens and weather", Score: 0.95},
		{ID: "keyword-first", Content: "token bucket rate limiter refill token bucket", Score: 0.90},
	}, nil
}
func (weightsSearcher) Close() error { return nil }

type weightsContextBuilder struct{}

func (weightsContextBuilder) Build(context.Context, []pipeline.Result, pipeline.ContextOptions) (*pipeline.BuiltContext, error) {
	return &pipeline.BuiltContext{Content: "ctx"}, nil
}
func (weightsContextBuilder) Close() error { return nil }

// TestPipeline_PerQueryWeightsReachFusion queries one pipeline over the real
// hybrid ranker with opposite per-query weights: each order of weights puts
// a different result first, and zero weights keep the ranker's configured
// weights (vector-heavy here).
func TestPipeline_PerQueryWeightsReachFusion(t *testing.T) {
	rcfg := ranking.DefaultConfig()
	rcfg.EnableRerank = false
	rcfg.VectorWeight, rcfg.KeywordWeight = 0.8, 0.2
	ranker, err := adapters.NewRankerAdapter(ranking.NewHybridRanker(rcfg, nil),
		adapters.WithRankerConfig(&adapters.RankerConfig{EnableHybrid: true, VectorWeight: 0.8, KeywordWeight: 0.2}))
	require.NoError(t, err)

	cfg := pipeline.DefaultConfig()
	cfg.EnableMetrics = false
	cfg.EnableCircuitBreaker = false
	p, err := pipeline.NewPipeline(cfg, weightsQueryHandler{}, weightsSearcher{}, ranker, weightsContextBuilder{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	first := func(vw, kw float32) string {
		t.Helper()
		resp, err := p.Query(context.Background(), "token bucket limiter", pipeline.QueryOptions{
			MinScore: 0.5, VectorWeight: vw, KeywordWeight: kw,
		})
		require.NoError(t, err)
		require.NotEmpty(t, resp.Results)
		return resp.Results[0].ID
	}

	assert.Equal(t, "vector-first", first(0.9, 0.1), "vector-heavy weights")
	assert.Equal(t, "keyword-first", first(0.1, 0.9), "keyword-heavy weights")
	assert.Equal(t, "vector-first", first(0, 0), "zero weights keep the configured weights")
}
