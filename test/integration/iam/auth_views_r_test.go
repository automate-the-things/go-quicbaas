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

//go:build integration
// +build integration

package iam_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// pivUser is a PIV user of a test tenant and the fixture-CA client
// credential bound to it.
type pivUser struct {
	id      string
	certPEM []byte
	keyPEM  []byte
}

// asResolver returns a view of tc whose HTTP helpers send the bearer of a
// dedicated PIV user of tenantID bound to the tenant's built-in Admin role.
// That role is the narrowest existing one holding permissions:resolve, the
// permission of the PEP check routes (/api/v1/iam/check and its batch
// forms): go-qrdb places it on none of its five built-in roles, so the
// quicbaas module grants it to Admin (pkg/apimodule/module_grants.go,
// registerRoleGrants). The permission is self-scoped, so the view checks
// subjects of tenantID only. The user is tenantID's first owner
// (tenantOwner), and each view logs in once; tenantID's deletion removes it. The view holds no gRPC connection, so closing it is a no-op.
func (tc *testCluster) asResolver(t *testing.T, tenantID string) *testCluster {
	t.Helper()
	return pivUserView(t, tc, tenantOwner(t, tc, tenantID))
}

// roleCreators caches one asRoleCreator view per server and tenant. The cache
// is required, not an optimisation: enrollPIVUser derives the user's email
// from its label and tenant, so a second enrolment in the same tenant would
// collide, and several tests share one tenant.
var roleCreators = struct {
	sync.Mutex
	views map[string]*testCluster
}{views: map[string]*testCluster{}}

// asRoleCreator returns a view of tc that acts inside tenantID as a second
// user of that tenant bound to its built-in security officer role. Role
// writes (POST, PUT and DELETE on /api/v1/tenants/{id}/roles) need
// roles:create, roles:update and roles:delete, which belong to the built-in
// security officer role and not to the tenant's Admin role, so the tenant's
// admin (inTenant) enrolls this user and the tests send their role writes
// through it. The view is for role writes only: reads stay on inTenant. The
// first call for a tenant enrolls the user; later calls return the same view.
func (tc *testCluster) asRoleCreator(t *testing.T, tenantID string) *testCluster {
	t.Helper()
	key := tc.httpEndpoint + "|" + tenantID

	roleCreators.Lock()
	defer roleCreators.Unlock()
	if view, ok := roleCreators.views[key]; ok {
		return view
	}
	view := pivUserView(t, tc, enrollPIVUser(t, tc.inTenant(t, tenantID), tenantID, "role-creator",
		builtInRoleID(t, tenantID, qrdbsdk.RoleNameSO)))
	roleCreators.views[key] = view
	return view
}

// tenantOwners holds, per endpoint and tenant, the owner asResolver enrolled.
// The system tenant issues a tenant's first owner invite only once, so every
// later caller in the tenant logs in as that same owner.
var tenantOwners sync.Map // endpoint|tenantID -> pivUser

// tenantOwner returns tenantID's owner, enrolling it on first use: the system
// admin creates the user as a pending invite bound to the built-in Admin role
// (the first owner invite), and the user activates its own invite with its
// PIV certificate. No role is bound after the user is active.
func tenantOwner(t *testing.T, tc *testCluster, tenantID string) pivUser {
	t.Helper()
	key := tc.httpEndpoint + "|" + tenantID
	if owner, ok := tenantOwners.Load(key); ok {
		return owner.(pivUser)
	}
	owner := enrollPIVUser(t, tenantOwnerCreator(t, tc, tenantID), tenantID, "resolver",
		builtInRoleID(t, tenantID, qrdbsdk.RoleNameAdmin))
	actual, _ := tenantOwners.LoadOrStore(key, owner)
	return actual.(pivUser)
}

// tenantOwnerCreator returns the view that creates tenantID's resolver user.
// A shared tenant already has an active owner (its provisioned admin), so
// the system tenant may no longer invite another one: that tenant's own
// admin creates the resolver. A tenant with no owner yet gets its first
// owner invite from the system admin.
func tenantOwnerCreator(t *testing.T, tc *testCluster, tenantID string) *testCluster {
	t.Helper()
	if sharedTenantAdmin(tenantID) != nil || helpers.CachedTenantAdmin(tc.httpEndpoint, tenantID) != nil {
		return tc.asTenantAdmin(t, tenantID)
	}
	return tc.asSystemAdmin()
}

// enrollPIVUser has creator create a PIV user named after label in tenantID,
// holding roleIDs, and binds a fixture-CA client certificate to it through
// the invite flow. Name at least one role: user create refuses a user
// without one.
func enrollPIVUser(t *testing.T, creator *testCluster, tenantID, label string, roleIDs ...string) pivUser {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()

	// The certificate's tenant-scoped SPIFFE SAN is what PIV login resolves
	// the tenant from; its email and common name name this user.
	email := fmt.Sprintf("%s-user-%s@integration.test", label, tenantID)
	authority, err := helpers.FixtureAuthority(ctx)
	require.NoError(t, err, "fixture CA for the %s user", label)
	issued, err := authority.IssueClient(ctx, certfixture.ClientFixture{
		CommonName:   email,
		Email:        email,
		TenantID:     tenantID,
		ValidityDays: 1,
	})
	require.NoError(t, err, "%s user client certificate", label)

	// The user is created pending, with its roles in the create request, and
	// activates its own invite: nobody binds a role to it once it is active.
	req := map[string]interface{}{
		"email":        email,
		"username":     generateUniqueUsername(),
		"name":         label + " test user",
		"enabled":      true,
		"auth_methods": []string{"piv"},
	}
	if len(roleIDs) > 0 {
		req["roles"] = roleIDs
	}
	var user struct {
		ID          string `json:"id"`
		InviteToken string `json:"invite_token"`
	}
	require.NoError(t, creator.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), req, &user),
		"create %s user", label)
	require.NotEmpty(t, user.ID, "%s user id", label)
	require.NotEmpty(t, user.InviteToken, "%s user invite token", label)

	require.NoError(t, helpers.ActivateInvitePIV(ctx, creator.httpEndpoint, tenantID, user.InviteToken, issued.CertificatePEM),
		"activate %s user", label)

	return pivUser{id: user.ID, certPEM: issued.CertificatePEM, keyPEM: issued.PrivateKeyPEM}
}

// pivUserView logs user in once and returns a view of tc whose HTTP helpers
// send that bearer, so the test's own calls add no sessions of their own.
// The view holds no gRPC connection, so closing it is a no-op.
func pivUserView(t *testing.T, tc *testCluster, user pivUser) *testCluster {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()

	bearer, err := helpers.LoginWithCert(ctx, tc.httpEndpoint, user.certPEM, user.keyPEM)
	require.NoError(t, err, "PIV login of user %s", user.id)

	view := *tc
	view.grpcConn = nil
	view.bearer = func(context.Context) (string, error) { return bearer, nil }
	return &view
}
