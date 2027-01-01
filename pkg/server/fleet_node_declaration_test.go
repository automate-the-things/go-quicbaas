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

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

type fleetNodeDeclarationFacade struct {
	svc service.FleetNodeDeclarationService
}

func (f fleetNodeDeclarationFacade) FleetNodeDeclarations() service.FleetNodeDeclarationService {
	return f.svc
}

func TestBindFleetNodeDeclarations(t *testing.T) {
	require.NoError(t, bindFleetNodeDeclarations(struct{}{}, nil), "a facade that serves none is left alone")

	facade := fleetNodeDeclarationFacade{service.NewFleetNodeDeclarationService()}
	require.ErrorIs(t, bindFleetNodeDeclarations(facade, nil), service.ErrFleetNodeDeclarationsUnguarded)
	require.NoError(t, bindFleetNodeDeclarations(facade, orchestration.NewMemoryTaskKV()))

	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := facade.svc.DeclareFleetNode(ctx, "", &service.DeclareFleetNodeRequest{Name: "node"})
	require.NoError(t, err)
}
