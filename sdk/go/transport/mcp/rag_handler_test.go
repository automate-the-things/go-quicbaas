//go:build mcp && rag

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

package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	// pkg/api/mcp imports this package for the MCP wire error codes, so
	// only an external test package may import it back.
	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rag"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// ragOverMCP serves the real quicbaas_rag_* tools of the server's tool
// registry on an MCP server, over a vector search that returns two cosine
// hits of similarity 0.9 and 0.5, and returns the public RAG client on the
// SDK MCP transport.
func ragOverMCP(t *testing.T) rag.Client {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	qb := testutil.NewMockQuicBaaS()
	qb.OllamaService = &mocks.MockOllamaService{
		EmbedFunc: func(context.Context, *service.OllamaEmbedRequest) (*service.OllamaEmbedResponse, error) {
			return &service.OllamaEmbedResponse{Embedding: []float32{0.1, 0.2}}, nil
		},
	}
	qb.VectorService = &mocks.MockVectorService{
		GetNamespaceInfoFunc: func(context.Context, *service.GetNamespaceInfoRequest) (*service.GetNamespaceInfoResponse, error) {
			return &service.GetNamespaceInfoResponse{DistanceMetric: "COSINE"}, nil
		},
		SearchSimilarFunc: func(context.Context, *service.SearchSimilarRequest) (*service.SearchSimilarResponse, error) {
			return &service.SearchSimilarResponse{Results: []*service.VectorSearchResult{
				{ID: 1, Distance: 0.1, Score: 0.9, Metadata: map[string]interface{}{
					"content": "the close chunk", "file_path": "close.go", "start_line": 3, "end_line": 9,
				}},
				{ID: 2, Distance: 0.5, Score: 0.5, Metadata: map[string]interface{}{
					"content": "the far chunk", "file_path": "far.go", "start_line": 1, "end_line": 4,
				}},
			}}, nil
		},
	}
	registry := mcpapi.NewToolRegistry(qb, log)

	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	for _, tool := range []string{"quicbaas_rag_query", "quicbaas_rag_build_context"} {
		srv.AddTool(mcpgo.NewTool(tool),
			func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				result, err := registry.ExecuteTool(ctx, req.Params.Name, req.GetArguments())
				if err != nil {
					return mcpgo.NewToolResultError(err.Error()), nil
				}
				raw, err := json.Marshal(result)
				if err != nil {
					return mcpgo.NewToolResultError(err.Error()), nil
				}
				return mcpgo.NewToolResultText(string(raw)), nil
			})
	}
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)

	tr, err := mcp.New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return rag.NewClient(tr)
}

// TestRAGClient_MCPMinScoreReachesTheSearch drives Client.RAG().Query over
// MCP into the server's quicbaas_rag_query tool over hits of similarity 0.9
// and 0.5: an omitted threshold takes the server's 0.7 default and keeps
// only the 0.9 hit, an explicit 0 disables the filter and keeps both, 0.42
// keeps both and 0.95 keeps neither. The answer is the typed
// *rag.QueryResponse with its citations.
func TestRAGClient_MCPMinScoreReachesTheSearch(t *testing.T) {
	client := ragOverMCP(t)

	cases := []struct {
		name      string
		minScore  float32
		set       bool
		wantCount int
	}{
		{"omitted", 0, false, 1},
		{"explicit zero", 0, true, 2},
		{"nonzero below both", 0.42, false, 2},
		{"nonzero above both", 0.95, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := client.Query(context.Background(), &rag.QueryRequest{
				Query: "connection pooling", Namespace: "code", TopK: 4,
				MinScore: tc.minScore, MinScoreSet: tc.set, IncludeCitations: true,
			})
			if err != nil {
				t.Fatalf("Query: %v", err)
			}
			if resp.ResultCount != tc.wantCount {
				t.Errorf("ResultCount = %d, want %d", resp.ResultCount, tc.wantCount)
			}
			if len(resp.Citations) != tc.wantCount {
				t.Fatalf("got %d citations, want %d", len(resp.Citations), tc.wantCount)
			}
			if tc.wantCount == 0 {
				return
			}
			first := resp.Citations[0]
			if first.FilePath != "close.go" || first.StartLine != 3 || first.EndLine != 9 {
				t.Errorf("first citation = %+v, want close.go lines 3-9", first)
			}
			if d := first.Score - 0.9; d > 1e-6 || d < -1e-6 {
				t.Errorf("first citation score = %v, want 0.9", first.Score)
			}
			if !strings.Contains(resp.Context, "the close chunk") || resp.Tokens == 0 {
				t.Errorf("context %q (%d tokens) lacks the close chunk", resp.Context, resp.Tokens)
			}
		})
	}
}

// TestRAGClient_MCPBuildContext drives Client.RAG().BuildContext over MCP:
// the results reach the server's tool as the JSON string its schema names,
// and the answer is the typed *rag.BuildContextResponse.
func TestRAGClient_MCPBuildContext(t *testing.T) {
	client := ragOverMCP(t)

	resp, err := client.BuildContext(context.Background(), &rag.BuildContextRequest{
		Results: []rag.ResultInput{
			{Content: "first passage", Score: 0.8, Metadata: map[string]string{"file_path": "a.go", "start_line": "1", "end_line": "2"}},
			{Content: "second passage", Score: 0.6, Metadata: map[string]string{"file_path": "b.go", "start_line": "5", "end_line": "7"}},
		},
		Template:           "plain",
		TruncationStrategy: "hard",
		IncludeCitations:   true,
	})
	if err != nil {
		t.Fatalf("BuildContext: %v", err)
	}
	if resp.ResultCount != 2 {
		t.Errorf("ResultCount = %d, want 2", resp.ResultCount)
	}
	if !strings.Contains(resp.Context, "first passage") || !strings.Contains(resp.Context, "second passage") {
		t.Errorf("context %q lacks a passage", resp.Context)
	}
	if len(resp.Citations) != 2 || resp.Citations[1].FilePath != "b.go" {
		t.Errorf("citations = %+v, want a.go then b.go", resp.Citations)
	}
}
