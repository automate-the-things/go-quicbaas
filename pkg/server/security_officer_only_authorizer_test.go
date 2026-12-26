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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbpermission "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// firstBootRoleStore holds the system tenant's roles as a standard-posture
// first boot seeds them: qrdb's built-in roles and the Owner role, which
// holds every registered permission. It resolves role identifiers to
// permissions for the real RBAC authorizer and names to roles for
// qrdbsdk.SystemRoleIDs.
type firstBootRoleStore struct {
	role.RoleServicer
	byID   map[string]*role.Role
	byName map[string]*role.Role
}

// newFirstBootRoleStore registers QuicBaaS's vocabulary, as server.NewServer
// does before first boot, and seeds the system tenant's roles. A non-empty
// legacySOID stores the Security Officer role under that identifier, as a
// cluster seeded before system role identifiers moved keeps it.
func newFirstBootRoleStore(t *testing.T, legacySOID string) *firstBootRoleStore {
	t.Helper()
	permission.Register()
	roles := append(role.BuiltInRoles(qrdbsdk.SystemTenantID), role.OwnerRole(qrdbsdk.SystemTenantID))
	store := &firstBootRoleStore{byID: map[string]*role.Role{}, byName: map[string]*role.Role{}}
	for _, r := range roles {
		stored := *r
		if stored.Name == qrdbsdk.RoleNameSO && legacySOID != "" {
			stored.ID = legacySOID
		}
		store.byID[stored.ID] = &stored
		store.byName[stored.Name] = &stored
	}
	require.Contains(t, store.byName, qrdbsdk.RoleNameSO)
	require.Contains(t, store.byName, qrdbsdk.RoleNameOwner)
	require.Contains(t, store.byName[qrdbsdk.RoleNameOwner].Permissions, qrdbpermission.Permission(permission.SharedStateManage),
		"first boot seeds the standard-posture Owner with every registered permission")
	return store
}

func (s *firstBootRoleStore) ResolvePermissions(_ context.Context, roleIDs []string) ([]qrdbpermission.Permission, error) {
	var out []qrdbpermission.Permission
	for _, id := range roleIDs {
		if r, ok := s.byID[id]; ok {
			out = append(out, r.Permissions...)
		}
	}
	return out, nil
}

func (s *firstBootRoleStore) GetRoleByName(_ context.Context, tenantID, name string) (*role.Role, error) {
	if r, ok := s.byName[name]; ok && r.TenantID == tenantID {
		return r, nil
	}
	return nil, &role.RoleNotFoundError{}
}

func (s *firstBootRoleStore) roleID(t *testing.T, name string) string {
	t.Helper()
	r, ok := s.byName[name]
	require.Truef(t, ok, "no %s role", name)
	return r.ID
}

// authorizers returns the real RBAC authorizer over store and the same
// authorizer decorated as nodeAuthorizerCapture decorates the node's.
func (s *firstBootRoleStore) authorizers() (qrdbsdk.Authorizer, qrdbsdk.Authorizer) {
	inner := rbac.New(s)
	return inner, &securityOfficerOnlyAuthorizer{
		inner: inner,
		roles: func() qrdbsdk.RoleNameResolver { return s },
	}
}

func systemCaller(subject string, roleIDs ...string) *qrdbsdk.Identity {
	return &qrdbsdk.Identity{Subject: subject, TenantID: qrdbsdk.SystemTenantID, Roles: roleIDs}
}

func requireSecurityOfficerDenial(t *testing.T, err error, reason string) {
	t.Helper()
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, reason, denied.Reason)
}

// The cache flush is the Security Officer's alone (#1656). On a
// standard-posture installation first boot seeds the system Owner with every
// registered permission, shared_state:manage included, and the Owner is a
// system-tenant identity, so the RBAC decision alone admits it. The
// decorated decision refuses it.
func TestSecurityOfficerOnlyAuthorizer_FirstBootOwnerCannotFlush(t *testing.T) {
	store := newFirstBootRoleStore(t, "")
	inner, authz := store.authorizers()
	ctx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)
	owner := systemCaller("owner", store.roleID(t, qrdbsdk.RoleNameOwner))

	require.NoError(t, inner.Authorize(ctx, owner, "shared_state", "manage"),
		"the RBAC decision alone admits the system Owner; the decoration is what refuses it")
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, owner, "shared_state", "manage"),
		securityOfficerOnlyRoleMissing)

	// The Owner keeps every permission that is not reserved.
	assert.NoError(t, authz.Authorize(ctx, owner, "admin", "capabilities"))
}

func TestSecurityOfficerOnlyAuthorizer_SystemSecurityOfficerMayFlush(t *testing.T) {
	store := newFirstBootRoleStore(t, "")
	_, authz := store.authorizers()
	ctx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)

	so := systemCaller("so", store.roleID(t, qrdbsdk.RoleNameSO))
	assert.NoError(t, authz.Authorize(ctx, so, "shared_state", "manage"))

	// An identity holding the Owner and the Security Officer roles holds the
	// Security Officer role.
	both := systemCaller("both", store.roleID(t, qrdbsdk.RoleNameOwner), store.roleID(t, qrdbsdk.RoleNameSO))
	assert.NoError(t, authz.Authorize(ctx, both, "shared_state", "manage"))
}

// A cluster seeded before system role identifiers moved keeps its Security
// Officer role under the legacy identifier, and its officers hold that one.
func TestSecurityOfficerOnlyAuthorizer_LegacySecurityOfficerRoleID(t *testing.T) {
	store := newFirstBootRoleStore(t, "legacy-security-officer")
	_, authz := store.authorizers()
	ctx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)

	so := systemCaller("so", "legacy-security-officer")
	assert.NoError(t, authz.Authorize(ctx, so, "shared_state", "manage"))
}

func TestSecurityOfficerOnlyAuthorizer_AdminsAreRefused(t *testing.T) {
	store := newFirstBootRoleStore(t, "")
	_, authz := store.authorizers()

	sysCtx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)
	sysAdmin := systemCaller("sys-admin", store.roleID(t, qrdbsdk.RoleNameAdmin))
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, authz.Authorize(sysCtx, sysAdmin, "shared_state", "manage"), &denied)

	tenantRoles := role.BuiltInRoles("tenant-a")
	var tenantAdminID string
	for _, r := range tenantRoles {
		if r.Name == qrdbsdk.RoleNameAdmin {
			tenantAdminID = r.ID
		}
	}
	require.NotEmpty(t, tenantAdminID)
	tenantCtx := tenant.WithTenantID(context.Background(), "tenant-a")
	tenantAdmin := &qrdbsdk.Identity{Subject: "tenant-admin", TenantID: "tenant-a", Roles: []string{tenantAdminID}}
	require.ErrorAs(t, authz.Authorize(tenantCtx, tenantAdmin, "shared_state", "manage"), &denied)
}

// The decoration narrows an allow; it never decides for an identity the
// inner authorizer would refuse, and it denies a reserved permission to an
// identity outside the system tenant even when the inner decision allows.
func TestSecurityOfficerOnlyAuthorizer_NarrowsOnlyReservedAllows(t *testing.T) {
	allow := allowAllAuthorizer{}
	authz := &securityOfficerOnlyAuthorizer{inner: allow}
	ctx := context.Background()

	assert.NoError(t, authz.Authorize(ctx, &qrdbsdk.Identity{Subject: "u", TenantID: "tenant-a"}, "kv", "put"))
	requireSecurityOfficerDenial(t,
		authz.Authorize(ctx, &qrdbsdk.Identity{Subject: "u", TenantID: "tenant-a"}, "shared_state", "manage"),
		securityOfficerOnlyNotSystem)
	requireSecurityOfficerDenial(t,
		authz.Authorize(ctx, &qrdbsdk.Identity{Subject: "u"}, "shared_state", "manage"),
		securityOfficerOnlyNotSystem)
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, nil, "shared_state", "manage"),
		securityOfficerOnlyNoIdentity)

	innerDenial := errors.New("inner denial")
	refusing := &securityOfficerOnlyAuthorizer{inner: denyAuthorizer{err: innerDenial}}
	assert.ErrorIs(t, refusing.Authorize(ctx, systemCaller("so"), "shared_state", "manage"), innerDenial)
}

// Without a role store the decision cannot be made, and it fails closed.
func TestSecurityOfficerOnlyAuthorizer_NoRoleStoreFailsClosed(t *testing.T) {
	ctx := context.Background()
	for name, roles := range map[string]func() qrdbsdk.RoleNameResolver{
		"no resolver func": nil,
		"nil resolver":     func() qrdbsdk.RoleNameResolver { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			authz := &securityOfficerOnlyAuthorizer{inner: allowAllAuthorizer{}, roles: roles}
			var unresolved *SecurityOfficerRoleUnresolvedError
			require.ErrorAs(t, authz.Authorize(ctx, systemCaller("so", "any"), "shared_state", "manage"), &unresolved)
		})
	}

	// A Server whose IAM is not up yet has no role store.
	assert.Nil(t, (&Server{}).securityOfficerRoleResolver())
}

// nodeAuthorizerCapture installs the decoration on the node's authorizer, so
// every transport decides with it.
func TestNodeAuthorizerCapture_DecoratesWithSecurityOfficerOnly(t *testing.T) {
	s, _ := newABACTestServer(t, false)
	_, ok := s.capturedNodeAuthorizer().(*securityOfficerOnlyAuthorizer)
	assert.True(t, ok, "the node's authorizer is decorated with securityOfficerOnlyAuthorizer")
}

// accountRoleStore is firstBootRoleStore plus the role identifiers each
// system-tenant account holds now, as the identity store records them.
type accountRoleStore struct {
	*firstBootRoleStore
	accounts map[uint64][]string
	err      error
}

func (s *accountRoleStore) storedRoleIDs(_ context.Context, tenantID string, userID uint64) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	if tenantID != qrdbsdk.SystemTenantID {
		return nil, nil
	}
	return s.accounts[userID], nil
}

// scopedSystemCaller is the identity a platform bearer resolves to: the sub
// and tenant, the scp the token was issued with and the verified uid of the
// account, but no role identifiers.
func scopedSystemCaller(subject string, userID uint64, scopes ...string) *qrdbsdk.Identity {
	return auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: subject, TenantID: qrdbsdk.SystemTenantID, ScopePermissions: scopes}, userID)
}

// A Security Officer's session bearer reaches the node's authorizer carrying
// the scp its roles granted at issuance and its account uid, not the role
// identifiers. The inner decision admits it on the scope; the decoration
// recognises the Security Officer through the roles the account holds now,
// and never through the scope alone.
func TestSecurityOfficerOnlyAuthorizer_ScopedBearerIsDecidedByStoredRoles(t *testing.T) {
	base := newFirstBootRoleStore(t, "")
	const officer, owner, orphan = uint64(125981124827549696), uint64(7), uint64(9)
	store := &accountRoleStore{firstBootRoleStore: base, accounts: map[uint64][]string{
		officer: {base.roleID(t, qrdbsdk.RoleNameSO)},
		owner:   {base.roleID(t, qrdbsdk.RoleNameOwner)},
	}}
	inner := rbac.New(base)
	authz := &securityOfficerOnlyAuthorizer{inner: inner, roles: func() qrdbsdk.RoleNameResolver { return store }}
	ctx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)
	scope := string(permission.SharedStateManage)

	so := scopedSystemCaller("125981124827549696", officer, scope)
	require.NoError(t, inner.Authorize(ctx, so, "shared_state", "manage"), "the inner decision admits the bearer on its scope")
	assert.NoError(t, authz.Authorize(ctx, so, "shared_state", "manage"))

	requireSecurityOfficerDenial(t, authz.Authorize(ctx, scopedSystemCaller("7", owner, scope), "shared_state", "manage"),
		securityOfficerOnlyRoleMissing)
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, scopedSystemCaller("9", orphan, scope), "shared_state", "manage"),
		securityOfficerOnlyRoleMissing)
	// A token that names no account is decided on its role identifiers only.
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, scopedSystemCaller("app", 0, scope), "shared_state", "manage"),
		securityOfficerOnlyRoleMissing)
	// The role name in place of an identifier admits no one.
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, systemCaller("named", qrdbsdk.RoleNameSO, base.roleID(t, qrdbsdk.RoleNameOwner)), "shared_state", "manage"),
		securityOfficerOnlyRoleMissing)

	// An account store that cannot answer fails closed.
	store.err = errors.New("identity store down")
	var unresolved *SecurityOfficerRoleUnresolvedError
	require.ErrorAs(t, authz.Authorize(ctx, so, "shared_state", "manage"), &unresolved)
}

// A token that presents the Security Officer role is decided by the roles its
// account holds now: a role revoked since issuance admits no one.
func TestSecurityOfficerOnlyAuthorizer_PresentedRoleOfAnAccountIsNotEnough(t *testing.T) {
	base := newFirstBootRoleStore(t, "")
	soID := base.roleID(t, qrdbsdk.RoleNameSO)
	const officer, revoked = uint64(5), uint64(6)
	store := &accountRoleStore{firstBootRoleStore: base, accounts: map[uint64][]string{officer: {soID}}}
	inner := rbac.New(base)
	authz := &securityOfficerOnlyAuthorizer{inner: inner, roles: func() qrdbsdk.RoleNameResolver { return store }}
	ctx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)

	so := auth.MarkTokenSubject(systemCaller("5", soID), officer)
	assert.NoError(t, authz.Authorize(ctx, so, "shared_state", "manage"))

	former := auth.MarkTokenSubject(systemCaller("6", soID), revoked)
	require.NoError(t, inner.Authorize(ctx, former, "shared_state", "manage"), "the inner decision admits the presented role")
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, former, "shared_state", "manage"), securityOfficerOnlyRoleMissing)

	// A role store that cannot read accounts cannot vouch for the token.
	noAccounts := &securityOfficerOnlyAuthorizer{inner: inner, roles: func() qrdbsdk.RoleNameResolver { return base }}
	requireSecurityOfficerDenial(t, noAccounts.Authorize(ctx, so, "shared_state", "manage"), securityOfficerOnlyRoleMissing)

	// The presented role does not cover for an account store that is down.
	store.err = errors.New("identity store down")
	var unresolved *SecurityOfficerRoleUnresolvedError
	require.ErrorAs(t, authz.Authorize(ctx, so, "shared_state", "manage"), &unresolved)
}

// A token without a verified uid names no account, so the Security Officer
// role it presents admits no one. A certificate identity has no account
// either, but its authenticator resolved its roles for this request, so the
// same role admits it.
func TestSecurityOfficerOnlyAuthorizer_TokenWithoutAccountIsRefused(t *testing.T) {
	base := newFirstBootRoleStore(t, "")
	soID := base.roleID(t, qrdbsdk.RoleNameSO)
	store := &accountRoleStore{firstBootRoleStore: base}
	inner := rbac.New(base)
	authz := &securityOfficerOnlyAuthorizer{inner: inner, roles: func() qrdbsdk.RoleNameResolver { return store }}
	ctx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)

	token := auth.MarkTokenSubject(systemCaller("app", soID), 0)
	require.NoError(t, inner.Authorize(ctx, token, "shared_state", "manage"), "the inner decision admits the presented role")
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, token, "shared_state", "manage"), securityOfficerOnlyRoleMissing)

	assert.NoError(t, authz.Authorize(ctx, systemCaller("app", soID), "shared_state", "manage"))
}

// A Security Officer role held through a binding admits the account while the
// binding is active, and stops admitting it once the binding is removed.
func TestSecurityOfficerOnlyAuthorizer_BoundRoleCountsWhileActive(t *testing.T) {
	ctx := tenant.WithTenantID(context.Background(), qrdbsdk.SystemTenantID)
	mem := iam.NewMemoryStorage()
	ids := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	soID := qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)
	require.NoError(t, mem.CreateRole(ctx, &iam.Role{ID: soID, Name: qrdbsdk.RoleNameSO, TenantID: qrdbsdk.SystemTenantID}))
	user, err := ids.CreateUser(ctx, qrdbsdk.SystemTenantID, iam.CreateUserOptions{
		Username: "bound", Name: "Bound", Email: "bound@example.com", Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)

	store := securityOfficerRoleStore{RoleAdapter: qrdbadapter.WrapRole(ids), store: ids}
	authz := &securityOfficerOnlyAuthorizer{inner: allowAllAuthorizer{}, roles: func() qrdbsdk.RoleNameResolver { return store }}
	token := scopedSystemCaller("bound", user.ID)

	requireSecurityOfficerDenial(t, authz.Authorize(ctx, token, "shared_state", "manage"), securityOfficerOnlyRoleMissing)

	binding := qrdbsdk.RoleBinding{RoleID: soID}
	require.NoError(t, ids.AddUserRoleBinding(ctx, qrdbsdk.SystemTenantID, user.ID, binding))
	assert.NoError(t, authz.Authorize(ctx, token, "shared_state", "manage"))

	require.NoError(t, ids.RemoveUserRoleBinding(ctx, qrdbsdk.SystemTenantID, user.ID, binding))
	requireSecurityOfficerDenial(t, authz.Authorize(ctx, token, "shared_state", "manage"), securityOfficerOnlyRoleMissing)
}

type denyAuthorizer struct{ err error }

func (d denyAuthorizer) Authorize(context.Context, *qrdbsdk.Identity, string, string) error {
	return d.err
}
