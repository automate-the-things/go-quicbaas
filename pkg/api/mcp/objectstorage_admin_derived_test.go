//go:build mcp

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
	"testing"

	qrdbmcp "github.com/jeremyhahn/go-qrdb/pkg/api/mcp"
	qrdbapimodule "github.com/jeremyhahn/go-qrdb/pkg/apimodule"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/apimodule"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

const (
	createBackendTool = "quicbaas_objectstorage_v1_ObjectStorageAdmin_CreateBackend"
	updateBackendTool = "quicbaas_objectstorage_v1_ObjectStorageAdmin_UpdateBackend"
)

// objectStorageAdminNode is go-qrdb's MCP server with this repository's
// module registered as a node registers it, over svc.
func objectStorageAdminNode(t *testing.T, svc service.ObjectStorageAdminService) *mcpserver.MCPServer {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	facade := mocks.NewMockQuicBaaS()
	facade.ObjectStorageAdminServiceFunc = func() service.ObjectStorageAdminService { return svc }
	backend := mcpapi.NewServer(facade, mcpapi.DefaultConfig(), log)
	module, err := apimodule.NewModule(func() service.QuicBaaS { return facade }, log,
		apimodule.WithMCPServer(func() *mcpapi.Server { return backend }))
	require.NoError(t, err)
	return qrdbmcp.NewServer(nil, nil, "", qrdbmcp.WithServiceModules([]qrdbapimodule.ServiceModule{module})).MCPServer()
}

// callBackendTool sends tool a tools/call request as a client does and
// returns the node's answer and whether it is a refusal.
func callBackendTool(t *testing.T, node *mcpserver.MCPServer, tool string, args map[string]any) (string, bool) {
	t.Helper()
	request, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	require.NoError(t, err)
	raw, err := json.Marshal(node.HandleMessage(context.Background(), request))
	require.NoError(t, err)
	var answer struct {
		Error  json.RawMessage `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(raw, &answer))
	return string(raw), answer.Error != nil || answer.Result.IsError
}

// TestDerivedBackendTools_ConfigValueMustBeAString: a config that cannot be
// read whole is refused as invalid input, so no setting is dropped without a
// word, and the service is not called. The same call with string values
// reaches the service, so the refusal is the config's.
func TestDerivedBackendTools_ConfigValueMustBeAString(t *testing.T) {
	refused := []struct {
		name   string
		config any
		// names is what the refusal says of the value it does not take.
		names string
	}{
		{"number", map[string]any{"bucket": "b", "port": float64(9000)}, "invalid value for string field value: 9000"},
		{"boolean", map[string]any{"forcePathStyle": true}, "invalid value for string field value: true"},
		{"null", map[string]any{"accessKey_secret_ref": nil}, "invalid value for string field value: null"},
		{"object", map[string]any{"region": map[string]any{"a": "b"}}, "invalid value for string field value: {"},
		{"not an object", "bucket=b", "bucket=b"},
		{"a list", []any{"bucket"}, "unexpected token ["},
	}
	tools := map[string]map[string]any{
		createBackendTool: {"name": "backend-1", "type": "BACKEND_TYPE_S3", "tier": "STORAGE_TIER_HOT"},
		updateBackendTool: {"name": "backend-1"},
	}
	for tool, base := range tools {
		var got []map[string]string
		node := objectStorageAdminNode(t, &mocks.MockObjectStorageAdminService{
			CreateBackendFunc: func(_ context.Context, req *service.CreateBackendRequest) (*service.CreateBackendResponse, error) {
				got = append(got, req.Config)
				return &service.CreateBackendResponse{Name: req.Name}, nil
			},
			UpdateBackendFunc: func(_ context.Context, req *service.UpdateBackendRequest) (*service.UpdateBackendResponse, error) {
				got = append(got, req.Config)
				return &service.UpdateBackendResponse{Name: req.Name}, nil
			},
		})
		withConfig := func(config any) map[string]any {
			args := map[string]any{"config": config}
			for k, v := range base {
				args[k] = v
			}
			return args
		}
		for _, tc := range refused {
			t.Run(tool+"/"+tc.name, func(t *testing.T) {
				got = nil
				text, isError := callBackendTool(t, node, tool, withConfig(tc.config))
				assert.True(t, isError, "the call must be refused: %s", text)
				assert.Contains(t, text, "INVALID_ARGUMENT")
				assert.Contains(t, text, tc.names)
				assert.Empty(t, got, "the service must not be called")
			})
		}
		t.Run(tool+"/strings", func(t *testing.T) {
			got = nil
			config := map[string]string{"bucket": "b", "accessKey_secret_ref": ""}
			text, isError := callBackendTool(t, node, tool, withConfig(map[string]any{"bucket": "b", "accessKey_secret_ref": ""}))
			assert.False(t, isError, "string values must be admitted: %s", text)
			assert.Equal(t, []map[string]string{config}, got)
		})
		t.Run(tool+"/schema", func(t *testing.T) {
			registered := node.GetTool(tool)
			require.NotNil(t, registered, "%s is not registered", tool)
			raw, err := json.Marshal(registered.Tool)
			require.NoError(t, err)
			var listed struct {
				InputSchema struct {
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"inputSchema"`
			}
			require.NoError(t, json.Unmarshal(raw, &listed))
			assert.JSONEq(t, `{"type":"object","additionalProperties":{"type":"string"}}`,
				string(listed.InputSchema.Properties["config"]), "config takes string values only")
		})
	}
}
