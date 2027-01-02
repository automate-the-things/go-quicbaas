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
	"os"
	"path/filepath"
	"testing"
	"time"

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
	t.Cleanup(func() { closeStartedService(t, srv) })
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

// startOrphanServer starts the orchestration of a server and returns its
// account service and the ledger over the same store. broken makes the audit
// file a directory, so the file sink cannot be opened and the node falls back
// to the in-memory ring.
func startOrphanServer(t *testing.T, broken bool) (*Server, service.AccountService, orphanSeedLedger) {
	t.Helper()
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Orchestration.Enabled = true
	require.NotEmpty(t, srv.config.Storage.DataDir)
	if broken {
		require.NoError(t, os.MkdirAll(filepath.Join(srv.config.Storage.DataDir, qrdbAuditLogSubdir, qrdbAuditLogFile), 0o750))
	}
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { closeStartedService(t, srv) })
	require.NoError(t, srv.startService())
	require.NoError(t, srv.startOrchestration())
	t.Cleanup(func() { srv.stopTaskSourcePoller(); srv.stopTaskDispatcher(); srv.stopOrchestrationSweeps() })
	require.Equal(t, !broken, srv.qrdbAuditSinkIsDurable())

	kv := srv.durableKVStore()
	require.NotNil(t, kv, "the test server has no durable store")
	ledger, ok := orchestration.NewConsumptionLedger(kv).(orphanSeedLedger)
	require.True(t, ok, "the consumption ledger stores no turn admissions")
	return srv, srv.quicBaaSService.Account(), ledger
}

// orphanSeedLedger is the part of the consumption ledger that writes and
// reads a turn admission record.
type orphanSeedLedger interface {
	AcquireTurnAdmission(ctx context.Context, tenantID, accountID, sessionID, holder string, now time.Time) ([]byte, error)
}

// seedOrphan stores an admission whose holder node was never present and
// whose record expired an hour ago, so a clear finds it gone.
func seedOrphan(t *testing.T, ctx context.Context, ledger orphanSeedLedger, tenant string) {
	t.Helper()
	_, err := ledger.AcquireTurnAdmission(ctx, tenant, "acct-1", "sess-1", "node-gone/turn-1", time.Now().Add(-2*time.Hour))
	require.NoError(t, err)
}

func orphanOperator(tenant string) context.Context {
	return auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), tenant),
		interfaces.Subject{ID: "operator-7", TenantID: tenant, Authenticated: true})
}

// A node whose audit file cannot be opened records on the in-memory ring, a
// record a restart loses: a clear is refused and the admission stays stored.
func TestStartOrchestration_ClearNeedsTheDurableAuditSink(t *testing.T) {
	const tenant = "tenant-a"
	_, accounts, ledger := startOrphanServer(t, true)
	ctx := orphanOperator(tenant)
	seedOrphan(t, ctx, ledger, tenant)

	_, err := accounts.ClearOrphanedTurnAdmission(ctx, &service.ClearOrphanedTurnAdmissionRequest{
		TenantID: tenant, AccountID: "acct-1", SessionID: "sess-1",
	})
	require.ErrorIs(t, err, orchestration.ErrTurnAdmissionAuditUnavailable)

	listed, err := accounts.ListOrphanedTurnAdmissions(ctx, &service.ListOrphanedTurnAdmissionsRequest{TenantID: tenant})
	require.NoError(t, err)
	require.Len(t, listed.Admissions, 1, "the refused clear deleted the admission")
	require.Equal(t, "sess-1", listed.Admissions[0].SessionID)
}

// On the chained file sink the same clear is recorded and deletes the
// admission.
func TestStartOrchestration_ClearIsAcceptedOnTheFileSink(t *testing.T) {
	const tenant = "tenant-a"
	_, accounts, ledger := startOrphanServer(t, false)
	ctx := orphanOperator(tenant)
	seedOrphan(t, ctx, ledger, tenant)

	cleared, err := accounts.ClearOrphanedTurnAdmission(ctx, &service.ClearOrphanedTurnAdmissionRequest{
		TenantID: tenant, AccountID: "acct-1", SessionID: "sess-1",
	})
	require.NoError(t, err)
	require.Equal(t, "sess-1", cleared.Admission.SessionID)

	listed, err := accounts.ListOrphanedTurnAdmissions(ctx, &service.ListOrphanedTurnAdmissionsRequest{TenantID: tenant})
	require.NoError(t, err)
	require.Empty(t, listed.Admissions)
}
