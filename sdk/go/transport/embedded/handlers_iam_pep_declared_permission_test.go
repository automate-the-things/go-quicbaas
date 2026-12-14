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
	"strconv"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbperm "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// pepDeclaredTenant is the tenant the declared-permission PEP tests act in.
const pepDeclaredTenant = "t-1"

// storeRoleServicer resolves role IDs to their permissions from the IAM
// identity store the embedded transport's user and role verbs write, so a
// role assigned through the embedded User/AssignRole verb is what qrdb's
// real RBAC authorizer resolves.
type storeRoleServicer struct {
	role.RoleServicer
	store *iam.IdentityStore
}

func (r *storeRoleServicer) ResolvePermissions(ctx context.Context, roleIDs []string) ([]qrdbperm.Permission, error) {
	var out []qrdbperm.Permission
	for _, id := range roleIDs {
		stored, err := r.store.GetRole(ctx, pepDeclaredTenant, id)
		if err != nil {
			return nil, err
		}
		for _, p := range stored.Permissions {
			out = append(out, qrdbperm.Permission(p))
		}
	}
	return out, nil
}

// qrdbRBACAuthorizer adapts qrdb's real RBAC authorizer to iam.RBACAuthorizer
// the way the server's node-backed PEP authorizer does: the subject becomes a
// qrdb identity and the request acts in the subject's tenant.
type qrdbRBACAuthorizer struct {
	inner qrdbauth.Authorizer
}

func (a *qrdbRBACAuthorizer) Authorize(ctx context.Context, subject *iam.Subject, resource, action string) error {
	ctx = tenant.WithTenantID(ctx, subject.TenantID)
	identity := &qrdbauth.Identity{Subject: subject.ID, TenantID: subject.TenantID, Roles: subject.Roles}
	return a.inner.Authorize(ctx, identity, resource, action)
}

// mockQuicBaaSWithRBACPEP is the IAM test service with a policy engine whose
// decision is qrdb's RBAC authorizer over the service's own role store.
type mockQuicBaaSWithRBACPEP struct {
	*mockQuicBaaSForIAM
	policy *iam.PolicyEngine
}

func (m *mockQuicBaaSWithRBACPEP) GetPolicyEngine(_ context.Context) (*iam.PolicyEngine, error) {
	return m.policy, nil
}

type pepDeclaredFixture struct {
	users iamsdk.UserClient
	pep   iamsdk.PEPClient
	store *iam.IdentityStore
}

func newPEPDeclaredFixture(t *testing.T) *pepDeclaredFixture {
	t.Helper()
	base, store := newIAMTestService()
	svc := &mockQuicBaaSWithRBACPEP{
		mockQuicBaaSForIAM: base,
		policy: iam.NewPolicyEngine(iam.PolicyEngineOptions{
			Storage: iam.NewMemoryStorage(),
			RBACAuthorizer: &qrdbRBACAuthorizer{
				inner: rbac.New(&storeRoleServicer{store: store}),
			},
		}),
	}
	tr, err := New(svc)
	require.NoError(t, err)
	return &pepDeclaredFixture{users: iamsdk.NewUserClient(tr), pep: iamsdk.NewPEPClient(tr), store: store}
}

// createUser stores a user in the test tenant and answers its ID.
func (f *pepDeclaredFixture) createUser(t *testing.T, name string) string {
	t.Helper()
	u, err := f.store.CreateUser(context.Background(), pepDeclaredTenant, iam.CreateUserOptions{
		Email:     name + "@acme.test",
		Username:  name,
		Name:      name,
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	return strconv.FormatUint(u.ID, 10)
}

// createRole stores a custom role holding perms and answers its ID.
func (f *pepDeclaredFixture) createRole(t *testing.T, name string, perms ...string) string {
	t.Helper()
	r, err := f.store.CreateRole(context.Background(), pepDeclaredTenant,
		iam.CreateRoleOptions{Name: name, Permissions: perms})
	require.NoError(t, err)
	return r.ID
}

// assignedRoles reads the user's role IDs back from the store the embedded
// AssignRole verb wrote.
func (f *pepDeclaredFixture) assignedRoles(t *testing.T, userID string) []string {
	t.Helper()
	id, err := strconv.ParseUint(userID, 10, 64)
	require.NoError(t, err)
	roles, err := f.store.GetUserRoles(context.Background(), pepDeclaredTenant, id)
	require.NoError(t, err)
	ids := make([]string, 0, len(roles))
	for _, r := range roles {
		ids = append(ids, r.ID)
	}
	return ids
}

func (f *pepDeclaredFixture) check(t *testing.T, subject string, roles []string, resource, action string) *iamsdk.CheckResponse {
	t.Helper()
	resp, err := f.pep.Check(tenantCtx(pepDeclaredTenant), &iamsdk.CheckRequest{
		Subject:  iamsdk.CheckSubject{ID: subject, Roles: roles},
		Action:   action,
		Resource: resource,
	})
	require.NoError(t, err)
	return resp
}

// TestEmbeddedPEPCheck_DeclaredPermission is issue #2856's first acceptance:
// on the embedded backend a principal holding a permission the consumer
// declared passes PEP Check and one without it is denied, while a permission
// nobody declared is denied even to a role that names it.
func TestEmbeddedPEPCheck_DeclaredPermission(t *testing.T) {
	require.NoError(t, permission.Declare(permission.Declaration{
		Permission: "pepdeclared_device:read",
		Scope:      qrdbperm.ScopeSelf,
	}))
	f := newPEPDeclaredFixture(t)
	reader := f.createRole(t, "device-reader", "pepdeclared_device:read", "pepundeclared_device:read")

	allowed := f.check(t, "holder", []string{reader}, "pepdeclared_device", "read")
	assert.True(t, allowed.Allowed, "a holder of the declared permission is allowed: %s", allowed.Reason)
	assert.Equal(t, iamsdk.EffectAllow, allowed.Effect)

	denied := f.check(t, "stranger", nil, "pepdeclared_device", "read")
	assert.False(t, denied.Allowed, "a principal without the permission is denied")
	assert.Equal(t, iamsdk.EffectDeny, denied.Effect)
	assert.NotEmpty(t, denied.Reason, "a denial carries its reason")

	undeclared := f.check(t, "holder-undeclared", []string{reader}, "pepundeclared_device", "read")
	assert.False(t, undeclared.Allowed, "an undeclared permission is denied even to a role naming it")
}

// TestEmbeddedPEPCheck_AssignRoleGrantsDeclaredPermission is issue #2856's
// second acceptance: User/AssignRole on the embedded backend succeeds and the
// role's permissions are what PEP Check then evaluates for that user.
func TestEmbeddedPEPCheck_AssignRoleGrantsDeclaredPermission(t *testing.T) {
	require.NoError(t, permission.Declare(permission.Declaration{
		Permission: "pepassigned_device:read",
		Scope:      qrdbperm.ScopeSelf,
	}))
	f := newPEPDeclaredFixture(t)
	reader := f.createRole(t, "assigned-device-reader", "pepassigned_device:read")
	userID := f.createUser(t, "ada")

	before := f.check(t, "user-"+userID+"-before", f.assignedRoles(t, userID), "pepassigned_device", "read")
	assert.False(t, before.Allowed, "before AssignRole the user holds no role granting the permission")

	require.NoError(t, f.users.AssignRole(context.Background(), pepDeclaredTenant, userID, reader))
	roles := f.assignedRoles(t, userID)
	require.Equal(t, []string{reader}, roles)

	after := f.check(t, "user-"+userID+"-after", roles, "pepassigned_device", "read")
	assert.True(t, after.Allowed, "after AssignRole the role's permission is visible to PEP Check: %s", after.Reason)
}
