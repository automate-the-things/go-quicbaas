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

// TestProjectTools_WriterRefusalIsAConflict: the derived project
// tools write as class api, so a write to a project a descriptor manages is a
// tool error with code AlreadyExists (-32013), as gRPC answers it, that names the project and the class that
// manages it. A refused delete re-stamps the update time; nothing else changes.
func TestProjectTools_WriterRefusalIsAConflict(t *testing.T) {
	cases := []struct {
		method string
		args   map[string]any
		// settled is true where the refused call stamps a new update time.
		settled bool
	}{
		{"UpdateProject",
			map[string]any{"tenant_id": "tenant-1", "project_id": "p1", "description": "by api"}, false},
		{"DeleteProject",
			map[string]any{"tenant_id": "tenant-1", "project_id": "p1"}, true},
		{"GrantFleetNodeRole",
			map[string]any{"tenant_id": "tenant-1", "project_id": "p1", "node_id": "node-1", "role": "worker"}, false},
		{"RevokeFleetNodeRole",
			map[string]any{"tenant_id": "tenant-1", "project_id": "p1", "node_id": "node-1"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			store := descriptorProjectStore(t)
			before := storedDescriptorProject(t, store)

			result := callProjectTool(t, projectNode(t, service.NewProjectService(store)), "tenant-1", tc.method, tc.args)

			require.True(t, result.IsError)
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

			// A derived tool nests its typed error under "error".
			raw, err := json.Marshal(result.StructuredContent)
			require.NoError(t, err)
			type toolError struct {
				mcptransport.ToolError
				Status string `json:"status"`
			}
			var structured struct {
				Error toolError `json:"error"`
			}
			require.NoError(t, json.Unmarshal(raw, &structured), "%s", raw)
			require.Equal(t, toolError{
				ToolError: mcptransport.ToolError{Code: mcptransport.MCPAlreadyExists},
				Status:    "ALREADY_EXISTS",
			}, structured.Error, "%s", raw)
		})
	}
}
