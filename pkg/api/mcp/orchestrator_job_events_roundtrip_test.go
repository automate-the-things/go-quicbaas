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

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// TestMCPGetJobStatus_EventsReachTheSDK drives quicbaas_orchestrator_get_job_status
// through a real MCP server into the SDK client: a job's audit trail must come
// back whole and in order, and a job without one must read back as empty.
func TestMCPGetJobStatus_EventsReachTheSDK(t *testing.T) {
	fixture := []orchestration.JobAuditEvent{
		{Timestamp: 1700000000, Type: "job_started", Details: "started"},
		{Timestamp: 1700000100, Type: "job_completed", Details: "done"},
	}

	cases := []struct {
		name   string
		events []orchestration.JobAuditEvent
	}{
		{name: "recorded trail", events: fixture},
		{name: "no events", events: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fleetMockAgentService{}
			svc.getJobStatusFn = func(_ context.Context, _, jobID string) (*orchestration.JobStatus, error) {
				return &orchestration.JobStatus{
					JobID:  jobID,
					State:  orchestration.JobStateCompleted,
					Events: tc.events,
				}, nil
			}
			client := serveRegistryOverMCP(t, newFleetRegistry(t, svc), "quicbaas_orchestrator_get_job_status")

			st, err := client.GetJobStatus(context.Background(),
				&orchestrator.GetJobStatusRequest{TenantID: "t1", JobID: "job-1"})
			require.NoError(t, err)
			require.Equal(t, "job-1", st.JobID)
			require.Len(t, st.Events, len(tc.events))
			for i, want := range tc.events {
				got := st.Events[i]
				require.Equal(t, want.Timestamp, got.Timestamp, "event %d timestamp", i)
				require.Equal(t, want.Type, got.Type, "event %d type", i)
				require.Equal(t, want.Details, got.Details, "event %d details", i)
			}
		})
	}
}
