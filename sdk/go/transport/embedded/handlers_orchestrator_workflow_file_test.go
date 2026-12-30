// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// TestEmbedded_StartJobRefusesAWorkflowFile: the in-process transport the CLI
// drives refuses a workflow_file as invalid input, as REST, gRPC, MCP and the
// Unix socket do, and the service never sees the request. The CLI reads a
// workflow file itself, registers it and starts the job by name.
func TestEmbedded_StartJobRefusesAWorkflowFile(t *testing.T) {
	agent := &mockAgentSvcForFields{}
	svc := &mockQuicBaaSForInfer{agentSvc: agent}

	resp, err := handleOrchestratorStartJob(context.Background(), svc, &orchestratorSDK.StartJobRequest{
		TenantID: "tenant-a", Description: "build the thing", WorkflowFile: "/etc/passwd",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.True(t, errors.Is(err, orchestration.ErrInvalidInput), "got %v, want invalid input", err)
	assert.Contains(t, err.Error(), "workflow_file is not accepted")
	assert.Nil(t, agent.startJobReq, "the service must not see a start-job that names a workflow_file")
}
