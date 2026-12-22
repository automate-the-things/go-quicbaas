//go:build mcp

package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

func newMessagingRegistry(t *testing.T) *ToolRegistry {
	t.Helper()
	svc := &extendedMockService{
		messagingSvc: &mockMessagingService{},
	}
	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	return NewToolRegistry(svc, log)
}

func TestMsgCreateChannel_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	tests := []struct {
		name string
		args map[string]interface{}
	}{
		{"basic create", map[string]interface{}{"name": "events"}},
		{"with options", map[string]interface{}{
			"name": "logs", "codec": "json",
			"buffer_size": float64(256), "max_history": float64(100),
			"persistent": "true", "ttl": "24h",
		}},
		{"with max subscribers", map[string]interface{}{
			"name": "events", "max_subscribers": float64(100),
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.ExecuteTool(ctx, "quicbaas_msg_create_channel", tc.args)
			require.NoError(t, err)
			require.NotNil(t, result)
		})
	}
}

func TestMsgCreateChannel_Errors(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	tests := []struct {
		name        string
		args        map[string]interface{}
		errContains string
	}{
		{"missing name", map[string]interface{}{}, "name is required"},
		{"invalid ttl", map[string]interface{}{"name": "events", "ttl": "invalid-duration"}, "invalid ttl format"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.ExecuteTool(ctx, "quicbaas_msg_create_channel", tc.args)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tc.errContains)
		})
	}
}

func TestMsgDeleteChannel_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_delete_channel", map[string]interface{}{
		"name": "old-channel",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestMsgDeleteChannel_MissingName(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_delete_channel", map[string]interface{}{})
	require.Error(t, err)
	assert.Nil(t, result)
}

func TestMsgGetChannel_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_get_channel", map[string]interface{}{
		"name": "events",
	})
	require.NoError(t, err)
	require.NotNil(t, result)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Contains(t, resultMap, "name")
	assert.Contains(t, resultMap, "codec")
}

func TestMsgGetChannel_MissingName(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_get_channel", map[string]interface{}{})
	require.Error(t, err)
	assert.Nil(t, result)
}

func TestMsgListChannels_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_list_channels", map[string]interface{}{})
	require.NoError(t, err)
	require.NotNil(t, result)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Contains(t, resultMap, "channels")
	assert.Contains(t, resultMap, "count")
}

func TestMsgSubscribe_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	tests := []struct {
		name string
		args map[string]interface{}
	}{
		{"basic subscribe", map[string]interface{}{"channel": "events"}},
		{"with options", map[string]interface{}{
			"channel": "events", "buffer_size": float64(128),
			"session_id": "sess-1", "filter_key_prefix": "user:",
			"filter_event_types": `["PUT","DELETE"]`,
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.ExecuteTool(ctx, "quicbaas_msg_subscribe", tc.args)
			require.NoError(t, err)
			require.NotNil(t, result)
		})
	}
}

func TestMsgSubscribe_MissingChannel(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_subscribe", map[string]interface{}{})
	require.Error(t, err)
	assert.Nil(t, result)
}

func TestMsgUnsubscribe_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_unsubscribe", map[string]interface{}{
		"subscription_id": "sub-1",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestMsgUnsubscribe_MissingID(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_unsubscribe", map[string]interface{}{})
	require.Error(t, err)
	assert.Nil(t, result)
}

func TestMsgPublish_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	tests := []struct {
		name string
		args map[string]interface{}
	}{
		{"basic publish", map[string]interface{}{
			"channel": "events", "payload": "hello",
		}},
		{"with options", map[string]interface{}{
			"channel": "events", "payload": `{"key":"value"}`,
			"message_id": "msg-1", "dedup_key": "dedup-1",
			"metadata": `{"source":"test"}`,
		}},
		{"plain string payload", map[string]interface{}{
			"channel": "events", "payload": "plain text message",
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.ExecuteTool(ctx, "quicbaas_msg_publish", tc.args)
			require.NoError(t, err)
			require.NotNil(t, result)
		})
	}
}

func TestMsgPublish_Errors(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	tests := []struct {
		name        string
		args        map[string]interface{}
		errContains string
	}{
		{"missing channel", map[string]interface{}{"payload": "x"}, "channel is required"},
		{"missing payload", map[string]interface{}{"channel": "events"}, "payload is required"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.ExecuteTool(ctx, "quicbaas_msg_publish", tc.args)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tc.errContains)
		})
	}
}

func TestMsgPublishDelta_Errors(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	tests := []struct {
		name        string
		args        map[string]interface{}
		errContains string
	}{
		{"missing channel", map[string]interface{}{
			"old_state": `{}`, "new_state": `{}`,
		}, "channel is required"},
		{"missing old_state", map[string]interface{}{
			"channel": "events", "new_state": `{}`,
		}, "old_state is required"},
		{"missing new_state", map[string]interface{}{
			"channel": "events", "old_state": `{}`,
		}, "new_state is required"},
		{"invalid old_state", map[string]interface{}{
			"channel": "events", "old_state": "bad", "new_state": `{}`,
		}, "invalid old_state"},
		{"invalid new_state", map[string]interface{}{
			"channel": "events", "old_state": `{}`, "new_state": "bad",
		}, "invalid new_state"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.ExecuteTool(ctx, "quicbaas_msg_publish_delta", tc.args)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tc.errContains)
		})
	}
}

func TestMsgPublishDelta_WithOptions(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_publish_delta", map[string]interface{}{
		"channel":    "events",
		"old_state":  `{"count":1}`,
		"new_state":  `{"count":2}`,
		"message_id": "delta-1",
		"dedup_key":  "dedup-delta-1",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestMsgStats_Success(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_stats", map[string]interface{}{})
	require.NoError(t, err)
	require.NotNil(t, result)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Contains(t, resultMap, "available")
}

func TestMsgStats_NilStats(t *testing.T) {
	svc := &extendedMockService{
		messagingSvc: &mockMessagingService{
			statsResult: nil,
		},
	}
	// Override GetStats to return nil
	svc.messagingSvc = &nilStatsMessagingService{}
	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	registry := NewToolRegistry(svc, log)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_stats", map[string]interface{}{})
	require.NoError(t, err)
	require.NotNil(t, result)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, false, resultMap["available"])
}

func TestMsgDedupStats_ServiceTypeMismatch(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	// The mock messaging service is not a *messaging.PushService,
	// so this should return a type mismatch error.
	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_dedup_stats", map[string]interface{}{
		"channel": "events",
	})
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "dedup stats service not available")
}

func TestMsgDedupStats_MissingChannel(t *testing.T) {
	registry := newMessagingRegistry(t)
	ctx := context.Background()

	result, err := registry.ExecuteTool(ctx, "quicbaas_msg_dedup_stats", map[string]interface{}{})
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "channel is required")
}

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
		{"messaging", "quicbaas_msg_create_channel", map[string]interface{}{"name": "events"}, "not configured"},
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
			name:     "messaging",
			isFamily: isMsgTool,
			tools: []string{
				"quicbaas_msg_create_channel", "quicbaas_msg_delete_channel",
				"quicbaas_msg_get_channel", "quicbaas_msg_list_channels",
				"quicbaas_msg_subscribe", "quicbaas_msg_unsubscribe",
				"quicbaas_msg_publish", "quicbaas_msg_publish_delta",
				"quicbaas_msg_stats", "quicbaas_msg_channel_stats", "quicbaas_msg_dedup_stats",
				"quicbaas_msg_watch_channel",
			},
			others: []string{"qrdb_put", ""},
		},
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

// nilStatsMessagingService is a messaging service that returns nil stats.
type nilStatsMessagingService struct {
	mockMessagingService
}

func (m *nilStatsMessagingService) GetStats() *messaging.Stats {
	return nil
}

// =============================================================================
// Messaging Service Error Path Tests
// =============================================================================

// TestMsgTools_ServiceError checks that each messaging tool wraps a service
// failure in its operation error and returns no result.
func TestMsgTools_ServiceError(t *testing.T) {
	svcErr := errors.New("service failure")
	tests := []struct {
		name        string
		tool        string
		svc         *mockMessagingService
		args        map[string]interface{}
		errContains string
	}{
		{
			name: "create channel",
			tool: "quicbaas_msg_create_channel",
			svc: &mockMessagingService{
				createFunc: func(ctx context.Context, name string, opts ...messaging.CreateChannelOption) (*messaging.Channel, error) {
					return nil, &dberrors.MessageError{Message: "channel already exists"}
				},
			},
			args:        map[string]interface{}{"name": "existing"},
			errContains: "create channel failed",
		},
		{
			name: "delete channel",
			tool: "quicbaas_msg_delete_channel",
			svc: &mockMessagingService{
				deleteFunc: func(ctx context.Context, name string) error {
					return svcErr
				},
			},
			args:        map[string]interface{}{"name": "nonexistent"},
			errContains: "delete channel failed",
		},
		{
			name: "get channel",
			tool: "quicbaas_msg_get_channel",
			svc: &mockMessagingService{
				getFunc: func(ctx context.Context, name string) (*messaging.Channel, error) {
					return nil, svcErr
				},
			},
			args:        map[string]interface{}{"name": "nonexistent"},
			errContains: "get channel failed",
		},
		{
			name: "list channels",
			tool: "quicbaas_msg_list_channels",
			svc: &mockMessagingService{
				listFunc: func(ctx context.Context) ([]*messaging.Channel, error) {
					return nil, &dberrors.MessageError{Message: "internal error"}
				},
			},
			args:        map[string]interface{}{},
			errContains: "list channels failed",
		},
		{
			name: "subscribe",
			tool: "quicbaas_msg_subscribe",
			svc: &mockMessagingService{
				subscribeFunc: func(ctx context.Context, channel string, opts ...messaging.SubscribeOption) (*messaging.Subscription, error) {
					return nil, svcErr
				},
			},
			args:        map[string]interface{}{"channel": "nonexistent"},
			errContains: "subscribe failed",
		},
		{
			name: "unsubscribe",
			tool: "quicbaas_msg_unsubscribe",
			svc: &mockMessagingService{
				unsubFunc: func(ctx context.Context, subscriptionID string) error {
					return svcErr
				},
			},
			args:        map[string]interface{}{"subscription_id": "invalid-sub"},
			errContains: "unsubscribe failed",
		},
		{
			name: "publish",
			tool: "quicbaas_msg_publish",
			svc: &mockMessagingService{
				publishFunc: func(ctx context.Context, channel string, payload interface{}, opts ...messaging.PublishOption) (*messaging.PublishResult, error) {
					return nil, svcErr
				},
			},
			args:        map[string]interface{}{"channel": "events", "payload": "test message"},
			errContains: "publish failed",
		},
		{
			name: "publish delta",
			tool: "quicbaas_msg_publish_delta",
			svc: &mockMessagingService{
				pubDeltaFunc: func(ctx context.Context, channel string, old, new interface{}, opts ...messaging.PublishOption) (*messaging.PublishResult, error) {
					return nil, svcErr
				},
			},
			args: map[string]interface{}{
				"channel":   "events",
				"old_state": `{"count":1}`,
				"new_state": `{"count":2}`,
			},
			errContains: "publish delta failed",
		},
	}

	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewToolRegistry(&extendedMockService{messagingSvc: tc.svc}, log)
			result, err := registry.ExecuteTool(context.Background(), tc.tool, tc.args)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tc.errContains)
		})
	}
}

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
		{"messaging", registry.executeMsgTool, "quicbaas_msg_unknown_tool"},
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
