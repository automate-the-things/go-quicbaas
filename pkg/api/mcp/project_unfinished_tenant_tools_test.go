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

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// unfinishedTenantProjects refuses every create as the project service does in
// a tenant whose creation has not finished.
type unfinishedTenantProjects struct{ service.ProjectService }

func (unfinishedTenantProjects) CreateProject(context.Context, *service.CreateProjectRequest) (*service.CreateProjectResponse, error) {
	return nil, &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.GetTenant", Err: &iam.TenantUnfinishedError{TenantID: "acme"}}
}

func TestProjectTools_CreateInAnUnfinishedTenantIsAConflict(t *testing.T) {
	reg := newProjectAdminRegistry(t, unfinishedTenantProjects{}, nil)

	_, err := reg.executeProjectTool(context.Background(), "project_create", map[string]interface{}{"tenant_id": "acme", "name": "api"})
	require.Error(t, err)
	result := ToolErrorResult(nil, "project_create", err)

	require.True(t, result.IsError)
	require.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPResourceConflict}, result.StructuredContent)
}
