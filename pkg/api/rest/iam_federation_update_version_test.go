//go:build rest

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

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// newProviderUpdateHandler serves UpdateProvider over the real federation
// manager, whose UpdateProvider refuses an update that does not carry the
// version it reads. wrap, when set, wraps the manager the handler sees.
func newProviderUpdateHandler(t *testing.T, wrap func(iam.FederationManager) iam.FederationManager) (*IAMHandler, *iam.MemoryProviderStorage) {
	t.Helper()
	providers := iam.NewMemoryProviderStorage()
	mgr, err := iam.NewFederationManager(
		iam.WithProviderStorage(providers),
		iam.WithLinkStorage(iam.NewMemoryFederationStorage()),
		iam.WithStateStorage(iam.NewMemoryStateStorage()),
		iam.WithFederationIdentityStore(iam.NewIdentityStore(iam.IdentityStoreOptions{})),
	)
	require.NoError(t, err)
	require.NoError(t, providers.CreateProvider(context.Background(), rebindRESTProvider()))
	var seen iam.FederationManager = mgr
	if wrap != nil {
		seen = wrap(mgr)
	}
	server := &Server{service: &realFederationService{
		mockServiceWithFederation: &mockServiceWithFederation{auditLogger: &mockAuditLogger{}},
		mgr:                       seen,
	}}
	server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{})
	return NewIAMHandler(IAMHandlerDependencies{Server: server}), providers
}

func TestUpdateProvider_RealManager_Succeeds(t *testing.T) {
	handler, providers := newProviderUpdateHandler(t, nil)
	before, err := providers.GetProvider(context.Background(), "tenant123", "prov_idp")
	require.NoError(t, err)
	beforeUpdated := before.Updated

	newName := "renamed"
	rec := httptest.NewRecorder()
	handler.UpdateProvider(rec, rebindUpdateRequest(t, UpdateProviderOptions{Name: &newName}))

	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	stored, err := providers.GetProvider(context.Background(), "tenant123", "prov_idp")
	require.NoError(t, err)
	assert.Equal(t, "renamed", stored.Name)
	assert.True(t, stored.Updated.After(beforeUpdated), "the manager stamps a later Updated")
}

// concurrentChangeManager returns the provider it reads once and, before the
// handler writes, updates the stored provider through the real manager, as a
// concurrent writer would.
type concurrentChangeManager struct {
	iam.FederationManager
	t    *testing.T
	done bool
}

func (m *concurrentChangeManager) GetProvider(ctx context.Context, tenantID, providerID string) (*iam.ExternalProvider, error) {
	read, err := m.FederationManager.GetProvider(ctx, tenantID, providerID)
	if err != nil || m.done {
		return read, err
	}
	m.done = true
	snapshot := *read
	concurrent := *read
	concurrent.Name = "concurrent"
	require.NoError(m.t, m.FederationManager.UpdateProvider(ctx, &concurrent))
	return &snapshot, nil
}

func TestUpdateProvider_RealManager_ConcurrentChangeConflicts(t *testing.T) {
	handler, providers := newProviderUpdateHandler(t, func(mgr iam.FederationManager) iam.FederationManager {
		return &concurrentChangeManager{FederationManager: mgr, t: t}
	})

	newName := "renamed"
	rec := httptest.NewRecorder()
	handler.UpdateProvider(rec, rebindUpdateRequest(t, UpdateProviderOptions{Name: &newName}))

	require.Equal(t, http.StatusConflict, rec.Code, "body: %s", rec.Body.String())
	stored, err := providers.GetProvider(context.Background(), "tenant123", "prov_idp")
	require.NoError(t, err)
	assert.Equal(t, "concurrent", stored.Name, "the concurrent change stays; the stale update is refused")
}
