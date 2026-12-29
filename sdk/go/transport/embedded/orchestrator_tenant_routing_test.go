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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func orchSubjectCtx(tenantID string) context.Context {
	return auth.SubjectIntoContext(context.Background(),
		interfaces.Subject{ID: "u1", Username: "u1", TenantID: tenantID, Authenticated: true})
}

func newWitnessTransport(t *testing.T, opts ...Option) (*Transport, *tenantWitnessAgentService) {
	t.Helper()
	witness := &tenantWitnessAgentService{
		fakeAgentService: &fakeAgentService{},
		log:              orchestration.NewMemorySessionEventLog(),
	}
	tr, err := New(&orchMock{
		mockQuicBaaS: &mockQuicBaaS{},
		agent:        witness,
		proj:         &fakeProjectService{},
		admin:        &fakeFleetAdminService{},
	}, opts...)
	require.NoError(t, err)
	return tr, witness
}

func requireForbidden(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var qbErr *sdkerrors.QBError
	require.True(t, errors.As(err, &qbErr), "want a QBError, got %T: %v", err, err)
	assert.Equal(t, sdkerrors.CodeForbidden, qbErr.Code)
}

// TestEmbeddedOrchestrator_AuthenticatedSystemCallerCannotNameAnotherTenant
// pins tenantctx.Target's rule on the orchestrator handlers: a caller
// authenticated in the system tenant, by a bound tenant, a go-qrdb identity
// or a subject, may not act for another tenant through a request field. Only
// the in-process platform caller (no tenant source at all) may.
func TestEmbeddedOrchestrator_AuthenticatedSystemCallerCannotNameAnotherTenant(t *testing.T) {
	system := tenantctx.SystemTenantID
	refused := []struct {
		name string
		ctx  context.Context
	}{
		{"bound system tenant", tenantctx.WithTenant(context.Background(), system)},
		{"system identity", qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "admin", TenantID: system})},
		{"system subject", orchSubjectCtx(system)},
		{"named system tenant", transport.ContextWithTenant(context.Background(), system)},
	}
	requests := []struct {
		method string
		req    any
	}{
		{"GetTask", &orchestratorSDK.GetTaskRequest{TenantID: "acme", TaskID: "t1"}},
		{"DeleteTask", &orchestratorSDK.DeleteTaskRequest{TenantID: "acme", TaskID: "t1"}},
		{"GetSessionConversation", &orchestratorSDK.GetSessionConversationRequest{TenantID: "acme", SessionID: "s1"}},
	}
	for _, c := range refused {
		for _, r := range requests {
			t.Run(c.name+"/"+r.method, func(t *testing.T) {
				tr, witness := newWitnessTransport(t)
				_, err := tr.Request(c.ctx, "quicbaas.Orchestrator", r.method, r.req)
				requireForbidden(t, err)
				assert.Empty(t, witness.seen, "a refused cross-tenant call reached the service")
			})
		}
	}

	t.Run("the platform caller acts for the named tenant", func(t *testing.T) {
		tr, witness := newWitnessTransport(t)
		_, err := tr.Request(context.Background(), "quicbaas.Orchestrator", "GetTask",
			&orchestratorSDK.GetTaskRequest{TenantID: "acme", TaskID: "t1"})
		if err != nil {
			var qbErr *sdkerrors.QBError
			require.True(t, errors.As(err, &qbErr))
			assert.NotEqual(t, sdkerrors.CodeForbidden, qbErr.Code, "the platform caller was refused: %v", err)
		}
		require.NotEmpty(t, witness.seen)
		assert.Equal(t, "acme", witness.seen[0])
		assert.Equal(t, "acme", witness.seenStorage[0])
	})

	t.Run("a system caller naming its own tenant is served", func(t *testing.T) {
		tr, witness := newWitnessTransport(t)
		_, _ = tr.Request(orchSubjectCtx(system), "quicbaas.Orchestrator", "GetTask",
			&orchestratorSDK.GetTaskRequest{TenantID: system, TaskID: "t1"})
		require.NotEmpty(t, witness.seen)
		assert.Equal(t, system, witness.seen[0])
	})
}

// TestOrchestratorTenantContext_SystemBindingIsNotThePlatformCaller pins the
// handler-level rule: a bound system tenant without the transport's platform
// mark is refused another tenant; with the mark it acts for that tenant.
func TestOrchestratorTenantContext_SystemBindingIsNotThePlatformCaller(t *testing.T) {
	const op = "orchestrator.test"
	bound := tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID)

	_, err := orchestratorTenantContext(bound, op, "acme")
	require.Error(t, err)
	var cross *tenantctx.CrossTenantError
	assert.True(t, errors.As(err, &cross), "want a CrossTenantError, got %T: %v", err, err)

	got, err := orchestratorTenantContext(inProcessTenant(context.Background()), op, "acme")
	require.NoError(t, err)
	tenantID, ok := tenantctx.Lookup(got)
	require.True(t, ok)
	assert.Equal(t, "acme", tenantID)
	assert.Equal(t, "acme", orchestration.TenantFromContext(got))
}

// TestTransport_SubjectTenantWinsOverTheDefaultTenant proves an authenticated
// subject's tenant is a tenant source of its own: the transport's default
// tenant never replaces it, and a named tenant that differs from it is
// refused.
// Not parallel: it swaps an entry of the package-level handler map.
func TestTransport_SubjectTenantWinsOverTheDefaultTenant(t *testing.T) {
	const key = "test.SubjectProbe/Record"
	var bound string
	var ran bool
	unaryHandlers[key] = func(ctx context.Context, _ service.QuicBaaS, _ interface{}) (interface{}, error) {
		ran = true
		bound, _ = tenantctx.Lookup(ctx)
		return struct{}{}, nil
	}
	t.Cleanup(func() { delete(unaryHandlers, key) })

	tr, err := New(&testutil.MockQuicBaaS{}, WithDefaultTenant("beta"))
	require.NoError(t, err)

	t.Run("subject tenant over default", func(t *testing.T) {
		bound, ran = "", false
		_, err := tr.Request(orchSubjectCtx("acme"), "test.SubjectProbe", "Record", struct{}{})
		require.NoError(t, err)
		require.True(t, ran)
		assert.Equal(t, "acme", bound)
	})

	t.Run("named tenant that differs from the subject is refused", func(t *testing.T) {
		bound, ran = "", false
		ctx := transport.ContextWithTenant(orchSubjectCtx("acme"), "beta")
		_, err := tr.Request(ctx, "test.SubjectProbe", "Record", struct{}{})
		require.Error(t, err)
		assert.False(t, ran, "a conflicting call reached the handler")
	})

	t.Run("subject without a tenant does not take the default", func(t *testing.T) {
		bound, ran = "", false
		_, err := tr.Request(orchSubjectCtx(""), "test.SubjectProbe", "Record", struct{}{})
		require.Error(t, err)
		assert.False(t, ran, "a tenantless subject reached the handler")
	})

	t.Run("the default orchestrator call of a subject reads the subject's tasks", func(t *testing.T) {
		otr, witness := newWitnessTransport(t, WithDefaultTenant("beta"))
		_, _ = otr.Request(orchSubjectCtx("acme"), "quicbaas.Orchestrator", "GetTask",
			&orchestratorSDK.GetTaskRequest{TaskID: "t1"})
		require.NotEmpty(t, witness.seen)
		assert.Equal(t, "acme", witness.seen[0])
		assert.Equal(t, "acme", witness.seenStorage[0])
	})
}

// TestEmbeddedGetSessionConversation_OmittedTenantReadsTheCallersTranscript
// seeds one shared log with a transcript for the same session ID in the
// caller's tenant and in the system tenant. A request that omits tenant_id
// must read the caller's, never the system namespace.
func TestEmbeddedGetSessionConversation_OmittedTenantReadsTheCallersTranscript(t *testing.T) {
	const sessionID = "s1"
	log := orchestration.NewMemorySessionEventLog()
	ctx := context.Background()
	for tenantID, prompt := range map[string]string{
		"acme":                   "acme prompt",
		tenantctx.SystemTenantID: "system prompt",
	} {
		require.NoError(t, log.PutMeta(ctx, &orchestration.SessionMeta{SessionID: sessionID, TenantID: tenantID}))
		require.NoError(t, orchestration.AppendNextSessionEvent(ctx, log, &orchestration.SessionEvent{
			SessionID: sessionID, TenantID: tenantID,
			Kind:   orchestration.KindPromptSubmitted,
			Prompt: &orchestration.PromptSubmittedPayload{Prompt: prompt},
		}))
	}
	tr, err := New(&orchMock{
		mockQuicBaaS: &mockQuicBaaS{},
		agent:        &loggingFakeAgentService{fakeAgentService: &fakeAgentService{}, log: log},
		proj:         &fakeProjectService{},
		admin:        &fakeFleetAdminService{},
	})
	require.NoError(t, err)

	resp, err := tr.Request(transport.ContextWithTenant(ctx, "acme"), "quicbaas.Orchestrator",
		"GetSessionConversation", &orchestratorSDK.GetSessionConversationRequest{SessionID: sessionID})
	require.NoError(t, err)
	page, ok := resp.(*orchestratorSDK.GetSessionConversationResponse)
	require.Truef(t, ok, "response is %T", resp)
	assert.Equal(t, "acme", page.TenantID)
	require.Len(t, page.Turns, 1)
	assert.Equal(t, "acme prompt", page.Turns[0].Text)
}
