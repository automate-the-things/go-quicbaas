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

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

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

// TestExecuteProjectTool_WriterClass: the project tools return the class that
// manages the project and, for a controller, its owner.
func TestExecuteProjectTool_WriterClass(t *testing.T) {
	const wantAPI = `{"class":"api"}`
	store := orchestration.NewInMemoryProjectStore()
	reg := newProjectAdminRegistry(t, service.NewProjectService(store), nil)
	ctx := context.Background()

	call := func(tool string, args map[string]interface{}) writerClassToolResult {
		t.Helper()
		result, err := reg.executeProjectTool(ctx, tool, args)
		require.NoError(t, err, tool)
		raw, err := json.Marshal(result)
		require.NoError(t, err, tool)
		var out writerClassToolResult
		require.NoError(t, json.Unmarshal(raw, &out), "%s result %s", tool, raw)
		return out
	}

	created := call("project_create", map[string]interface{}{"tenant_id": "t1", "name": "alpha"}).Project
	require.NotEmpty(t, created.ID)
	assert.Equal(t, wantAPI, string(created.Writer), "project_create")

	got := call("project_get", map[string]interface{}{"tenant_id": "t1", "project_id": created.ID}).Project
	assert.Equal(t, wantAPI, string(got.Writer), "project_get")

	listed := call("project_list", map[string]interface{}{"tenant_id": "t1"}).Projects
	require.Len(t, listed, 1)
	assert.Equal(t, wantAPI, string(listed[0].Writer), "project_list")

	updated := call("project_update", map[string]interface{}{
		"tenant_id": "t1", "project_id": created.ID, "description": "renamed",
	}).Project
	assert.Equal(t, wantAPI, string(updated.Writer), "project_update")

	controller := writerclass.WithWriter(ctx, writerclass.Record{
		Class: writerclass.ClassController,
		Owner: writerclass.OwnerReference{Kind: "Fleet", Name: "blue"},
	})
	require.NoError(t, store.Create(controller, &orchestration.Project{ID: "p1", TenantID: "t1", Name: "beta"}))
	owned := call("project_get", map[string]interface{}{"tenant_id": "t1", "project_id": "p1"}).Project
	assert.Equal(t, `{"class":"controller","owner":{"kind":"Fleet","name":"blue"}}`, string(owned.Writer),
		"project_get of a controller's project")
}
