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

package permission

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/authtest"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbrole "github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// gateFixture is the real qrdb RBAC authorizer over a role store holding the
// built-in roles of the system tenant and tenant-a, reconciled as a node
// reconciles them at boot (so Owner is materialized from every registered
// permission), wrapped in SecurityOfficerGate.
func gateFixture(t *testing.T) (inner, gated qrdbsdk.Authorizer) {
	t.Helper()
	Register()
	roles := ownerSeededRoles{
		RoleServicer: authtest.BuiltInRoles(t, qrdbsdk.SystemTenantID, "tenant-a"),
		owners: map[string]*qrdbrole.Role{
			qrdbsdk.SystemTenantID: qrdbrole.OwnerRole(qrdbsdk.SystemTenantID),
			"tenant-a":             qrdbrole.OwnerRole("tenant-a"),
		},
	}
	inner = rbac.New(roles)
	return inner, SecurityOfficerGate(inner)
}

// ownerSeededRoles adds the Owner role, as go-qrdb's non-strict first boot
// seeds it (qrdbrole.OwnerRole: every registered permission, built when the
// test runs, after Register), to the reconciled built-in role store, which
// deliberately does not carry it.
type ownerSeededRoles struct {
	qrdbrole.RoleServicer
	owners map[string]*qrdbrole.Role
}

func (r ownerSeededRoles) ResolvePermissions(ctx context.Context, roleIDs []string) ([]qrdbsdk.Permission, error) {
	var rest []string
	var out []qrdbsdk.Permission
	for _, id := range roleIDs {
		matched := false
		for _, owner := range r.owners {
			if id == owner.ID {
				out = append(out, owner.Permissions...)
				matched = true
			}
		}
		if !matched {
			rest = append(rest, id)
		}
	}
	if len(rest) == 0 {
		return out, nil
	}
	perms, err := r.RoleServicer.ResolvePermissions(ctx, rest)
	if err != nil {
		return nil, err
	}
	return append(out, perms...), nil
}

func roleIdentity(tenantID, roleName string) *qrdbsdk.Identity {
	return &qrdbsdk.Identity{
		Subject:  roleName + "@" + tenantID,
		TenantID: tenantID,
		Roles:    []string{qrdbsdk.SystemRoleID(tenantID, roleName)},
	}
}

func authorizeShared(authz qrdbsdk.Authorizer, identity *qrdbsdk.Identity, target string) error {
	ctx := qrdbsdk.ContextWithTenant(context.Background(), target)
	return authz.Authorize(ctx, identity, "shared_state", "write")
}

// TestSecurityOfficerGate_SystemOwnerRefused pins the finding the gate
// exists for: the materialized system Owner role carries shared_state:write
// (go-qrdb builds Owner from every registered permission) and the bare RBAC
// decision admits it, but the effective decision refuses it.
func TestSecurityOfficerGate_SystemOwnerRefused(t *testing.T) {
	inner, gated := gateFixture(t)
	owner := roleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameOwner)

	require.NoError(t, authorizeShared(inner, owner, qrdbsdk.SystemTenantID),
		"precondition: the materialized system Owner holds shared_state:write in the bare RBAC decision")

	err := authorizeShared(gated, owner, qrdbsdk.SystemTenantID)
	var denied *qrdbsdk.PermissionDeniedError
	require.Truef(t, errors.As(err, &denied), "system Owner: got %v, want a permission denial", err)
	assert.Contains(t, denied.Reason, "Security Officer")
}

// TestSecurityOfficerGate_OnlySystemSecurityOfficerAdmitted drives every
// built-in holder that matters through the gated decision: the system
// Security Officer alone is admitted, through its own role or a binding.
func TestSecurityOfficerGate_OnlySystemSecurityOfficerAdmitted(t *testing.T) {
	_, gated := gateFixture(t)

	assert.NoError(t, authorizeShared(gated, roleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO), qrdbsdk.SystemTenantID),
		"the system Security Officer must be admitted")
	assert.NoError(t, authorizeShared(gated, roleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO), "tenant-a"),
		"the system Security Officer's cross-tenant permission reaches any tenant")

	refused := map[string]*qrdbsdk.Identity{
		"system Admin":            roleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin),
		"system Owner":            roleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameOwner),
		"tenant Admin":            roleIdentity("tenant-a", qrdbsdk.RoleNameAdmin),
		"tenant Owner":            roleIdentity("tenant-a", qrdbsdk.RoleNameOwner),
		"tenant Security Officer": roleIdentity("tenant-a", qrdbsdk.RoleNameSO),
	}
	for name, identity := range refused {
		for _, target := range []string{identity.TenantID, qrdbsdk.SystemTenantID} {
			assert.Errorf(t, authorizeShared(gated, identity, target), "%s admitted to shared_state:write in %s", name, target)
		}
	}
	assert.Error(t, authorizeShared(gated, nil, qrdbsdk.SystemTenantID), "a nil identity must be refused")
}

// TestSecurityOfficerGate_OtherPermissionsUnchanged proves the gate narrows
// only the Security Officer-only permissions: the system Owner keeps every
// other decision the node made.
func TestSecurityOfficerGate_OtherPermissionsUnchanged(t *testing.T) {
	inner, gated := gateFixture(t)
	owner := roleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameOwner)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)

	require.NoError(t, inner.Authorize(ctx, owner, "admin", "status"))
	assert.NoError(t, gated.Authorize(ctx, owner, "admin", "status"))
	assert.False(t, RequiresSecurityOfficer("admin:status"))
	assert.True(t, RequiresSecurityOfficer(SharedStateWrite))
}

// TestSecurityOfficerGate_InnerRefusalWins proves a refusal by the wrapped
// authorizer is returned as it is, for the system Security Officer too.
func TestSecurityOfficerGate_InnerRefusalWins(t *testing.T) {
	want := errors.New("inner refused")
	gated := SecurityOfficerGate(refusingAuthorizer{err: want})
	err := authorizeShared(gated, roleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO), qrdbsdk.SystemTenantID)
	assert.ErrorIs(t, err, want)
}

// TestSecurityOfficerGate_NilAndIdempotent pins the wrapper's edges: a nil
// authorizer stays nil, and wrapping twice does not stack.
func TestSecurityOfficerGate_NilAndIdempotent(t *testing.T) {
	assert.Nil(t, SecurityOfficerGate(nil))
	once := SecurityOfficerGate(refusingAuthorizer{})
	assert.Same(t, once, SecurityOfficerGate(once))
}

// TestHoldsSystemSecurityOfficer_Bindings covers the role-binding source: a
// Security Officer binding in the system tenant counts, one in another tenant
// does not, and a system-tenant role does not count for a tenant identity.
func TestHoldsSystemSecurityOfficer_Bindings(t *testing.T) {
	soID := qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)

	bound := &qrdbsdk.Identity{Subject: "s", TenantID: "tenant-a"}
	bound.RoleBindings = append(bound.RoleBindings, qrdbauth.RoleBinding{TenantID: qrdbsdk.SystemTenantID, RoleID: soID})
	assert.True(t, HoldsSystemSecurityOfficer(bound))

	elsewhere := &qrdbsdk.Identity{Subject: "s", TenantID: qrdbsdk.SystemTenantID}
	elsewhere.RoleBindings = append(elsewhere.RoleBindings, qrdbauth.RoleBinding{TenantID: "tenant-a", RoleID: soID})
	assert.False(t, HoldsSystemSecurityOfficer(elsewhere))

	tenantRoles := &qrdbsdk.Identity{Subject: "s", TenantID: "tenant-a", Roles: []string{soID}}
	assert.False(t, HoldsSystemSecurityOfficer(tenantRoles))

	assert.False(t, HoldsSystemSecurityOfficer(nil))
}

type refusingAuthorizer struct{ err error }

func (r refusingAuthorizer) Authorize(context.Context, *qrdbsdk.Identity, string, string) error {
	return r.err
}
