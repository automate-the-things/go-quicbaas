//go:build mcp && !integration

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

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The running server's account service lists and clears orphaned turn
// admissions through its agent service: an empty ledger answers no orphans
// and an unknown admission is not found, never "not configured".
func TestStartOrchestration_WiresTheOrphanedAdmissionCommand(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Orchestration.Enabled = true
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	require.NoError(t, srv.startService())
	require.NoError(t, srv.startOrchestration())
	t.Cleanup(func() { srv.stopTaskSourcePoller(); srv.stopTaskDispatcher(); srv.stopOrchestrationSweeps() })

	const tenant = "tenant-a"
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), tenant),
		interfaces.Subject{ID: "operator-7", TenantID: tenant, Authenticated: true})
	accounts := srv.quicBaaSService.Account()

	listed, err := accounts.ListOrphanedTurnAdmissions(ctx, &service.ListOrphanedTurnAdmissionsRequest{TenantID: tenant})
	require.NoError(t, err)
	require.Empty(t, listed.Admissions)

	_, err = accounts.ClearOrphanedTurnAdmission(ctx, &service.ClearOrphanedTurnAdmissionRequest{
		TenantID: tenant, AccountID: "acct-1", SessionID: "sess-1",
	})
	require.ErrorIs(t, err, orchestration.ErrTurnAdmissionNotFound)
}
