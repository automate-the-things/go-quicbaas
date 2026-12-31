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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// unfinishedTenantProjects refuses every create as the project service does in
// a tenant whose creation has not finished.
type unfinishedTenantProjects struct{ service.ProjectService }

func (unfinishedTenantProjects) CreateProject(context.Context, *service.CreateProjectRequest) (*service.CreateProjectResponse, error) {
	return nil, &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.GetTenant", Err: &iam.TenantUnfinishedError{TenantID: "acme"}}
}

func TestProjectServer_CreateInAnUnfinishedTenantIsAlreadyExists(t *testing.T) {
	srv := NewProjectServer(unfinishedTenantProjects{}, createOrchestratorGRPCTestLogger())

	_, err := srv.CreateProject(tenantctx.WithTenant(context.Background(), "acme"), &pb.CreateProjectRequest{TenantId: "acme", Name: "api"})

	require.Equal(t, codes.AlreadyExists, status.Code(err), "err: %v", err)
}
