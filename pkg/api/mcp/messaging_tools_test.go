//go:build mcp

package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestToolFamily_ServiceNotConfigured checks that a tool fails when the
// service behind its family is not configured.
func TestToolFamily_ServiceNotConfigured(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	registry := NewToolRegistry(&extendedMockService{}, log)

	tests := []struct {
		name        string
		tool        string
		args        map[string]interface{}
		errContains string
	}{
		{"ollama", "quicbaas_ollama_embed", map[string]interface{}{"text": "test"}, "ollama service not configured"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.ExecuteTool(context.Background(), tc.tool, tc.args)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tc.errContains)
		})
	}
}

// TestIsToolFamily checks that each family predicate accepts every tool of
// its family and rejects other names.
func TestIsToolFamily(t *testing.T) {
	tests := []struct {
		name     string
		isFamily func(string) bool
		tools    []string
		others   []string
	}{
		{
			name:     "ollama",
			isFamily: isOllamaTool,
			tools: []string{
				"quicbaas_ollama_embed", "quicbaas_ollama_embed_batch",
				"quicbaas_ollama_model_list", "quicbaas_ollama_model_info",
				"quicbaas_ollama_health",
			},
			others: []string{"quicbaas_embedding_generate", "qrdb_put", ""},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, tool := range tc.tools {
				assert.True(t, tc.isFamily(tool), "expected %s in the %s family", tool, tc.name)
			}
			for _, other := range tc.others {
				assert.False(t, tc.isFamily(other), "expected %q outside the %s family", other, tc.name)
			}
		})
	}
}

// =============================================================================
// Messaging Service Error Path Tests
// =============================================================================

// TestExecuteToolFamily_UnknownTool checks that each tool family's executor
// rejects a tool name it does not route.
func TestExecuteToolFamily_UnknownTool(t *testing.T) {
	svc := &extendedMockService{
		messagingSvc: &mockMessagingService{},
		embeddingSvc: &mockEmbeddingService{},
		ollamaSvc:    &mockOllamaService{},
	}
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	registry := NewToolRegistry(svc, log)

	type executor func(context.Context, string, map[string]interface{}) (interface{}, error)
	tests := []struct {
		name    string
		execute executor
		tool    string
	}{
		{"ollama", registry.executeOllamaTool, "quicbaas_ollama_unknown"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := tc.execute(context.Background(), tc.tool, map[string]interface{}{})
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), "unknown tool: "+tc.tool)
		})
	}
}

// =============================================================================
// Ollama Service Error Path Tests
// =============================================================================

// TestOllamaTools_ServiceError checks that each ollama tool wraps a service
// failure in its operation error and returns no result.
func TestOllamaTools_ServiceError(t *testing.T) {
	svcErr := errors.New("service failure")
	tests := []struct {
		name        string
		tool        string
		svc         *mockOllamaService
		args        map[string]interface{}
		errContains string
	}{
		{
			name: "model info",
			tool: "quicbaas_ollama_model_info",
			svc: &mockOllamaService{
				getModelFunc: func(ctx context.Context, req *service.OllamaGetModelInfoRequest) (*service.OllamaGetModelInfoResponse, error) {
					return nil, svcErr
				},
			},
			args:        map[string]interface{}{"model": "nonexistent-model"},
			errContains: "get model info failed",
		},
		{
			name: "embed",
			tool: "quicbaas_ollama_embed",
			svc: &mockOllamaService{
				embedFunc: func(ctx context.Context, req *service.OllamaEmbedRequest) (*service.OllamaEmbedResponse, error) {
					return nil, svcErr
				},
			},
			args:        map[string]interface{}{"text": "test"},
			errContains: "embed failed",
		},
		{
			name: "embed batch",
			tool: "quicbaas_ollama_embed_batch",
			svc: &mockOllamaService{
				embedBatchFunc: func(ctx context.Context, req *service.OllamaEmbedBatchRequest) (*service.OllamaEmbedBatchResponse, error) {
					return nil, svcErr
				},
			},
			args:        map[string]interface{}{"texts": `["hello","world"]`},
			errContains: "embed batch failed",
		},
		{
			name: "model list",
			tool: "quicbaas_ollama_model_list",
			svc: &mockOllamaService{
				listModelsFunc: func(ctx context.Context, req *service.OllamaListModelsRequest) (*service.OllamaListModelsResponse, error) {
					return nil, svcErr
				},
			},
			args:        map[string]interface{}{},
			errContains: "list models failed",
		},
	}

	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewToolRegistry(&extendedMockService{ollamaSvc: tc.svc}, log)
			result, err := registry.ExecuteTool(context.Background(), tc.tool, tc.args)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tc.errContains)
		})
	}
}

func TestHandleOllamaHealth_ServiceError(t *testing.T) {
	expectedErr := errors.New("connection refused")
	svc := &extendedMockService{
		ollamaSvc: &mockOllamaService{
			healthFunc: func(ctx context.Context, req *service.OllamaHealthRequest) (*service.OllamaHealthResponse, error) {
				return nil, expectedErr
			},
		},
	}
	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	registry := NewToolRegistry(svc, log)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_ollama_health", map[string]interface{}{})
	require.NoError(t, err) // Health returns result even on error
	require.NotNil(t, result)

	resultMap := result.(map[string]interface{})
	assert.Equal(t, false, resultMap["available"])
	assert.Contains(t, resultMap["error"], "connection refused")
}

func TestHandleOllamaHealth_WithErrorResponse(t *testing.T) {
	svc := &extendedMockService{
		ollamaSvc: &mockOllamaService{
			healthFunc: func(ctx context.Context, req *service.OllamaHealthRequest) (*service.OllamaHealthResponse, error) {
				return &service.OllamaHealthResponse{
					Available:   false,
					Error:       "service degraded",
					LastChecked: time.Now(),
				}, nil
			},
		},
	}
	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	registry := NewToolRegistry(svc, log)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_ollama_health", map[string]interface{}{})
	require.NoError(t, err)
	require.NotNil(t, result)

	resultMap := result.(map[string]interface{})
	assert.Equal(t, false, resultMap["available"])
	assert.Equal(t, "service degraded", resultMap["error"])
}
