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

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// tenantRecordingRoleClient records the target tenant the context of each
// role call binds. go-qrdb acts on a role in that tenant and refuses a role of
// any other, so QRDBRoleStorage must bind the role's own tenant.
type tenantRecordingRoleClient struct {
	qrdbtransport.RoleClient
	got map[string]string
}

func (c *tenantRecordingRoleClient) record(ctx context.Context, verb string) {
	tenant, ok := qrdbsdk.TenantFromContext(ctx)
	if !ok {
		tenant = "<unbound>"
	}
	c.got[verb] = tenant
}

func (c *tenantRecordingRoleClient) CreateRole(ctx context.Context, req *qrdbtransport.CreateRoleRequest) (*qrdbtransport.Role, error) {
	c.record(ctx, "create")
	return &qrdbtransport.Role{ID: req.ID, TenantID: req.TenantID}, nil
}

func (c *tenantRecordingRoleClient) GetRole(ctx context.Context, id string) (*qrdbtransport.Role, error) {
	c.record(ctx, "get")
	return &qrdbtransport.Role{ID: id}, nil
}

func (c *tenantRecordingRoleClient) GetRoleByName(ctx context.Context, req *qrdbtransport.GetRoleByNameRequest) (*qrdbtransport.Role, error) {
	c.record(ctx, "get_by_name")
	return &qrdbtransport.Role{Name: req.Name, TenantID: req.TenantID}, nil
}

func (c *tenantRecordingRoleClient) UpdateRole(ctx context.Context, req *qrdbtransport.UpdateRoleRequest) (*qrdbtransport.Role, error) {
	c.record(ctx, "update")
	return &qrdbtransport.Role{ID: req.ID}, nil
}

func (c *tenantRecordingRoleClient) DeleteRole(ctx context.Context, _ string) error {
	c.record(ctx, "delete")
	return nil
}

func (c *tenantRecordingRoleClient) ListRoles(ctx context.Context, _ *qrdbtransport.ListRolesRequest) (*qrdbtransport.ListRolesResponse, error) {
	c.record(ctx, "list")
	return &qrdbtransport.ListRolesResponse{}, nil
}

// TestQRDBRoleStorage_BindsTheRoleTenant proves every role call runs in the
// role's own tenant: an unbound context would target the system tenant, where
// go-qrdb refuses a tenant's role.
func TestQRDBRoleStorage_BindsTheRoleTenant(t *testing.T) {
	const tenant = "tenant-a"
	fc := &tenantRecordingRoleClient{got: map[string]string{}}
	s := NewQRDBRoleStorage(&fakeRoleResolver{client: fc})
	ctx := context.Background()

	require.NoError(t, s.CreateRole(ctx, &Role{ID: "r1", Name: "reader", TenantID: tenant}))
	_, err := s.GetRole(ctx, tenant, "r1")
	require.NoError(t, err)
	_, err = s.GetRoleByName(ctx, tenant, "reader")
	require.NoError(t, err)
	require.NoError(t, s.UpdateRole(ctx, &Role{ID: "r1", Name: "reader", TenantID: tenant}))
	require.NoError(t, s.DeleteRole(ctx, tenant, "r1"))
	_, err = s.ListRoles(ctx, tenant, ListOptions{Limit: 10})
	require.NoError(t, err)

	for _, verb := range []string{"create", "get", "get_by_name", "update", "delete", "list"} {
		assert.Equalf(t, tenant, fc.got[verb], "%s must bind the role's tenant", verb)
	}
}

// TestQRDBRoleStorage_NoTenantIsRefused proves a call naming no tenant is
// refused before go-qrdb is asked: an empty tenant is never read as the
// system tenant.
func TestQRDBRoleStorage_NoTenantIsRefused(t *testing.T) {
	fc := &tenantRecordingRoleClient{got: map[string]string{}}
	s := NewQRDBRoleStorage(&fakeRoleResolver{client: fc})

	_, err := s.GetRole(context.Background(), "", "r1")
	var empty *EmptyRoleTenantError
	require.ErrorAs(t, err, &empty)
	_, asked := fc.got["get"]
	assert.False(t, asked, "go-qrdb was asked for a role of no tenant")
}
