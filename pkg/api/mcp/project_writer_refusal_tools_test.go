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
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// descriptorProjectStore returns a store that holds project alpha as a
// descriptor applied it, so every api write to the project is refused.
func descriptorProjectStore(t *testing.T) orchestration.ProjectStore {
	t.Helper()
	store := orchestration.NewInMemoryProjectStore()
	ctx := writerclass.WithWriter(context.Background(), writerclass.Record{Class: writerclass.ClassDescriptor})
	require.NoError(t, store.Create(ctx, &orchestration.Project{
		ID: "p1", TenantID: "tenant-1", Name: "alpha", Description: "applied",
	}))
	return store
}

// storedDescriptorProject reads the project back and requires it to be as the
// descriptor applied it.
func storedDescriptorProject(t *testing.T, store orchestration.ProjectStore) *orchestration.Project {
	t.Helper()
	p, err := store.Get(context.Background(), "tenant-1", "p1")
	require.NoError(t, err)
	require.Equal(t, "applied", p.Description)
	require.Equal(t, writerclass.Record{Class: writerclass.ClassDescriptor}, p.Writer)
	require.Empty(t, p.Permissions.FleetNodeRoles)
	require.NotEqual(t, orchestration.ProvisioningStateDeleting, p.Provisioning.State)
	return p
}

// TestProjectTools_WriterRefusalIsAConflict: the project tools write as class
// api, so a write to a project a descriptor manages is a tool error with the
// conflict code that names the project and the class that manages it. A refused
// delete re-stamps the update time; nothing else changes.
func TestProjectTools_WriterRefusalIsAConflict(t *testing.T) {
	type execute func(*ToolRegistry, context.Context, string, map[string]interface{}) (interface{}, error)
	cases := []struct {
		tool    string
		execute execute
		args    map[string]interface{}
		// settled is true where the refused call stamps a new update time.
		settled bool
	}{
		{"project_update", (*ToolRegistry).executeProjectTool,
			map[string]interface{}{"tenant_id": "tenant-1", "project_id": "p1", "description": "by api"}, false},
		{"project_delete", (*ToolRegistry).executeProjectTool,
			map[string]interface{}{"tenant_id": "tenant-1", "project_id": "p1"}, true},
		{"project_grant_fleet_node", (*ToolRegistry).executeFleetAdminTool,
			map[string]interface{}{"tenant_id": "tenant-1", "project_id": "p1", "node_id": "node-1", "role": "worker"}, false},
		{"project_revoke_fleet_node", (*ToolRegistry).executeFleetAdminTool,
			map[string]interface{}{"tenant_id": "tenant-1", "project_id": "p1", "node_id": "node-1"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			store := descriptorProjectStore(t)
			reg := newProjectAdminRegistry(t, service.NewProjectService(store), nil)
			before := storedDescriptorProject(t, store)

			_, err := tc.execute(reg, context.Background(), tc.tool, tc.args)
			require.Error(t, err)
			result := ToolErrorResult(nil, tc.tool, err)

			require.True(t, result.IsError)
			require.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPResourceConflict}, result.StructuredContent)
			require.Len(t, result.Content, 1)
			text, ok := mcpgo.AsTextContent(result.Content[0])
			require.True(t, ok)
			require.Contains(t, text.Text, "alpha")
			require.Contains(t, text.Text, "descriptor")
			after := storedDescriptorProject(t, store)
			if tc.settled {
				// A refused delete is settled: the store stamps the record so that a pending delete can never apply.
				require.True(t, after.UpdatedAt.After(before.UpdatedAt))
				after.UpdatedAt = before.UpdatedAt
			}
			require.Equal(t, before, after)
		})
	}
}
