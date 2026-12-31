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

package embedded

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	projectSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/project"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// unfinishedTenantProjects refuses every create as the project service does in
// a tenant whose creation has not finished.
type unfinishedTenantProjects struct{ service.ProjectService }

func (unfinishedTenantProjects) CreateProject(context.Context, *service.CreateProjectRequest) (*service.CreateProjectResponse, error) {
	return nil, &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.GetTenant", Err: &iam.TenantUnfinishedError{TenantID: "acme"}}
}

func TestEmbeddedProject_CreateInAnUnfinishedTenantIsAlreadyExists(t *testing.T) {
	facade := mocks.NewMockQuicBaaS()
	facade.ProjectServiceFunc = func() service.ProjectService { return unfinishedTenantProjects{} }
	tr, err := New(facade)
	require.NoError(t, err)

	_, err = projectSDK.NewClient(tr).Create(context.Background(), &projectSDK.CreateProjectRequest{TenantID: "acme", Name: "api"})

	require.Equal(t, sdkerrors.CodeAlreadyExists, sdkerrors.Code(err), "err: %v", err)
	var refused *iam.TenantUnfinishedError
	require.ErrorAs(t, err, &refused, "the refusal lost its type")
}
