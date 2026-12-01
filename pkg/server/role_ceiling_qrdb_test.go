//go:build rest && !integration

package server

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// The role ceiling decided by the production go-qrdb authorizer over roles
// kept in the node's canonical role storage. The REST tests prove the rule
// against a fake authorizer; these prove it against the composed node
// authorizer the REST server is wired to in production
// (restBarrierScopeAuthorizer over the captured node authorizer), with the
// caller's roles and the written roles both held in the node's role store.
//
// Each write makes the decision the REST handler makes
// (Server.authorizeRoleCeiling): iam.CheckRoleCeiling with a decider that
// asks the authorizer under the target tenant, with the caller's own
// identity. The write reaches storage only when the ceiling holds.

const ceilingQRDBTenant = "tenant-ceiling"

type ceilingQRDBFixture struct {
	srv   *Server
	store *iam.IdentityStore
	authz qrdbsdk.Authorizer
}

func newCeilingQRDBFixture(t *testing.T) *ceilingQRDBFixture {
	t.Helper()
	srv := withTempServer(t)
	node := buildMemoryStandaloneNode(t, srv.nodeAuthorizerCapture())
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.qrdbNode = node
	require.NotNil(t, srv.capturedNodeAuthorizer(), "the node authorizer is captured")

	store := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: iam.NewMemoryStorage(),
		RoleStorage: iam.NewQRDBRoleStorage(nodeRoleClient{rc: node.Client().Roles()}),
	})
	ctx := context.Background()
	for _, r := range qrdbsdk.BuiltInRoles(ceilingQRDBTenant) {
		perms := make([]string, 0, len(r.Permissions))
		for _, p := range r.Permissions {
			perms = append(perms, string(p))
		}
		_, err := store.CreateRole(ctx, ceilingQRDBTenant, iam.CreateRoleOptions{
			ID: r.ID, Name: r.Name, Permissions: perms,
		})
		require.NoErrorf(t, err, "seeding built-in role %q", r.Name)
	}

	return &ceilingQRDBFixture{srv: srv, store: store, authz: &restBarrierScopeAuthorizer{server: srv}}
}

// seedRole stores a role directly, bypassing the ceiling: it sets up the
// caller's own grants and the roles a test then tries to change.
func (f *ceilingQRDBFixture) seedRole(t *testing.T, tenantID, id string, perms ...string) {
	t.Helper()
	_, err := f.store.CreateRole(context.Background(), tenantID, iam.CreateRoleOptions{
		ID: id, Name: id, Permissions: perms,
	})
	require.NoErrorf(t, err, "seeding role %q in %q", id, tenantID)
}

// ceiling is the handler's decision: every permission in perms must be
// authorized for caller in tenantID.
func (f *ceilingQRDBFixture) ceiling(caller *qrdbsdk.Identity, tenantID string, perms []string) error {
	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenantID)
	return iam.CheckRoleCeiling(perms, func(resource, action string) error {
		return f.authz.Authorize(ctx, caller, resource, action)
	})
}

// createRole writes a new role only when the ceiling holds.
func (f *ceilingQRDBFixture) createRole(caller *qrdbsdk.Identity, tenantID, id string, perms ...string) error {
	if err := f.ceiling(caller, tenantID, perms); err != nil {
		return err
	}
	_, err := f.store.CreateRole(context.Background(), tenantID, iam.CreateRoleOptions{
		ID: id, Name: id, Permissions: perms,
	})
	return err
}

// updateRole replaces a role's permissions only when the ceiling holds.
func (f *ceilingQRDBFixture) updateRole(caller *qrdbsdk.Identity, tenantID, id string, perms ...string) error {
	if err := f.ceiling(caller, tenantID, perms); err != nil {
		return err
	}
	_, err := f.store.UpdateRole(context.Background(), tenantID, id, iam.UpdateRoleOptions{Permissions: &perms})
	return err
}

func (f *ceilingQRDBFixture) rolePerms(t *testing.T, tenantID, id string) []string {
	t.Helper()
	role, err := f.store.GetRole(context.Background(), tenantID, id)
	require.NoErrorf(t, err, "reading role %q back", id)
	return role.Permissions
}

func tenantCaller(subject string, roles ...string) *qrdbsdk.Identity {
	return &qrdbsdk.Identity{Subject: subject, TenantID: ceilingQRDBTenant, Roles: roles}
}

// Covering wildcard grants succeed: a caller holding kv:* in the target
// tenant may create a role granting specific kv verbs, and raise an existing
// role to them.
func TestRoleCeiling_QRDB_CoveringWildcardSucceeds(t *testing.T) {
	f := newCeilingQRDBFixture(t)
	f.seedRole(t, ceilingQRDBTenant, "ceil-kv-all", "kv:*")
	f.seedRole(t, ceilingQRDBTenant, "ceil-target", "kv:get")
	caller := tenantCaller("kv-admin", "ceil-kv-all")

	require.NoError(t, f.createRole(caller, ceilingQRDBTenant, "ceil-writer", "kv:get", "kv:put"))
	assert.ElementsMatch(t, []string{"kv:get", "kv:put"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-writer"))

	require.NoError(t, f.updateRole(caller, ceilingQRDBTenant, "ceil-target", "kv:get", "kv:put", "kv:delete"))
	assert.ElementsMatch(t, []string{"kv:get", "kv:put", "kv:delete"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-target"))
}
