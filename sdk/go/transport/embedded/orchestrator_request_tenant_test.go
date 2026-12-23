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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// newGuardedOrchestratorTransport builds an embedded transport over a real
// orchestration AgentService with its tenant guard set.
func newGuardedOrchestratorTransport(t *testing.T) *Transport {
	t.Helper()
	agentSvc, err := orchestration.NewAgentService(
		orchestration.NewAgentStore(kvstore.NewMemory()),
		map[string]orchestration.AgentBackend{"pool": newPooledTestBackend("acct-a")},
		&embeddedTestLogger{},
	)
	require.NoError(t, err)
	guarded, ok := agentSvc.(interface {
		SetTenantGuard(*orchestration.TenantGuard)
	})
	require.True(t, ok)
	guarded.SetTenantGuard(orchestration.NewTenantGuard(&embeddedTestLogger{}))

	tr, err := New(&orchMock{
		mockQuicBaaS: &mockQuicBaaS{},
		agent:        agentSvc,
		proj:         &fakeProjectService{},
		admin:        &fakeFleetAdminService{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

// tenantSubjectContext is a call authenticated as a subject of tenantID, with no
// other tenant carrier.
func tenantSubjectContext(tenantID string) context.Context {
	return auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID: "alice", Username: "alice", TenantID: tenantID, Authenticated: true,
	})
}

// TestOrchestratorRequestTenant_JobVerbsRefuseAnotherTenant pins review
// finding 1 on go-quicbaas#3107: a subject-only call now passes the
// orchestrator's tenant guard for its own tenant, so a job verb whose request
// names another tenant must be refused before it reaches the guarded service,
// as the gRPC orchestrator refuses it.
func TestOrchestratorRequestTenant_JobVerbsRefuseAnotherTenant(t *testing.T) {
	tr := newGuardedOrchestratorTransport(t)
	ctx := tenantSubjectContext("tenant-a")

	requests := map[string]interface{}{
		"GetJobStatus": &orchestratorSDK.GetJobStatusRequest{TenantID: "tenant-b", JobID: "job-1"},
		"ListJobs":     &orchestratorSDK.ListJobsRequest{TenantID: "tenant-b"},
		"CancelJob":    &orchestratorSDK.CancelJobRequest{TenantID: "tenant-b", JobID: "job-1"},
		"ListTasks":    &orchestratorSDK.ListTasksRequest{TenantID: "tenant-b"},
	}
	for method, req := range requests {
		_, err := tr.Request(ctx, orchestratorServiceName, method, req)
		require.Error(t, err, method)
		assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v", method, err)
	}

	// The caller's own tenant, named or omitted, reaches the guarded service.
	for _, tenantID := range []string{"tenant-a", ""} {
		resp, err := tr.Request(ctx, orchestratorServiceName, "ListJobs",
			&orchestratorSDK.ListJobsRequest{TenantID: tenantID})
		require.NoError(t, err, "tenant %q", tenantID)
		_, ok := resp.(*orchestratorSDK.ListJobsResponse)
		assert.True(t, ok)
	}
}

// TestOrchestratorRequestTenant_StreamRefusesAnotherTenant pins the same
// refusal on the streaming path.
func TestOrchestratorRequestTenant_StreamRefusesAnotherTenant(t *testing.T) {
	tr := newGuardedOrchestratorTransport(t)
	_, err := tr.RequestStream(tenantSubjectContext("tenant-a"), orchestratorServiceName, "SubscribeJobEvents",
		&orchestratorSDK.SubscribeJobEventsRequest{TenantID: "tenant-b", JobID: "job-1"})
	require.Error(t, err)
	assert.True(t, sdkerrors.IsForbidden(err), "got %v", err)
}

// TestOrchestratorRequestTenant_Rules pins the rule itself: the request is
// copied, never changed in place.
func TestOrchestratorRequestTenant_Rules(t *testing.T) {
	bound := orchestration.ContextWithTenant(context.Background(), "tenant-a")
	const op = orchestratorServiceName + "/ListJobs"

	t.Run("omitted tenant is the bound tenant, on a copy", func(t *testing.T) {
		req := &orchestratorSDK.ListJobsRequest{TaskID: "task-1"}
		got, err := orchestratorRequestTenant(bound, orchestratorServiceName, op, req)
		require.NoError(t, err)
		typed, ok := got.(*orchestratorSDK.ListJobsRequest)
		require.True(t, ok)
		assert.Equal(t, "tenant-a", typed.TenantID)
		assert.Equal(t, "task-1", typed.TaskID)
		assert.Empty(t, req.TenantID, "the caller's request must not be changed")
	})

	t.Run("same tenant passes unchanged", func(t *testing.T) {
		req := &orchestratorSDK.ListJobsRequest{TenantID: "tenant-a"}
		got, err := orchestratorRequestTenant(bound, orchestratorServiceName, op, req)
		require.NoError(t, err)
		assert.Same(t, req, got)
	})

	t.Run("another tenant is refused", func(t *testing.T) {
		_, err := orchestratorRequestTenant(bound, orchestratorServiceName, op,
			&orchestratorSDK.ListJobsRequest{TenantID: "tenant-b"})
		var cross *tenantctx.CrossTenantError
		require.True(t, errors.As(err, &cross), "got %v", err)
		assert.Equal(t, "tenant-a", cross.CallerTenant)
		assert.Equal(t, "tenant-b", cross.TargetTenant)
	})

	t.Run("no orchestration tenant bound leaves the request alone", func(t *testing.T) {
		req := &orchestratorSDK.ListJobsRequest{TenantID: "tenant-b"}
		got, err := orchestratorRequestTenant(context.Background(), orchestratorServiceName, op, req)
		require.NoError(t, err)
		assert.Same(t, req, got)
	})

	t.Run("another service leaves the request alone", func(t *testing.T) {
		req := &orchestratorSDK.ListJobsRequest{TenantID: "tenant-b"}
		got, err := orchestratorRequestTenant(bound, "quicbaas.KMS", op, req)
		require.NoError(t, err)
		assert.Same(t, req, got)
	})

	t.Run("a request without a tenant field passes", func(t *testing.T) {
		req := &orchestratorSDK.ListSessionsRequest{Backend: "pool"}
		got, err := orchestratorRequestTenant(bound, orchestratorServiceName, op, req)
		require.NoError(t, err)
		assert.Same(t, req, got)
		got, err = orchestratorRequestTenant(bound, orchestratorServiceName, op, nil)
		require.NoError(t, err)
		assert.Nil(t, got)
	})
}
