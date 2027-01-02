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
	"bytes"
	"context"
	"encoding/json"
	"testing"

	qrdbmcp "github.com/jeremyhahn/go-qrdb/pkg/api/mcp"
	qrdbapimodule "github.com/jeremyhahn/go-qrdb/pkg/apimodule"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/apimodule"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// projectToolPrefix is what go-qrdb puts before a project method's name to
// name the tool it derives from it.
const projectToolPrefix = "quicbaas_project_v1_ProjectService_"

// writerClassToolProject is the part of a project the writer class test reads
// from a tool result as it travels.
type writerClassToolProject struct {
	ID     string          `json:"id"`
	Writer json.RawMessage `json:"writer"`
}

// writerClassToolResult is a project tool result: project for one, projects
// for the list.
type writerClassToolResult struct {
	Project  writerClassToolProject   `json:"project"`
	Projects []writerClassToolProject `json:"projects"`
}

// projectNode is go-qrdb's MCP server with this repository's module
// registered as a node registers it, over svc.
func projectNode(t *testing.T, svc service.ProjectService) *mcpserver.MCPServer {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	facade := mocks.NewMockQuicBaaS()
	facade.ProjectServiceFunc = func() service.ProjectService { return svc }
	backend := mcpapi.NewServer(facade, mcpapi.DefaultConfig(), log)
	module, err := apimodule.NewModule(func() service.QuicBaaS { return facade }, log,
		apimodule.WithMCPServer(func() *mcpapi.Server { return backend }))
	require.NoError(t, err)
	return qrdbmcp.NewServer(nil, nil, "", qrdbmcp.WithServiceModules([]qrdbapimodule.ServiceModule{module})).MCPServer()
}

// callProjectTool calls the tool derived from the project method over node's
// served endpoint, as a caller of tenantID.
func callProjectTool(t *testing.T, node *mcpserver.MCPServer, tenantID, method string, args map[string]any) *mcpgo.CallToolResult {
	t.Helper()
	request, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": projectToolPrefix + method, "arguments": args},
	})
	require.NoError(t, err, method)
	raw, err := json.Marshal(node.HandleMessage(tenantctx.WithTenant(context.Background(), tenantID), request))
	require.NoError(t, err, method)
	var answer struct {
		Result *json.RawMessage `json:"result"`
	}
	require.NoError(t, json.Unmarshal(raw, &answer), method)
	require.NotNil(t, answer.Result, "%s: %s", method, raw)
	result, err := mcpgo.ParseCallToolResult(answer.Result)
	require.NoError(t, err, "%s: %s", method, raw)
	return result
}

// TestDerivedProjectTools_WriterClass: the derived project tools return the
// class that manages the project and, for a controller, its owner.
func TestDerivedProjectTools_WriterClass(t *testing.T) {
	const wantAPI = `{"class":"api"}`
	store := orchestration.NewInMemoryProjectStore()
	node := projectNode(t, service.NewProjectService(store))
	ctx := tenantctx.WithTenant(context.Background(), "t1")

	call := func(method string, args map[string]any) writerClassToolResult {
		t.Helper()
		result := callProjectTool(t, node, "t1", method, args)
		require.False(t, result.IsError, "%s: %+v", method, result)
		require.Len(t, result.Content, 1, "%s: %+v", method, result)
		content, ok := mcpgo.AsTextContent(result.Content[0])
		require.True(t, ok, "%s: %+v", method, result)
		// protojson varies the insignificant whitespace between builds.
		var text bytes.Buffer
		require.NoError(t, json.Compact(&text, []byte(content.Text)), "%s: %s", method, content.Text)
		var out writerClassToolResult
		require.NoError(t, json.Unmarshal(text.Bytes(), &out), "%s: %s", method, content.Text)
		return out
	}

	created := call("CreateProject", map[string]any{"tenant_id": "t1", "name": "alpha"}).Project
	require.NotEmpty(t, created.ID)
	assert.Equal(t, wantAPI, string(created.Writer), "CreateProject")

	got := call("GetProject", map[string]any{"tenant_id": "t1", "project_id": created.ID}).Project
	assert.Equal(t, wantAPI, string(got.Writer), "GetProject")

	listed := call("ListProjects", map[string]any{"tenant_id": "t1"}).Projects
	require.Len(t, listed, 1)
	assert.Equal(t, wantAPI, string(listed[0].Writer), "ListProjects")

	updated := call("UpdateProject", map[string]any{
		"tenant_id": "t1", "project_id": created.ID, "description": "renamed",
	}).Project
	assert.Equal(t, wantAPI, string(updated.Writer), "UpdateProject")

	controller := writerclass.WithWriter(ctx, writerclass.Record{
		Class: writerclass.ClassController,
		Owner: writerclass.OwnerReference{Kind: "Fleet", Name: "blue"},
	})
	require.NoError(t, store.Create(controller, &orchestration.Project{ID: "p1", TenantID: "t1", Name: "beta"}))
	owned := call("GetProject", map[string]any{"tenant_id": "t1", "project_id": "p1"}).Project
	assert.Equal(t, `{"class":"controller","owner":{"kind":"Fleet","name":"blue"}}`, string(owned.Writer),
		"GetProject of a controller's project")
}
