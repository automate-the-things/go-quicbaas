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

package iam

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hasLinksHookStore runs afterHas once, after the first provider link check
// answered, so a test can write a link between the check and the delete.
type hasLinksHookStore struct {
	*hookedLinkStore
	afterHas func()
}

func (h *hasLinksHookStore) HasLinksForProvider(ctx context.Context, tenantID, providerID string) (bool, error) {
	linked, err := h.MemoryFederationStorage.HasLinksForProvider(ctx, tenantID, providerID)
	if hook := h.afterHas; hook != nil {
		h.afterHas = nil
		hook()
	}
	return linked, err
}

// newDeleteRaceManager builds one server's federation manager over the shared
// provider and link stores, with the production link guard over a plain
// account, as the server wires one.
func newDeleteRaceManager(t *testing.T, providers ProviderStorage, links FederationStorage, users *IdentityStore) *DefaultFederationManager {
	t.Helper()
	manager, err := NewFederationManager(
		WithProviderStorage(providers),
		WithLinkStorage(links),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(users),
		WithFederationAuditLogger(newFederationTestAuditLogger()),
		WithFederationLinkTargetGuard(accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}),
	)
	require.NoError(t, err)
	return manager
}

type deleteRaceFixture struct {
	providers *MemoryProviderStorage
	links     *hasLinksHookStore
	users     *IdentityStore
	a, b      *DefaultFederationManager
	provider  *ExternalProvider
	body      *atomic.Value
}

func newDeleteRaceFixture(t *testing.T) *deleteRaceFixture {
	t.Helper()
	f := &deleteRaceFixture{
		providers: NewMemoryProviderStorage(),
		links:     &hasLinksHookStore{hookedLinkStore: &hookedLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}},
		users: NewIdentityStore(IdentityStoreOptions{
			UserStorage: newMockUserStorage(),
			RoleStorage: newMockRoleStorage(),
		}),
		body: &atomic.Value{},
	}
	f.a = newDeleteRaceManager(t, f.providers, f.links, f.users)
	f.b = newDeleteRaceManager(t, f.providers, f.links, f.users)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(f.body.Load().(string)))
	}))
	t.Cleanup(srv.Close)

	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-del"
	provider.UserInfoURL = srv.URL
	provider.ApplyDefaults()
	f.provider = persistTestProvider(t, f.providers, provider)
	return f
}

// link links a new account with the given name through manager B.
func (f *deleteRaceFixture) link(t *testing.T, name string) (uint64, error) {
	t.Helper()
	ctx := context.Background()
	user, err := f.users.CreateUser(ctx, "tenant1", CreateUserOptions{ID: "user-" + name, Email: name + "@example.com", Username: "u" + name})
	require.NoError(t, err)
	f.body.Store(`{"sub":"ext-` + name + `","email":"` + name + `@example.com","email_verified":true,"name":"U"}`)
	return user.ID, f.b.LinkAccount(ctx, user.ID, "tenant1", f.provider.ID, "token-"+name)
}

func (f *deleteRaceFixture) providerLinks(t *testing.T, userID uint64) []*FederatedIdentity {
	t.Helper()
	links, err := f.links.GetLinksByUser(context.Background(), userID)
	require.NoError(t, err)
	var out []*FederatedIdentity
	for _, l := range links {
		if l.ProviderID == f.provider.ID {
			out = append(out, l)
		}
	}
	return out
}

func withoutRolesAssign(ctx context.Context) context.Context {
	return WithCallerGrantDecider(ctx, func(context.Context, string, string) error {
		return errors.New("roles:assign is not held")
	})
}

func requireLinkRefusedProviderChanged(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var changed *ProviderChangedError
	require.ErrorAs(t, err, &changed)
}

// TestDeleteProvider_LinkWrittenBeforeCheck_NeedsGrant: a link another server
// wrote before the delete's link check makes the delete take roles:assign;
// without it the delete is refused, the link stays, and the provider takes
// links again.
func TestDeleteProvider_LinkWrittenBeforeCheck_NeedsGrant(t *testing.T) {
	f := newDeleteRaceFixture(t)
	userID, err := f.link(t, "first")
	require.NoError(t, err)

	err = f.a.DeleteProvider(withoutRolesAssign(context.Background()), "tenant1", f.provider.ID)
	var grantErr *ProviderDeleteGrantError
	require.ErrorAs(t, err, &grantErr)
	assert.Len(t, f.providerLinks(t, userID), 1, "the refused delete keeps the link")

	_, err = f.providers.GetProvider(context.Background(), "tenant1", f.provider.ID)
	require.NoError(t, err, "the refused delete keeps the provider")
	secondID, err := f.link(t, "second")
	require.NoError(t, err, "the refused delete leaves the provider open to links")
	assert.Len(t, f.providerLinks(t, secondID), 1)
}

// TestDeleteProvider_LinkWrittenAfterCheck_IsRefused: a link another server
// tries to write after the delete's link check is refused, so the delete that
// found no link needs no roles:assign and leaves no link behind.
func TestDeleteProvider_LinkWrittenAfterCheck_IsRefused(t *testing.T) {
	f := newDeleteRaceFixture(t)
	var userID uint64
	var linkErr error
	f.links.afterHas = func() { userID, linkErr = f.link(t, "late") }

	require.NoError(t, f.a.DeleteProvider(withoutRolesAssign(context.Background()), "tenant1", f.provider.ID))
	require.NotZero(t, userID, "the hook ran")
	requireLinkRefusedProviderChanged(t, linkErr)
	assert.Empty(t, f.providerLinks(t, userID), "the refused link is gone")
	_, err := f.providers.GetProvider(context.Background(), "tenant1", f.provider.ID)
	require.Error(t, err, "the provider is deleted")
}

// TestDeleteProvider_DuringLinkWrite_LinkRemovesItself: a delete that runs
// between a link writer's provider check and its write finds no link; the
// writer sees the provider gone after its write, removes its link and is
// refused.
func TestDeleteProvider_DuringLinkWrite_LinkRemovesItself(t *testing.T) {
	f := newDeleteRaceFixture(t)
	var deleteErr error
	f.links.beforeCreate = func() {
		deleteErr = f.a.DeleteProvider(withoutRolesAssign(context.Background()), "tenant1", f.provider.ID)
	}

	userID, err := f.link(t, "mid")
	require.NoError(t, deleteErr, "the delete found no link")
	requireLinkRefusedProviderChanged(t, err)
	assert.Empty(t, f.providerLinks(t, userID), "the link written after the delete is gone")
}
