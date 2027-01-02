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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The maintenance sweep beats this node's presence from the consumption
// ledger, which the service holds in a field its setters write without a
// lock. The sweep goroutine therefore starts only once that ledger is
// installed: a first sweep that ran before the assignment would race it.
func TestStartOrchestration_SweepStartsAfterTheLedgerIsInstalled(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Orchestration.Enabled = true
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { closeStartedService(t, srv) })
	require.NoError(t, srv.startService())

	type ledgerHolder interface {
		ConsumptionLedger() orchestration.ConsumptionLedger
	}
	started, sawLedger := false, false
	srv.orchSweepStarting = func(sweeper jobSweeper) {
		started = true
		if holder, ok := sweeper.(ledgerHolder); ok {
			sawLedger = holder.ConsumptionLedger() != nil
		}
	}

	require.NoError(t, srv.startOrchestration())
	t.Cleanup(func() { srv.stopTaskSourcePoller(); srv.stopTaskDispatcher(); srv.stopOrchestrationSweeps() })

	require.True(t, started, "the maintenance sweep did not start")
	require.True(t, sawLedger, "the maintenance sweep started before the consumption ledger was installed")
}
