//go:build mcp && rag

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

package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/rag/ragservice"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// indexQueryBackends serves ragservice.Query from what the MCP indexers
// upserted: every stored vector is a hit, with the metadata it was stored with.
type indexQueryBackends struct {
	mu       sync.Mutex
	metadata []map[string]interface{}
}

func (b *indexQueryBackends) Ollama() service.OllamaService {
	return &mocks.MockOllamaService{
		EmbedFunc: func(context.Context, *service.OllamaEmbedRequest) (*service.OllamaEmbedResponse, error) {
			return &service.OllamaEmbedResponse{Embedding: []float32{0.1, 0.2}}, nil
		},
	}
}

func (b *indexQueryBackends) Vector() service.VectorService {
	return &mockVectorService{
		upsertVectorFunc: func(_ context.Context, req *service.UpsertVectorRequest) (*service.UpsertVectorResponse, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.metadata = append(b.metadata, req.Metadata)
			return &service.UpsertVectorResponse{}, nil
		},
		getNamespaceInfoFunc: func(context.Context, *service.GetNamespaceInfoRequest) (*service.GetNamespaceInfoResponse, error) {
			return &service.GetNamespaceInfoResponse{DistanceMetric: "cosine"}, nil
		},
		searchSimilarFunc: func(context.Context, *service.SearchSimilarRequest) (*service.SearchSimilarResponse, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			out := make([]*service.VectorSearchResult, len(b.metadata))
			for i, m := range b.metadata {
				out[i] = &service.VectorSearchResult{ID: uint64(i + 1), Distance: 0.05, Metadata: m}
			}
			return &service.SearchSimilarResponse{Results: out}, nil
		},
	}
}

// TestRAGIndex_QueryReturnsPassageText indexes a file and a project through
// the MCP indexing tools, then queries through the shared query service and
// asserts the assembled context carries the passage text, past the 500-byte
// chunk_text preview.
func TestRAGIndex_QueryReturnsPassageText(t *testing.T) {
	root := t.TempDir()
	tail := "passagetailmarker"
	body := "package rag\n\n// " + strings.Repeat("filler ", 120) + tail + "\n"
	file := filepath.Join(root, "a.go")
	require.NoError(t, os.WriteFile(file, []byte(body), 0o644))

	for name, index := range map[string]func(*ToolRegistry) (interface{}, error){
		"file":    func(reg *ToolRegistry) (interface{}, error) { return indexFile(reg, file) },
		"project": func(reg *ToolRegistry) (interface{}, error) { return indexProject(reg, root, "*.go") },
	} {
		t.Run(name, func(t *testing.T) {
			b := &indexQueryBackends{}
			reg := newRAGIndexFullRegistry(t, &mockEmbeddingService{}, b.Vector())
			reg.SetRAGIngestRoot(root)
			_, err := index(reg)
			require.NoError(t, err)
			require.NotEmpty(t, b.metadata)

			resp, err := ragservice.Query(context.Background(), b, ragservice.QueryRequest{
				Query: "rag", Namespace: "ns", MinScore: 0, MinScoreSet: true,
			})
			require.NoError(t, err)
			assert.Positive(t, resp.ResultCount)
			assert.Contains(t, resp.Context, "package rag")
			assert.Contains(t, resp.Context, tail, "the passage is cut to the chunk_text preview")
		})
	}
}
