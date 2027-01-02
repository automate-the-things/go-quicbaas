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
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/tenantpolicy"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The started daemon holds a tenant to the limits of its signed spend
// document, and to no other tenant's.
func TestStartOrchestration_SignedSpendDocumentBoundsItsTenant(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Orchestration.Enabled = true
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { closeStartedService(t, srv) })
	require.NoError(t, srv.startService())
	srv.kmsManager = policyDocsKMSForTest(t)

	type ledgerHolder interface {
		ConsumptionLedger() orchestration.ConsumptionLedger
	}
	var ledger orchestration.ConsumptionLedger
	srv.orchSweepStarting = func(sweeper jobSweeper) {
		if holder, ok := sweeper.(ledgerHolder); ok {
			ledger = holder.ConsumptionLedger()
		}
	}
	require.NoError(t, srv.startOrchestration())
	t.Cleanup(func() { srv.stopTaskSourcePoller(); srv.stopTaskDispatcher(); srv.stopOrchestrationSweeps() })
	require.NotNil(t, ledger)
	require.NotNil(t, srv.orchScopeSpend)

	const bounded, unbounded = "acme", "globex"
	_, err := srv.policyDocuments().Put(tenantctx.WithTenant(context.Background(), bounded), bounded, policy.Document{
		Kind: policy.KindSpend, Name: tenantpolicy.DocumentName, Tenant: bounded, Version: 1,
		Spec: json.RawMessage(`{"windows":[{"name":"daily","size":86400000000000,"max_tokens":1000}]}`),
	})
	require.NoError(t, err)

	now := time.Now().UTC()
	verdicts := map[string]orchestration.ScopeSpendVerdict{}
	for _, tenant := range []string{bounded, unbounded} {
		ctx := orchestration.ContextWithTenant(context.Background(), tenant)
		require.NoError(t, ledger.Record(ctx, orchestration.ConsumptionEntry{
			EntryID: "turn-" + tenant, TenantID: tenant, ProjectID: "p1",
			Engine: "claude", Model: "claude-opus", Outcome: orchestration.ConsumptionOutcomeSuccess,
			InputTokens: 2000, OccurredAt: now.Add(-time.Minute),
		}))
		verdict, spendErr := srv.orchScopeSpend.ScopeSpend(context.Background(),
			&orchestration.Project{ID: "p1", TenantID: tenant}, now)
		require.NoError(t, spendErr)
		verdicts[tenant] = verdict
	}

	require.True(t, verdicts[bounded].Deferred, "the signed spend document does not bound its tenant")
	require.Equal(t, orchestration.AdmissionAxisTenantSpend, verdicts[bounded].Axis)
	require.Equal(t, "daily", verdicts[bounded].Decision.Window)
	require.False(t, verdicts[unbounded].Deferred, "a tenant without a spend document is held to another tenant's")
}
