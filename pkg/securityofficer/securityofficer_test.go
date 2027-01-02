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

package securityofficer

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
)

// storedOfficerID is the identifier the test role store keeps the system
// Security Officer role under.
const storedOfficerID = "stored-security-officer"

// nameOnlyStore answers the Security Officer's name and nothing else: it
// cannot read the roles an account holds.
type nameOnlyStore struct{}

func (nameOnlyStore) GetRoleByName(_ context.Context, tenantID, name string) (*role.Role, error) {
	if tenantID == qrdbsdk.SystemTenantID && name == qrdbsdk.RoleNameSO {
		return &role.Role{ID: storedOfficerID, Name: name, TenantID: tenantID}, nil
	}
	return nil, &role.RoleNotFoundError{}
}

// accountStore is nameOnlyStore plus the roles each system-tenant account
// holds now.
type accountStore struct {
	nameOnlyStore
	accounts map[uint64][]string
}

func (s accountStore) StoredRoleIDs(_ context.Context, tenantID string, userID uint64) ([]string, error) {
	if tenantID != qrdbsdk.SystemTenantID {
		return nil, nil
	}
	return s.accounts[userID], nil
}

func requireDenied(t *testing.T, err error) {
	t.Helper()
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, ReasonRoleMissing, denied.Reason)
}

// A token that carried no verified uid names no account, so the stored
// officer role ID it presents admits nothing. An identity no token
// authenticated is still decided by the roles its authenticator resolved.
func TestRequire_UnboundTokenIsDeniedWhateverRolesItPresents(t *testing.T) {
	ctx := context.Background()
	for name, roles := range map[string]qrdbsdk.RoleNameResolver{
		"name only":    nameOnlyStore{},
		"with account": accountStore{accounts: map[uint64][]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			unbound := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "app", TenantID: qrdbsdk.SystemTenantID,
				Roles: []string{storedOfficerID}}, 0)
			require.True(t, auth.IsUnboundTokenSubject(unbound))
			requireDenied(t, Require(ctx, unbound, "shared_state", "manage", roles))

			resolved := &qrdbsdk.Identity{Subject: "officer", TenantID: qrdbsdk.SystemTenantID, Roles: []string{storedOfficerID}}
			require.False(t, auth.IsTokenSubject(resolved))
			assert.NoError(t, Require(ctx, resolved, "shared_state", "manage", roles))
		})
	}
}

// uncalledStore fails the test when a role or an account is read from it.
type uncalledStore struct{ t *testing.T }

func (s uncalledStore) GetRoleByName(context.Context, string, string) (*role.Role, error) {
	s.t.Error("the role store was asked for a role")
	return nil, errStoreDown
}

func (s uncalledStore) StoredRoleIDs(context.Context, string, uint64) ([]string, error) {
	s.t.Error("the role store was asked for an account's roles")
	return nil, errStoreDown
}

// errStoreDown is the error of a role store that cannot answer.
var errStoreDown = errors.New("role store down")

// A token that names no account is refused without the role store: the answer
// is a denial while the store is down or not wired, and not "unresolved".
func TestRequire_UnboundTokenIsDeniedWithoutTheRoleStore(t *testing.T) {
	ctx := context.Background()
	for name, roles := range map[string]qrdbsdk.RoleNameResolver{
		"store down":     uncalledStore{t: t},
		"no store wired": nil,
	} {
		t.Run(name, func(t *testing.T) {
			unbound := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "app", TenantID: qrdbsdk.SystemTenantID,
				Roles: []string{storedOfficerID}}, 0)
			requireDenied(t, Require(ctx, unbound, "shared_state", "manage", roles))
		})
	}

	// The tenant is still decided first.
	foreign := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "app", TenantID: "tenant-a"}, 0)
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, Require(ctx, foreign, "shared_state", "manage", uncalledStore{t: t}), &denied)
	assert.Equal(t, ReasonNotSystem, denied.Reason)
}

// A store that cannot read an account's roles leaves an account bearer
// undecided: nothing was looked up, so it is neither a denial nor an
// admission, whatever roles the bearer presents.
func TestRequire_StoreWithoutAccountLookupIsUnresolved(t *testing.T) {
	ctx := context.Background()
	for name, presented := range map[string][]string{
		"no roles":           nil,
		"presents the role":  {storedOfficerID},
		"presents something": {"other"},
	} {
		t.Run(name, func(t *testing.T) {
			bearer := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "5", TenantID: qrdbsdk.SystemTenantID, Roles: presented}, 5)
			err := Require(ctx, bearer, "shared_state", "manage", nameOnlyStore{})
			var unresolved *RoleUnresolvedError
			require.ErrorAs(t, err, &unresolved)
			assert.ErrorIs(t, err, ErrNoAccountLookup)
			var denied *qrdbsdk.PermissionDeniedError
			assert.False(t, errors.As(err, &denied), "an undecided request is not a denial")
		})
	}

	// With the lookup the account's current roles decide.
	store := accountStore{accounts: map[uint64][]string{5: {storedOfficerID}}}
	officer := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "5", TenantID: qrdbsdk.SystemTenantID}, 5)
	assert.NoError(t, Require(ctx, officer, "shared_state", "manage", store))
	other := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "6", TenantID: qrdbsdk.SystemTenantID, Roles: []string{storedOfficerID}}, 6)
	requireDenied(t, Require(ctx, other, "shared_state", "manage", store))
}
