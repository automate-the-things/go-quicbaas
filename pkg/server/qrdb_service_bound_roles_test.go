// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// boundMarkerKey marks the context the test bind derives.
type boundMarkerKey struct{}

// testBind stands in for the service context: it marks the context it derives.
func testBind(ctx context.Context) (context.Context, error) {
	return context.WithValue(ctx, boundMarkerKey{}, true), nil
}

func isBound(ctx context.Context) bool {
	v, _ := ctx.Value(boundMarkerKey{}).(bool)
	return v
}

// recordingRoleClient records whether each call ran on the bound context.
type recordingRoleClient struct {
	transport.RoleClient
	bound map[string]bool
}

func (c *recordingRoleClient) GetRole(ctx context.Context, _ string) (*transport.Role, error) {
	c.bound["GetRole"] = isBound(ctx)
	return &transport.Role{}, nil
}

func (c *recordingRoleClient) GetRoleByName(ctx context.Context, _ *transport.GetRoleByNameRequest) (*transport.Role, error) {
	c.bound["GetRoleByName"] = isBound(ctx)
	return &transport.Role{}, nil
}

func (c *recordingRoleClient) ListRoles(ctx context.Context, _ *transport.ListRolesRequest) (*transport.ListRolesResponse, error) {
	c.bound["ListRoles"] = isBound(ctx)
	return &transport.ListRolesResponse{}, nil
}

func (c *recordingRoleClient) CreateRole(ctx context.Context, _ *transport.CreateRoleRequest) (*transport.Role, error) {
	c.bound["CreateRole"] = isBound(ctx)
	return &transport.Role{}, nil
}

func driveRoleClient(t *testing.T, rc transport.RoleClient, ctx context.Context) {
	t.Helper()
	_, err := rc.GetRole(ctx, "r")
	require.NoError(t, err)
	_, err = rc.GetRoleByName(ctx, &transport.GetRoleByNameRequest{})
	require.NoError(t, err)
	_, err = rc.ListRoles(ctx, &transport.ListRolesRequest{})
	require.NoError(t, err)
	_, err = rc.CreateRole(ctx, &transport.CreateRoleRequest{})
	require.NoError(t, err)
}

// A role read with no caller runs as the service principal; a write never
// does, so go-qrdb decides its grantor rule against the caller.
func TestIssuerRoleClient_ReadWithNoCallerRunsAsServicePrincipal(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	driveRoleClient(t, newIssuerRoleClient(inner, testBind, nil), context.Background())

	assert.True(t, inner.bound["GetRole"])
	assert.True(t, inner.bound["GetRoleByName"])
	assert.True(t, inner.bound["ListRoles"])
	assert.False(t, inner.bound["CreateRole"], "a write keeps the caller's context")
}

// A call that carries its caller runs as that caller, reads included.
func TestIssuerRoleClient_CallerKeepsItsIdentity(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "alice", TenantID: "acme"})
	driveRoleClient(t, newIssuerRoleClient(inner, testBind, nil), ctx)

	for method, bound := range inner.bound {
		assert.Falsef(t, bound, "%s ran as the service principal for a caller", method)
	}
}

// A bind that fails refuses the read; nothing reaches the role client.
func TestIssuerRoleClient_BindFailureRefusesTheRead(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	refused := errors.New("no principal")
	rc := newIssuerRoleClient(inner, func(context.Context) (context.Context, error) { return nil, refused }, nil)

	_, err := rc.GetRole(context.Background(), "r")
	require.ErrorIs(t, err, refused)
	_, err = rc.GetRoleByName(context.Background(), &transport.GetRoleByNameRequest{})
	require.ErrorIs(t, err, refused)
	_, err = rc.ListRoles(context.Background(), &transport.ListRolesRequest{})
	require.ErrorIs(t, err, refused)
	assert.Empty(t, inner.bound)
}

// With no bind the role client is returned as it is.
func TestIssuerRoleClient_NilBindKeepsTheClient(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	assert.Same(t, inner, newIssuerRoleClient(inner, nil, nil))
}

// recordingRBACClient records whether ListPermissions ran on the bound context.
type recordingRBACClient struct {
	transport.RBACClient
	bound bool
}

func (c *recordingRBACClient) ListPermissions(ctx context.Context, _ *transport.Identity) ([]transport.PermissionInfo, error) {
	c.bound = isBound(ctx)
	return nil, nil
}

// A subject's effective permissions are resolved as the service principal,
// whoever the call's caller is.
func TestIssuerRBACClient_ResolveRunsAsServicePrincipal(t *testing.T) {
	inner := &recordingRBACClient{}
	rbac := &issuerRBACClient{RBACClient: inner, bind: testBind}
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "alice", TenantID: "acme"})

	_, err := rbac.ListPermissions(ctx, &transport.Identity{Subject: "bob", TenantID: "acme"})
	require.NoError(t, err)
	assert.True(t, inner.bound)
}

// fakeNodeRoles is the node's own Role service: it answers one role and
// records each read.
type fakeNodeRoles struct {
	qrdbsdk.RoleServicer
	role  *qrdbsdk.Role
	reads int
}

func (f *fakeNodeRoles) GetRole(_ context.Context, id string) (*qrdbsdk.Role, error) {
	f.reads++
	if f.role == nil || f.role.ID != id {
		return nil, &qrdbsdk.RoleNotFoundError{ID: id}
	}
	return f.role, nil
}

// ResolvePermissions answers the held role's permissions for its tenant.
func (f *fakeNodeRoles) ResolvePermissions(ctx context.Context, roleIDs []string) ([]qrdbsdk.Permission, error) {
	f.reads++
	tenantID, _ := qrdbsdk.TenantFromContext(ctx)
	if f.role == nil || f.role.TenantID != tenantID || len(roleIDs) != 1 || roleIDs[0] != f.role.ID {
		return nil, nil
	}
	return f.role.Permissions, nil
}

func nodeRolesOf(f *fakeNodeRoles) func() qrdbsdk.RoleServicer {
	return func() qrdbsdk.RoleServicer { return f }
}

// A role read by id with no caller in a tenant the context names is made on
// the node's own Role service, never as the service principal, and answers
// the tenant's role.
func TestIssuerRoleClient_NoCallerTenantReadUsesTheNodeRoles(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	node := &fakeNodeRoles{role: &qrdbsdk.Role{ID: "r", Name: "Admin", TenantID: "acme", Permissions: []qrdbsdk.Permission{"users:read"}}}
	rc := newIssuerRoleClient(inner, testBind, nodeRolesOf(node))

	got, err := rc.GetRole(qrdbsdk.ContextWithTenant(context.Background(), "acme"), "r")
	require.NoError(t, err)
	assert.Equal(t, "Admin", got.Name)
	assert.Equal(t, "acme", got.TenantID)
	assert.Equal(t, []string{"users:read"}, got.Permissions)
	assert.Equal(t, 1, node.reads)
	assert.NotContains(t, inner.bound, "GetRole", "the read must not reach the service principal's client")
}

// The node's Role service answers only a role of the tenant the context
// names: another tenant's role is not found.
func TestIssuerRoleClient_NoCallerTenantReadRefusesAnotherTenantsRole(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	node := &fakeNodeRoles{role: &qrdbsdk.Role{ID: "r", Name: "Admin", TenantID: "other"}}
	rc := newIssuerRoleClient(inner, testBind, nodeRolesOf(node))

	_, err := rc.GetRole(qrdbsdk.ContextWithTenant(context.Background(), "acme"), "r")
	var notFound *qrdbsdk.RoleNotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.NotContains(t, inner.bound, "GetRole")
}

// A read with a caller, a read in no named tenant, and a read while the node
// serves no Role service stay where they were.
func TestIssuerRoleClient_NodeRolesOnlyForNoCallerTenantReads(t *testing.T) {
	node := &fakeNodeRoles{role: &qrdbsdk.Role{ID: "r", TenantID: "acme"}}

	inner := &recordingRoleClient{bound: map[string]bool{}}
	caller := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.Background(), "acme"), &qrdbsdk.Identity{Subject: "alice", TenantID: "acme"})
	_, err := newIssuerRoleClient(inner, testBind, nodeRolesOf(node)).GetRole(caller, "r")
	require.NoError(t, err)
	assert.False(t, inner.bound["GetRole"], "a caller's read runs as the caller")

	inner = &recordingRoleClient{bound: map[string]bool{}}
	_, err = newIssuerRoleClient(inner, testBind, nodeRolesOf(node)).GetRole(context.Background(), "r")
	require.NoError(t, err)
	assert.True(t, inner.bound["GetRole"], "a read in no named tenant runs as the service principal")

	inner = &recordingRoleClient{bound: map[string]bool{}}
	noNode := func() qrdbsdk.RoleServicer { return nil }
	_, err = newIssuerRoleClient(inner, testBind, noNode).GetRole(qrdbsdk.ContextWithTenant(context.Background(), "acme"), "r")
	require.NoError(t, err)
	assert.True(t, inner.bound["GetRole"], "without a node Role service the read runs as the service principal")

	assert.Equal(t, 0, node.reads)
}

// With a node Role service, a subject's permissions are resolved on it in the
// subject's own tenant, and the service principal's client is not called.
func TestIssuerRBACClient_TenantSubjectResolvesOnTheNodeRoles(t *testing.T) {
	inner := &recordingRBACClient{}
	node := &fakeNodeRoles{role: &qrdbsdk.Role{ID: "r", TenantID: "acme", Permissions: []qrdbsdk.Permission{qrdbsdk.PermissionRolesRead}}}
	rbac := &issuerRBACClient{RBACClient: inner, bind: testBind, nodeRoles: nodeRolesOf(node)}

	got, err := rbac.ListPermissions(context.Background(), &transport.Identity{Subject: "bob", TenantID: "acme", Roles: []string{"r"}})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, string(qrdbsdk.PermissionRolesRead), got[0].Name)
	assert.Positive(t, node.reads)
	assert.False(t, inner.bound, "the service principal's client must not be called")
}

// A subject in no named tenant, or a node with no Role service, resolves as
// the service principal, as before.
func TestIssuerRBACClient_NodeRolesOnlyForATenantSubject(t *testing.T) {
	node := &fakeNodeRoles{}

	inner := &recordingRBACClient{}
	rbac := &issuerRBACClient{RBACClient: inner, bind: testBind, nodeRoles: nodeRolesOf(node)}
	_, err := rbac.ListPermissions(context.Background(), &transport.Identity{Subject: "bob"})
	require.NoError(t, err)
	assert.True(t, inner.bound)

	inner = &recordingRBACClient{}
	rbac = &issuerRBACClient{RBACClient: inner, bind: testBind, nodeRoles: func() qrdbsdk.RoleServicer { return nil }}
	_, err = rbac.ListPermissions(context.Background(), &transport.Identity{Subject: "bob", TenantID: "acme"})
	require.NoError(t, err)
	assert.True(t, inner.bound)
	assert.Equal(t, 0, node.reads)
}
