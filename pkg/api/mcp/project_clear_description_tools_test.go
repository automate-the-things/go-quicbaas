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
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/project"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// describedProject creates a project with a description in a real project
// service and returns the registry over it, the project's ID and a reader of
// the stored description.
func describedProject(t *testing.T) (*ToolRegistry, string, func() string) {
	t.Helper()
	svc := service.NewProjectService(orchestration.NewInMemoryProjectStore())
	created, err := svc.CreateProject(context.Background(), &service.CreateProjectRequest{
		TenantID: "t1", Name: "api", Description: "the first text",
	})
	require.NoError(t, err)
	id := created.Project.ID
	return newProjectAdminRegistry(t, svc, nil), id, func() string {
		t.Helper()
		got, err := svc.GetProject(context.Background(), &service.GetProjectRequest{TenantID: "t1", ProjectID: id})
		require.NoError(t, err)
		return got.Project.Description
	}
}

// TestExecuteProjectUpdate_ClearsTheDescription: an empty description leaves
// the stored one, and clear_description removes it. The arguments are the JSON
// form of the SDK request, which is what the SDK's MCP transport sends.
func TestExecuteProjectUpdate_ClearsTheDescription(t *testing.T) {
	reg, id, description := describedProject(t)
	update := func(args map[string]interface{}) {
		t.Helper()
		_, err := reg.executeProjectTool(context.Background(), "project_update", args)
		require.NoError(t, err)
	}

	update(map[string]interface{}{"tenant_id": "t1", "project_id": id, "description": ""})
	assert.Equal(t, "the first text", description(), "an empty description must leave the stored one")

	update(map[string]interface{}{"tenant_id": "t1", "project_id": id, "clear_description": false})
	assert.Equal(t, "the first text", description(), "clear_description=false must leave the stored one")

	raw, err := json.Marshal(&project.UpdateProjectRequest{TenantID: "t1", ProjectID: id, ClearDescription: true})
	require.NoError(t, err)
	var args map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &args))
	update(args)
	assert.Empty(t, description(), "clear_description must remove the description")
}

// TestExecuteProjectUpdate_RefusesADescriptionWithClearDescription: the two
// arguments contradict each other, so the call is refused as invalid input and
// the project keeps its description.
func TestExecuteProjectUpdate_RefusesADescriptionWithClearDescription(t *testing.T) {
	reg, id, description := describedProject(t)

	_, err := reg.executeProjectTool(context.Background(), "project_update", map[string]interface{}{
		"tenant_id": "t1", "project_id": id, "description": "the second text", "clear_description": true,
	})
	var invalid *service.ProjectInvalidError
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, "clear_description", invalid.Field)
	assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err))
	assert.Equal(t, "the first text", description(), "a refused update must change nothing")
}

// jsonName returns the wire name a struct tag gives its field, or "".
func jsonName(tag reflect.StructTag) string {
	name, _, _ := strings.Cut(tag.Get("json"), ",")
	return name
}

// restUpdateKeys returns the body keys of PUT /api/v1/projects/{id}, read from
// the source of the REST request type so this package need not link the REST
// server.
func restUpdateKeys(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../rest/handlers_project.go", nil, 0)
	require.NoError(t, err)

	var keys []string
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok || spec.Name.Name != "UpdateProjectRESTRequest" {
			return true
		}
		body, ok := spec.Type.(*ast.StructType)
		require.True(t, ok, "UpdateProjectRESTRequest is not a struct")
		for _, field := range body.Fields.List {
			require.NotNil(t, field.Tag, "a field of UpdateProjectRESTRequest has no tag")
			tag, err := strconv.Unquote(field.Tag.Value)
			require.NoError(t, err)
			keys = append(keys, jsonName(reflect.StructTag(tag)))
		}
		return false
	})
	require.NotEmpty(t, keys, "UpdateProjectRESTRequest was not found")
	return keys
}

// sdkUpdateKeys returns the wire names of the SDK's update request.
func sdkUpdateKeys() []string {
	typ := reflect.TypeFor[project.UpdateProjectRequest]()
	keys := make([]string, 0, typ.NumField())
	for i := range typ.NumField() {
		keys = append(keys, jsonName(typ.Field(i).Tag))
	}
	return keys
}

// TestProjectUpdateSchema_MatchesTheUpdateRequest: project_update takes the
// fields of the update request and no others, so a field added to the request
// cannot be left out of the tool. REST carries the two identifiers outside its
// body.
func TestProjectUpdateSchema_MatchesTheUpdateRequest(t *testing.T) {
	var keys []string
	for _, tool := range newProjectAdminRegistry(t, &mockProjectService{}, nil).ListTools() {
		if tool.Name != "project_update" {
			continue
		}
		props, ok := tool.InputSchema["properties"].(map[string]interface{})
		require.True(t, ok)
		for key := range props {
			keys = append(keys, key)
		}
	}
	require.NotEmpty(t, keys, "project_update is not registered")

	assert.ElementsMatch(t, append(restUpdateKeys(t), "tenant_id", "project_id"), keys, "the REST update body")
	assert.ElementsMatch(t, sdkUpdateKeys(), keys, "the SDK update request")
	assert.Subset(t, argumentKeysRead(t, "executeProjectUpdate"), keys, "the executor must read every key it advertises")
}

// TestExecuteProjectUpdate_ForwardsEveryField: with every argument supplied,
// no field of the service request stays unset. Description is the exception,
// since it cannot travel with clear_description.
func TestExecuteProjectUpdate_ForwardsEveryField(t *testing.T) {
	var captured *service.UpdateProjectRequest
	reg := newProjectAdminRegistry(t, &mockProjectService{
		updateFunc: func(_ context.Context, req *service.UpdateProjectRequest) (*service.UpdateProjectResponse, error) {
			captured = req
			return &service.UpdateProjectResponse{}, nil
		},
	}, nil)

	args := map[string]interface{}{
		"clear_description":      true,
		"default_lead_agent":     map[string]interface{}{"agent_id": "lead"},
		"agent_roles":            map[string]interface{}{"node-1": "lead"},
		"metadata":               map[string]interface{}{"team": "core"},
		"spend":                  map[string]interface{}{},
		"context_repos":          []interface{}{map[string]interface{}{"name": "specs", "repo_url": "https://forge.example/org/specs", "ref": "main"}},
		"git_signing_retired_at": "2026-09-24T22:15:00Z",
	}
	for _, key := range []string{"clear_default_workflow", "clear_context_repos", "autonomous", "parked", "git_signing_enabled"} {
		args[key] = true
	}
	for _, key := range []string{"gpu_minutes", "max_concurrency", "workspace_tmpfs_mb", "container_memory_mb"} {
		args[key] = float64(0)
	}
	for _, key := range sdkUpdateKeys() {
		if _, set := args[key]; !set && key != "description" {
			args[key] = "value"
		}
	}

	_, err := reg.executeProjectTool(context.Background(), "project_update", args)
	require.NoError(t, err)
	require.NotNil(t, captured)

	fields := reflect.ValueOf(*captured)
	for i := range fields.NumField() {
		if name := fields.Type().Field(i).Name; name != "Description" {
			assert.False(t, fields.Field(i).IsZero(), "project_update does not forward %s", name)
		}
	}
}
