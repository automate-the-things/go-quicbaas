//go:build !integration || rest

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
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbmw "github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// currentRoleFixture is a server over an in-memory identity store whose
// system tenant holds one user with the Security Officer role and a role
// binding scoped to the system tenant.
type currentRoleFixture struct {
	s      *Server
	store  *iam.IdentityStore
	userID uint64
	soID   string
}

func newCurrentRoleFixture(t *testing.T) currentRoleFixture {
	t.Helper()
	ctx := context.Background()
	mem := iam.NewMemoryStorage()
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	s := &Server{}
	s.quicBaaSService = &identityStoreService{store: store}
	soID := qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)
	_, err := store.CreateRole(ctx, qrdbsdk.SystemTenantID, iam.CreateRoleOptions{
		ID: soID, Name: qrdbsdk.RoleNameSO, Permissions: []string{"shared_state:write"},
	})
	require.NoError(t, err)
	user, err := store.CreateUser(ctx, qrdbsdk.SystemTenantID, iam.CreateUserOptions{
		Username:  "system-so",
		Email:     "system-so@example.test",
		Roles:     []string{soID},
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	require.NoError(t, store.AddUserRoleBinding(ctx, qrdbsdk.SystemTenantID, user.ID,
		qrdbsdk.RoleBinding{RoleID: soID, TenantID: qrdbsdk.SystemTenantID}))
	return currentRoleFixture{s: s, store: store, userID: user.ID, soID: soID}
}

// loginIdentity is the identity a bearer authenticator builds for a login
// token whose sub is the decimal account ID, marked with its verified uid.
func loginIdentity(userID uint64, roles ...string) *qrdbsdk.Identity {
	return auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject:          strconv.FormatUint(userID, 10),
		TenantID:         qrdbsdk.SystemTenantID,
		Roles:            roles,
		ScopePermissions: []string{"shared_state:write"},
	}, userID)
}

func TestCurrentRoleIdentity_ReadsTheRecord(t *testing.T) {
	f := newCurrentRoleFixture(t)
	presented := loginIdentity(f.userID)
	before := *presented

	got, err := f.s.currentRoleIdentity(context.Background(), presented)
	require.NoError(t, err)
	require.NotSame(t, presented, got)
	assert.Equal(t, []string{f.soID}, got.Roles)
	assert.Equal(t, []qrdbauth.RoleBinding{{RoleID: f.soID, TenantID: qrdbsdk.SystemTenantID}}, got.RoleBindings)
	assert.Equal(t, presented.Subject, got.Subject)
	assert.Equal(t, presented.TenantID, got.TenantID)
	assert.Equal(t, presented.ScopePermissions, got.ScopePermissions)
	assert.Equal(t, before, *presented, "the argument is not mutated")
	assert.Nil(t, presented.Roles)
	assert.Nil(t, presented.RoleBindings)
}

func TestCurrentRoleIdentity_RevokedRoleIsGone(t *testing.T) {
	f := newCurrentRoleFixture(t)
	ctx := context.Background()
	require.NoError(t, f.store.RevokeRole(ctx, qrdbsdk.SystemTenantID, f.userID, f.soID))
	require.NoError(t, f.store.RemoveUserRoleBinding(ctx, qrdbsdk.SystemTenantID, f.userID,
		qrdbsdk.RoleBinding{RoleID: f.soID, TenantID: qrdbsdk.SystemTenantID}))

	for name, presented := range map[string]*qrdbsdk.Identity{
		"without the role": loginIdentity(f.userID),
		"carrying it":      loginIdentity(f.userID, f.soID),
	} {
		got, err := f.s.currentRoleIdentity(ctx, presented)
		require.NoError(t, err, name)
		assert.NotContains(t, got.Roles, f.soID, name)
		assert.Empty(t, got.RoleBindings, name)
	}
}

func TestCurrentRoleIdentity_UnchangedWithoutUID(t *testing.T) {
	f := newCurrentRoleFixture(t)
	ctx := context.Background()

	got, err := f.s.currentRoleIdentity(ctx, nil)
	require.NoError(t, err)
	assert.Nil(t, got)

	unmarked := &qrdbsdk.Identity{Subject: "system-so", TenantID: qrdbsdk.SystemTenantID, Roles: []string{"r"}}
	got, err = f.s.currentRoleIdentity(ctx, unmarked)
	require.NoError(t, err)
	assert.Same(t, unmarked, got)

	noUID := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "app", TenantID: qrdbsdk.SystemTenantID}, 0)
	got, err = f.s.currentRoleIdentity(ctx, noUID)
	require.NoError(t, err)
	assert.Same(t, noUID, got)
}

func TestCurrentRoleIdentity_UnknownUserHasNoRoles(t *testing.T) {
	f := newCurrentRoleFixture(t)
	presented := loginIdentity(f.userID+1000, f.soID)
	presented.RoleBindings = []qrdbauth.RoleBinding{{RoleID: f.soID, TenantID: qrdbsdk.SystemTenantID}}

	got, err := f.s.currentRoleIdentity(context.Background(), presented)
	require.NoError(t, err)
	assert.Nil(t, got.Roles)
	assert.Nil(t, got.RoleBindings)
	assert.Equal(t, []string{f.soID}, presented.Roles, "the argument is not mutated")
}

func TestCurrentRoleIdentity_StoreUnavailable(t *testing.T) {
	presented := loginIdentity(42)
	storeErr := errors.New("store down")
	cases := map[string]service.QuicBaaS{
		"no accessor": nil,
		"nil store":   &identityStoreService{},
		"store error": &identityStoreService{err: storeErr},
	}
	for name, svc := range cases {
		s := &Server{}
		s.quicBaaSService = svc
		got, err := s.currentRoleIdentity(context.Background(), presented)
		var unavailable *qrdbmw.StoreUnavailableError
		assert.Truef(t, errors.As(err, &unavailable), "%s: got %v, want a StoreUnavailableError", name, err)
		assert.Nil(t, got, name)
	}

	t.Run("a lookup error", func(t *testing.T) {
		f := newCurrentRoleFixture(t)
		bad := loginIdentity(f.userID)
		bad.TenantID = ""
		got, err := f.s.currentRoleIdentity(context.Background(), bad)
		var unavailable *qrdbmw.StoreUnavailableError
		assert.Truef(t, errors.As(err, &unavailable), "got %v, want a StoreUnavailableError", err)
		assert.Nil(t, got)
	})
}
