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

//go:build !integration && raft && local && timeseries

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// roleWriteRecorder records the identity each role write reaches the node's
// client with.
type roleWriteRecorder struct {
	transport.RoleClient
	identities []*qrdbsdk.Identity
}

func (c *roleWriteRecorder) CreateRole(ctx context.Context, req *transport.CreateRoleRequest) (*transport.Role, error) {
	c.identities = append(c.identities, qrdbsdk.IdentityFromContext(ctx))
	return &transport.Role{ID: req.ID, TenantID: req.TenantID}, nil
}

func (c *roleWriteRecorder) UpdateRole(ctx context.Context, req *transport.UpdateRoleRequest) (*transport.Role, error) {
	c.identities = append(c.identities, qrdbsdk.IdentityFromContext(ctx))
	return &transport.Role{ID: req.ID}, nil
}

// TestServiceRoleClient_WritesReachTheNodeAsTheirCaller proves a role create
// and update reach the node's client as the user that makes them, and as the
// service principal only when no user is behind them.
func TestServiceRoleClient_WritesReachTheNodeAsTheirCaller(t *testing.T) {
	principal := &qrdbsdk.Identity{Subject: quicbaasServicePrincipal}
	caller := &qrdbsdk.Identity{Subject: "admin", TenantID: aliceTenant}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want *qrdbsdk.Identity
	}{
		{"a caller", qrdbsdk.WithIdentity(context.Background(), caller), caller},
		{"no caller", context.Background(), principal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &roleWriteRecorder{}
			c := &serviceRoleClient{
				inner: inner,
				bind: func(ctx context.Context) (context.Context, error) {
					return qrdbsdk.WithIdentity(ctx, principal), nil
				},
				system: func() role.RoleServicer { return nil },
			}
			_, err := c.CreateRole(tc.ctx, &transport.CreateRoleRequest{ID: "r1", TenantID: aliceTenant})
			require.NoError(t, err)
			_, err = c.UpdateRole(tc.ctx, &transport.UpdateRoleRequest{ID: "r1"})
			require.NoError(t, err)
			require.Len(t, inner.identities, 2)
			assert.Same(t, tc.want, inner.identities[0], "create")
			assert.Same(t, tc.want, inner.identities[1], "update")
		})
	}
}

// productionRoleStore wires an identity store over srv's node as the daemon
// does: the service principal is bound, and system role work runs in process.
func productionRoleStore(srv *Server) *iam.IdentityStore {
	node := srv.getQRDBNode()
	return iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: iam.NewMemoryStorage(),
		RoleStorage: iam.NewQRDBRoleStorage(newPlatformRoleClientResolver(srv.qrdbClient).
			withServiceContext(nodeServiceContext(node)).
			withSystemRoleService(nodeSystemRoleService(node))),
	})
}

// builtInRoles seeds tenantID's built-in roles, as the node does with no
// caller, and returns the IDs of its administrator and operator roles.
func builtInRoles(t *testing.T, store *iam.IdentityStore, tenantID string) (adminID, operatorID string) {
	t.Helper()
	ctx := systemRoleWorkIn(context.Background(), tenantID)
	_, err := store.ReconcileBuiltInRoles(ctx, tenantID)
	require.NoError(t, err, "role work with no caller")
	admin, err := store.GetRoleByName(ctx, tenantID, "admin")
	require.NoError(t, err)
	operator, err := store.GetRoleByName(ctx, tenantID, "operator")
	require.NoError(t, err)
	return admin.ID, operator.ID
}

// TestPlatformRoleStore_RoleWritesAreDecidedForTheCaller drives role writes on
// a node that decides every call: the tenant's administrator creates and
// updates a role, and a user without the permission, an administrator of
// another tenant and an administrator granting more than it holds are refused.
// An administrator holds no key-value permission, so a role that grants them
// is written by a user who is an operator as well.
func TestPlatformRoleStore_RoleWritesAreDecidedForTheCaller(t *testing.T) {
	const otherTenant = "tenant-b"
	srv := newEnforcingNode(t)
	store := productionRoleStore(srv)
	adminRole, operatorRole := builtInRoles(t, store, aliceTenant)
	otherAdminRole, _ := builtInRoles(t, store, otherTenant)
	admin := callerIn(aliceTenant, adminRole)

	helpDesk := []string{"users:read", "users:list"}
	created, err := store.CreateRole(admin, aliceTenant, iam.CreateRoleOptions{ID: "app", Name: "app", Permissions: helpDesk})
	require.NoError(t, err, "the tenant's administrator creates a role")
	assert.ElementsMatch(t, helpDesk, created.Permissions)
	reduced := []string{"users:read"}
	_, err = store.UpdateRole(admin, aliceTenant, "app", iam.UpdateRoleOptions{Permissions: &reduced})
	require.NoError(t, err, "the tenant's administrator updates it")

	for name, ctx := range map[string]context.Context{
		"a user without the permission":       callerIn(aliceTenant),
		"an administrator of another tenant":  tenantctx.WithTenant(callerIn(otherTenant, otherAdminRole), aliceTenant),
		"the same, bound to their own tenant": callerIn(otherTenant, otherAdminRole),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := store.CreateRole(ctx, aliceTenant, iam.CreateRoleOptions{ID: "refused", Name: "refused"})
			require.Error(t, err, "create")
			_, err = store.UpdateRole(ctx, aliceTenant, "app", iam.UpdateRoleOptions{Permissions: &helpDesk})
			require.Error(t, err, "update")
		})
	}

	dataPlane := iam.CreateRoleOptions{
		ID: "wider", Name: "wider",
		Permissions: []string{"kv:get", "kv:put", "kv:delete", "kv:list", "kv:range", "batch:execute"},
	}
	_, err = store.CreateRole(admin, aliceTenant, dataPlane)
	require.Error(t, err, "an administrator grants no permission it does not hold")
	dataPlane.ID, dataPlane.Name = "data-plane", "data-plane"
	_, err = store.CreateRole(callerIn(aliceTenant, adminRole, operatorRole), aliceTenant, dataPlane)
	require.NoError(t, err, "an administrator who is an operator too holds them")

	inTenant := tenantctx.WithTenant(context.Background(), aliceTenant)
	for _, id := range []string{"refused", "wider"} {
		_, err = store.GetRole(inTenant, aliceTenant, id)
		require.Error(t, err, "%s was not stored", id)
	}
	kept, err := store.GetRole(inTenant, aliceTenant, "app")
	require.NoError(t, err)
	assert.Equal(t, reduced, kept.Permissions, "a refused update changes nothing")
}
