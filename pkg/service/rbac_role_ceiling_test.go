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

package service

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ceilingHolds grants all permissions, or exactly those in held; outage makes
// every decision fail undecided (not a denial).
type ceilingHolds struct {
	all    bool
	held   map[string]bool
	outage bool
}

func (c ceilingHolds) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	if c.outage {
		return stderrors.New("stored-user lookup failed")
	}
	if c.all || c.held[resource+":"+action] {
		return nil
	}
	return &qrdbsdk.PermissionDeniedError{}
}

func ceilingCtx(tenantID string, authz qrdbsdk.Authorizer) context.Context {
	ctx := tenantctx.WithTenant(context.Background(), tenantID)
	return iam.ContextWithRoleCeiling(ctx, authz, &qrdbsdk.Identity{Subject: "op", TenantID: tenantID})
}

func requireCeilingCode(t *testing.T, err error, want dberrors.ErrorCode) {
	t.Helper()
	var qErr *dberrors.QBError
	require.True(t, dberrors.As(err, &qErr), "err = %v", err)
	assert.Equal(t, want, qErr.Code)
}

// #2963 review P0 1: the RBAC role service the QuicBaaS gRPC RPCs and the
// qrdb_role_* MCP tools share bounds CreateRole by the caller's grants.
func TestRoleStore_RoleCeiling_CreateRole(t *testing.T) {
	const tenant = "tenant-ceil"
	svc, _ := newRoleStoreTestService(t, tenant)
	req := &AuthCreateRoleRequest{RoleName: "writer", Permissions: []string{"kv:get", "kv:put"}}
	created := func() bool {
		resp, err := svc.ListAuthRoles(ceilingCtx(tenant, ceilingHolds{all: true}), &AuthListRolesRequest{})
		require.NoError(t, err)
		return len(resp.Roles) > 0
	}

	_, err := svc.CreateAuthRole(tenantctx.WithTenant(context.Background(), tenant), req)
	requireCeilingCode(t, err, dberrors.ErrUnavailable)
	assert.False(t, created(), "no ceiling bound: nothing may be written")

	_, err = svc.CreateAuthRole(ceilingCtx(tenant, ceilingHolds{held: map[string]bool{"kv:get": true}}), req)
	requireCeilingCode(t, err, dberrors.ErrForbidden)
	assert.NotContains(t, err.Error(), "kv:put", "the refusal must not name the permission")
	assert.False(t, created(), "a role above the caller's grants may not be written")

	_, err = svc.CreateAuthRole(ceilingCtx(tenant, ceilingHolds{outage: true}), req)
	requireCeilingCode(t, err, dberrors.ErrUnavailable)
	assert.False(t, created())

	_, err = svc.CreateAuthRole(ceilingCtx(tenant, ceilingHolds{held: map[string]bool{"kv:get": true, "kv:put": true}}), req)
	require.NoError(t, err)
	assert.True(t, created())
}

// #2963 review P0 1: AssignRole decides the ceiling on the role it binds.
func TestRoleStore_RoleCeiling_AssignRole(t *testing.T) {
	const tenant = "tenant-ceil"
	storage := iam.NewMemoryStorage()
	is := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: storage, RoleStorage: storage})
	svc, ctx := newRoleStoreTestServiceWithStore(t, tenant, is)
	require.NoError(t, storage.CreateRole(ctx, &iam.Role{ID: "r-del", TenantID: tenant, Name: "deleter", Permissions: []string{"users:delete"}}))
	require.NoError(t, storage.CreateUser(ctx, &iam.User{ID: 1, TenantID: tenant, Username: "alice", Name: "Alice", Email: "alice@ceil.test"}))
	req := &AuthAssignRoleRequest{Username: "alice", RoleName: "deleter"}
	roles := func() []string {
		u, err := storage.GetUser(ctx, tenant, 1)
		require.NoError(t, err)
		return u.Roles
	}

	_, err := svc.AssignRole(tenantctx.WithTenant(context.Background(), tenant), req)
	requireCeilingCode(t, err, dberrors.ErrUnavailable)
	assert.Empty(t, roles())

	_, err = svc.AssignRole(ceilingCtx(tenant, ceilingHolds{held: map[string]bool{"kv:get": true}}), req)
	requireCeilingCode(t, err, dberrors.ErrForbidden)
	assert.Empty(t, roles(), "a role above the caller's grants may not be assigned")

	_, err = svc.AssignRole(ceilingCtx(tenant, ceilingHolds{outage: true}), req)
	requireCeilingCode(t, err, dberrors.ErrUnavailable)
	assert.Empty(t, roles())

	_, err = svc.AssignRole(ceilingCtx(tenant, ceilingHolds{held: map[string]bool{"users:delete": true}}), req)
	require.NoError(t, err)
	assert.Equal(t, []string{"r-del"}, roles())
}
