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
	"sort"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tenantCarrier binds a tenant onto a context through one of the four
// carriers an embedded call reads (go-quicbaas#3107).
type tenantCarrier struct {
	name string
	bind func(ctx context.Context, tenantID string) context.Context
}

var tenantCarriers = []tenantCarrier{
	{"qrdb-tenant", func(ctx context.Context, tenantID string) context.Context {
		return tenantctx.WithTenant(ctx, tenantID)
	}},
	{"sdk-tenant", func(ctx context.Context, tenantID string) context.Context {
		return transport.ContextWithTenant(ctx, tenantID)
	}},
	{"subject", func(ctx context.Context, tenantID string) context.Context {
		return auth.SubjectIntoContext(ctx, interfaces.Subject{
			ID: "user-" + tenantID, Username: "user-" + tenantID, TenantID: tenantID, Authenticated: true,
		})
	}},
	{"qrdb-identity", func(ctx context.Context, tenantID string) context.Context {
		return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "user-" + tenantID, TenantID: tenantID})
	}},
}

// orchestratorKeys returns the sorted Orchestrator methods of handlers.
func orchestratorKeys[H any](handlers map[string]H) []string {
	keys := make([]string, 0)
	for key := range handlers {
		if strings.HasPrefix(key, orchestratorServiceName+"/") {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// TestCallTenant_DisagreeingCarriersRefusedOnEveryOrchestratorMethod asserts
// a call whose tenant carriers name different tenants is refused with a
// permission error, for every carrier pair (in both orders) and every
// embedded orchestrator method, unary and streaming. The service is never
// reached: the refusal comes before any handler runs.
func TestCallTenant_DisagreeingCarriersRefusedOnEveryOrchestratorMethod(t *testing.T) {
	tr, err := New(&mockQuicBaaS{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	unary := orchestratorKeys(unaryHandlers)
	stream := orchestratorKeys(streamHandlers)
	require.NotEmpty(t, unary)
	require.NotEmpty(t, stream)

	for _, first := range tenantCarriers {
		for _, second := range tenantCarriers {
			if first.name == second.name {
				continue
			}
			t.Run(first.name+"+"+second.name, func(t *testing.T) {
				ctx := second.bind(first.bind(context.Background(), "tenant-a"), "tenant-b")
				for _, key := range unary {
					method := strings.TrimPrefix(key, orchestratorServiceName+"/")
					resp, err := tr.Request(ctx, orchestratorServiceName, method, struct{}{})
					assert.Nil(t, resp, key)
					assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v", key, err)
				}
				for _, key := range stream {
					method := strings.TrimPrefix(key, orchestratorServiceName+"/")
					s, err := tr.RequestStream(ctx, orchestratorServiceName, method, struct{}{})
					assert.Nil(t, s, key)
					assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v", key, err)
				}
			})
		}
	}
}

// TestCallTenant_AgreeingCarriersBindTheirTenant asserts carriers that name
// the same tenant are accepted and the call acts for that tenant, and that a
// subject-only call acts for the subject's tenant rather than the default.
func TestCallTenant_AgreeingCarriersBindTheirTenant(t *testing.T) {
	tr := &Transport{defaultTenant: "tenant-default"}

	ctx := context.Background()
	for _, carrier := range tenantCarriers {
		ctx = carrier.bind(ctx, "tenant-a")
	}
	got, err := tr.callTenant(ctx, "op")
	require.NoError(t, err)
	tenantID, err := tenantctx.FromContext(inProcessTenant(got), "op")
	require.NoError(t, err)
	assert.Equal(t, "tenant-a", tenantID)

	for _, carrier := range tenantCarriers {
		t.Run(carrier.name+"-only", func(t *testing.T) {
			got, err := tr.callTenant(carrier.bind(context.Background(), "tenant-a"), "op")
			require.NoError(t, err)
			tenantID := tenantctx.SystemTenantID
			if bound, ok := tenantctx.Lookup(got); ok {
				tenantID = bound
			} else if named := transport.TenantFromContext(got); named != "" {
				tenantID = named
			}
			assert.Equal(t, "tenant-a", tenantID)
		})
	}
}

// TestCallTenant_TenantlessSubjectRefusedOnEveryOrchestratorMethod asserts an
// authenticated subject with no tenant, on a call that names no tenant
// otherwise and a transport with no default tenant, is refused with a
// permission error on every embedded orchestrator method, unary and
// streaming, instead of acting for the system tenant.
func TestCallTenant_TenantlessSubjectRefusedOnEveryOrchestratorMethod(t *testing.T) {
	tr, err := New(&mockQuicBaaS{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	unary := orchestratorKeys(unaryHandlers)
	stream := orchestratorKeys(streamHandlers)
	require.NotEmpty(t, unary)
	require.NotEmpty(t, stream)

	ctx := auth.SubjectIntoContext(context.Background(),
		interfaces.Subject{ID: "agent", Username: "agent", Authenticated: true})
	for _, key := range unary {
		method := strings.TrimPrefix(key, orchestratorServiceName+"/")
		resp, err := tr.Request(ctx, orchestratorServiceName, method, struct{}{})
		assert.Nil(t, resp, key)
		assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v", key, err)
	}
	for _, key := range stream {
		method := strings.TrimPrefix(key, orchestratorServiceName+"/")
		s, err := tr.RequestStream(ctx, orchestratorServiceName, method, struct{}{})
		assert.Nil(t, s, key)
		assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v", key, err)
	}
}

// TestCallTenant_TenantlessSubjectWithANamedTenantIsAccepted asserts a
// tenantless authenticated subject is still accepted when another carrier
// names the call, that the transport's default tenant does not stand in for
// the tenant its credential lacks (it is refused, as
// TestEmbeddedOrchestrator_TenantlessSubjectIsRefused proves end to end), and
// that an unauthenticated tenantless subject is not refused.
func TestCallTenant_TenantlessSubjectWithANamedTenantIsAccepted(t *testing.T) {
	subject := interfaces.Subject{ID: "agent", Username: "agent", Authenticated: true}

	t.Run("sdk-tenant", func(t *testing.T) {
		ctx := auth.SubjectIntoContext(transport.ContextWithTenant(context.Background(), "tenant-a"), subject)
		_, err := (&Transport{}).callTenant(ctx, "op")
		require.NoError(t, err)
	})
	t.Run("qrdb-tenant", func(t *testing.T) {
		ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "tenant-a"), subject)
		_, err := (&Transport{}).callTenant(ctx, "op")
		require.NoError(t, err)
	})
	t.Run("default-tenant-refused", func(t *testing.T) {
		ctx := auth.SubjectIntoContext(context.Background(), subject)
		got, err := (&Transport{defaultTenant: "tenant-default"}).callTenant(ctx, "op")
		assert.ErrorContains(t, err, "forbidden")
		assert.Nil(t, got)
	})
	t.Run("unauthenticated", func(t *testing.T) {
		ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "agent"})
		_, err := (&Transport{}).callTenant(ctx, "op")
		require.NoError(t, err)
	})
}

// TestCallTenant_ResolvedTenantReachesOrchestrationKey asserts the tenant a
// call resolves, from any single carrier or the transport's default tenant,
// is bound under the orchestrator's own key, and that a call with no carrier
// and no default tenant binds none.
func TestCallTenant_ResolvedTenantReachesOrchestrationKey(t *testing.T) {
	for _, carrier := range tenantCarriers {
		t.Run(carrier.name, func(t *testing.T) {
			got, err := (&Transport{}).callTenant(carrier.bind(context.Background(), "tenant-a"), "op")
			require.NoError(t, err)
			assert.Equal(t, "tenant-a", orchestration.TenantFromContext(got))
		})
	}
	t.Run("default-tenant", func(t *testing.T) {
		got, err := (&Transport{defaultTenant: "tenant-default"}).callTenant(context.Background(), "op")
		require.NoError(t, err)
		assert.Equal(t, "tenant-default", orchestration.TenantFromContext(got))
	})
	t.Run("no-carrier", func(t *testing.T) {
		got, err := (&Transport{}).callTenant(context.Background(), "op")
		require.NoError(t, err)
		assert.Equal(t, "", orchestration.TenantFromContext(got))
	})
}

// TestCallTenant_DisagreeingOrchestrationKeyRefusedOnEveryOrchestratorMethod
// asserts a call whose orchestrator tenant binding names another tenant than
// its carriers is refused with a permission error, for every carrier and
// every embedded orchestrator method, unary and streaming.
func TestCallTenant_DisagreeingOrchestrationKeyRefusedOnEveryOrchestratorMethod(t *testing.T) {
	tr, err := New(&mockQuicBaaS{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	unary := orchestratorKeys(unaryHandlers)
	stream := orchestratorKeys(streamHandlers)
	require.NotEmpty(t, unary)
	require.NotEmpty(t, stream)

	for _, carrier := range tenantCarriers {
		t.Run(carrier.name, func(t *testing.T) {
			ctx := carrier.bind(orchestration.ContextWithTenant(context.Background(), "tenant-b"), "tenant-a")
			for _, key := range unary {
				method := strings.TrimPrefix(key, orchestratorServiceName+"/")
				resp, err := tr.Request(ctx, orchestratorServiceName, method, struct{}{})
				assert.Nil(t, resp, key)
				assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v", key, err)
			}
			for _, key := range stream {
				method := strings.TrimPrefix(key, orchestratorServiceName+"/")
				s, err := tr.RequestStream(ctx, orchestratorServiceName, method, struct{}{})
				assert.Nil(t, s, key)
				assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v", key, err)
			}
		})
	}
}

// TestCallTenant_SubjectOnlySpawnSessionPassesTheTenantGuard asserts a
// SpawnSession call whose only carrier is the authenticated subject passes a
// wired tenant guard and files its session under the subject's tenant, not
// the system tenant.
func TestCallTenant_SubjectOnlySpawnSessionPassesTheTenantGuard(t *testing.T) {
	backend := newPooledTestBackend("acct-a")
	store := orchestration.NewAgentStore(kvstore.NewMemory())
	agentSvc, err := orchestration.NewAgentService(
		store,
		map[string]orchestration.AgentBackend{"pool": backend},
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

	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID: "alice", Username: "alice", TenantID: "tenant-a", Authenticated: true,
	})
	resp, err := tr.Request(ctx, "quicbaas.Orchestrator", "SpawnSession",
		&orchestratorSDK.SpawnSessionRequest{
			Backend:      "pool",
			WorkDir:      "/e2e",
			AccountAuto:  true,
			AccountAllow: []string{"acct-a"},
		})
	require.NoError(t, err)
	spawn, ok := resp.(*orchestratorSDK.SpawnSessionResponse)
	require.True(t, ok)
	require.NotEmpty(t, spawn.SessionID)

	_, err = store.GetSession(orchestration.ContextWithTenant(context.Background(), "tenant-a"), "tenant-a", spawn.SessionID)
	require.NoError(t, err)
	_, err = store.GetSession(orchestration.ContextWithTenant(context.Background(), "system"), "system", spawn.SessionID)
	assert.Error(t, err)
}
