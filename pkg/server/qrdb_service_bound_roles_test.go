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
	driveRoleClient(t, newIssuerRoleClient(inner, testBind), context.Background())

	assert.True(t, inner.bound["GetRole"])
	assert.True(t, inner.bound["GetRoleByName"])
	assert.True(t, inner.bound["ListRoles"])
	assert.False(t, inner.bound["CreateRole"], "a write keeps the caller's context")
}

// A call that carries its caller runs as that caller, reads included.
func TestIssuerRoleClient_CallerKeepsItsIdentity(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "alice", TenantID: "acme"})
	driveRoleClient(t, newIssuerRoleClient(inner, testBind), ctx)

	for method, bound := range inner.bound {
		assert.Falsef(t, bound, "%s ran as the service principal for a caller", method)
	}
}

// A bind that fails refuses the read; nothing reaches the role client.
func TestIssuerRoleClient_BindFailureRefusesTheRead(t *testing.T) {
	inner := &recordingRoleClient{bound: map[string]bool{}}
	refused := errors.New("no principal")
	rc := newIssuerRoleClient(inner, func(context.Context) (context.Context, error) { return nil, refused })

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
	assert.Same(t, inner, newIssuerRoleClient(inner, nil))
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
