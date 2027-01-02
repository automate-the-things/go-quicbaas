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

	"github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// recordingRoleService is the node's in-process role service double: it
// records the tenant each call's context binds, and the identity each read's
// context carries.
type recordingRoleService struct {
	role.RoleServicer
	creates     int
	reads       []string
	gotTenant   string
	gotIdentity *qrdbsdk.Identity
}

func (s *recordingRoleService) recordRead(ctx context.Context, name string) {
	s.reads = append(s.reads, name)
	s.gotTenant, _ = qrdbsdk.TenantFromContext(ctx)
	s.gotIdentity = qrdbsdk.IdentityFromContext(ctx)
}

func (s *recordingRoleService) GetRole(ctx context.Context, id string) (*role.Role, error) {
	s.recordRead(ctx, "GetRole")
	return &role.Role{ID: id, TenantID: s.gotTenant}, nil
}

func (s *recordingRoleService) GetRoleByName(ctx context.Context, tenantID, name string) (*role.Role, error) {
	s.recordRead(ctx, "GetRoleByName")
	return &role.Role{ID: "r1", Name: name, TenantID: tenantID}, nil
}

func (s *recordingRoleService) ListRoles(ctx context.Context, req *role.ListRolesRequest) (*role.ListRolesResponse, error) {
	s.recordRead(ctx, "ListRoles")
	return &role.ListRolesResponse{Roles: []*role.Role{{ID: "r1", TenantID: req.TenantID}}, Total: 1}, nil
}

func (s *recordingRoleService) CreateRole(ctx context.Context, req *role.CreateRoleRequest) (*role.Role, error) {
	s.creates++
	s.gotTenant, _ = qrdbsdk.TenantFromContext(ctx)
	return &role.Role{ID: req.ID, Name: req.Name, TenantID: req.TenantID, Permissions: req.Permissions}, nil
}

// recordingTransportRoleClient is the node's embedded role client double.
type recordingTransportRoleClient struct {
	transport.RoleClient
	creates int
	reads   []string
}

func (c *recordingTransportRoleClient) GetRole(_ context.Context, id string) (*transport.Role, error) {
	c.reads = append(c.reads, "GetRole")
	return &transport.Role{ID: id, TenantID: "tenant-a"}, nil
}

func (c *recordingTransportRoleClient) GetRoleByName(_ context.Context, req *transport.GetRoleByNameRequest) (*transport.Role, error) {
	c.reads = append(c.reads, "GetRoleByName")
	return &transport.Role{ID: "r1", Name: req.Name, TenantID: req.TenantID}, nil
}

func (c *recordingTransportRoleClient) ListRoles(_ context.Context, req *transport.ListRolesRequest) (*transport.ListRolesResponse, error) {
	c.reads = append(c.reads, "ListRoles")
	return &transport.ListRolesResponse{Roles: []*transport.Role{{ID: "r1", TenantID: req.TenantID}}, Total: 1}, nil
}

func (c *recordingTransportRoleClient) CreateRole(_ context.Context, req *transport.CreateRoleRequest) (*transport.Role, error) {
	c.creates++
	return &transport.Role{ID: req.ID, TenantID: req.TenantID}, nil
}

func newRecordingServiceRoleClient(svc role.RoleServicer, inner transport.RoleClient, bind serviceContextFunc) *serviceRoleClient {
	return &serviceRoleClient{
		inner:  inner,
		bind:   bind,
		system: func() role.RoleServicer { return svc },
	}
}

// TestServiceRoleClient_UnprincipaledWriteRunsInProcessInItsTenant proves a
// platform role write no principal is behind (one quicbaas's IAM layer has
// authorized) runs on the in-process role service in the tenant its context
// binds, not as the service principal, which go-qrdb refuses another tenant's
// role and any role carrying a permission it does not hold.
func TestServiceRoleClient_UnprincipaledWriteRunsInProcessInItsTenant(t *testing.T) {
	svc := &recordingRoleService{}
	inner := &recordingTransportRoleClient{}
	bound := 0
	c := newRecordingServiceRoleClient(svc, inner, func(ctx context.Context) (context.Context, error) {
		bound++
		return ctx, nil
	})

	ctx := qrdbsdk.ContextWithTenant(context.Background(), "tenant-a")
	got, err := c.CreateRole(ctx, &transport.CreateRoleRequest{
		ID: "r1", Name: "reader", TenantID: "tenant-a", Permissions: []string{"users:read"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, svc.creates)
	assert.Equal(t, "tenant-a", svc.gotTenant)
	assert.Equal(t, []string{"users:read"}, got.Permissions)
	assert.Zero(t, inner.creates, "the write must not reach the service principal's client")
	assert.Zero(t, bound, "the service principal must not be bound")
}

// TestServiceRoleClient_PrincipalKeepsItsCheck proves a call carrying a
// principal never reaches the in-process role service, which no grant guard
// checks: it is checked as that principal through the node's client.
func TestServiceRoleClient_PrincipalKeepsItsCheck(t *testing.T) {
	svc := &recordingRoleService{}
	inner := &recordingTransportRoleClient{}
	c := newRecordingServiceRoleClient(svc, inner, func(ctx context.Context) (context.Context, error) {
		return ctx, nil
	})

	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{TenantID: "tenant-a"})
	_, err := c.CreateRole(ctx, &transport.CreateRoleRequest{ID: "r1", Name: "reader", TenantID: "tenant-a"})
	require.NoError(t, err)
	assert.Zero(t, svc.creates)
	assert.Equal(t, 1, inner.creates)
}

// TestServiceRoleClient_SystemRoleWorkDropsTheCallerPrincipal proves that
// system role work started under a caller's principal (a tenant provisioned
// through the API by its administrator) runs on the in-process role service
// in the tenant it seeds, with the caller's principal dropped. Before the
// fix it went to the service principal's client, which go-qrdb refuses any
// role outside the system tenant, so every API-provisioned tenant failed.
func TestServiceRoleClient_SystemRoleWorkDropsTheCallerPrincipal(t *testing.T) {
	svc := &recordingRoleService{}
	inner := &recordingTransportRoleClient{}
	bound := 0
	c := newRecordingServiceRoleClient(svc, inner, func(ctx context.Context) (context.Context, error) {
		bound++
		return ctx, nil
	})

	caller := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{TenantID: qrdbsdk.SystemTenantID})
	ctx := systemRoleWorkIn(caller, "tenant-a")
	require.Nil(t, auth.IdentityFromContext(ctx), "system role work must carry no principal")

	_, err := c.CreateRole(ctx, &transport.CreateRoleRequest{ID: "r1", Name: "so", TenantID: "tenant-a"})
	require.NoError(t, err)
	assert.Equal(t, 1, svc.creates, "system role work must run on the in-process role service")
	assert.Equal(t, "tenant-a", svc.gotTenant, "system role work must run in the tenant it seeds")
	assert.Zero(t, inner.creates, "system role work must not reach the service principal's client")
	assert.Zero(t, bound, "the service principal must not be bound")
}

// TestServiceRoleClient_NoInProcessServiceRefusesWhenTheBindFails proves that
// with no in-process role service the write runs as the service principal,
// and a failed bind refuses it rather than sending it with no identity.
func TestServiceRoleClient_NoInProcessServiceRefusesWhenTheBindFails(t *testing.T) {
	inner := &recordingTransportRoleClient{}
	bindErr := errors.New("no service principal")
	c := &serviceRoleClient{
		inner: inner,
		bind:  func(context.Context) (context.Context, error) { return nil, bindErr },
	}

	_, err := c.CreateRole(context.Background(), &transport.CreateRoleRequest{ID: "r1", TenantID: "tenant-a"})
	require.ErrorIs(t, err, bindErr)
	assert.Zero(t, inner.creates)
}

// serviceRoleReads are the role reads of serviceRoleClient; each returns the
// ID and tenant of the role it read.
var serviceRoleReads = []struct {
	name string
	read func(ctx context.Context, c *serviceRoleClient) (*transport.Role, error)
}{
	{"GetRole", func(ctx context.Context, c *serviceRoleClient) (*transport.Role, error) {
		return c.GetRole(ctx, "r1")
	}},
	{"GetRoleByName", func(ctx context.Context, c *serviceRoleClient) (*transport.Role, error) {
		return c.GetRoleByName(ctx, &transport.GetRoleByNameRequest{TenantID: "tenant-a", Name: "reader"})
	}},
	{"ListRoles", func(ctx context.Context, c *serviceRoleClient) (*transport.Role, error) {
		resp, err := c.ListRoles(ctx, &transport.ListRolesRequest{TenantID: "tenant-a"})
		if err != nil {
			return nil, err
		}
		return resp.Roles[0], nil
	}},
}

// TestServiceRoleClient_ReadRunsInProcessInTheCallersTenant proves a role
// read made for a signed-in caller runs on the in-process role service in the
// tenant the context binds, with the caller's principal dropped, and not as
// the service principal, which go-qrdb refuses in every other tenant.
func TestServiceRoleClient_ReadRunsInProcessInTheCallersTenant(t *testing.T) {
	for _, tc := range serviceRoleReads {
		t.Run(tc.name, func(t *testing.T) {
			svc := &recordingRoleService{}
			inner := &recordingTransportRoleClient{}
			bound := 0
			c := newRecordingServiceRoleClient(svc, inner, func(ctx context.Context) (context.Context, error) {
				bound++
				return ctx, nil
			})

			ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{TenantID: "tenant-a"})
			ctx = qrdbsdk.ContextWithTenant(ctx, "tenant-a")
			got, err := tc.read(ctx, c)
			require.NoError(t, err)
			assert.Equal(t, "r1", got.ID)
			assert.Equal(t, "tenant-a", got.TenantID)
			assert.Equal(t, []string{tc.name}, svc.reads, "the read must reach the in-process role service once")
			assert.Equal(t, "tenant-a", svc.gotTenant, "the read must run in the caller's tenant")
			assert.Nil(t, svc.gotIdentity, "the read must carry no principal")
			assert.Empty(t, inner.reads, "the read must not reach the service principal's client")
			assert.Zero(t, bound, "the service principal must not be bound")
		})
	}
}

// TestServiceRoleClient_ReadWithNoInProcessServiceRunsAsTheServicePrincipal
// proves a role read on a client with no in-process role service binds the
// service principal and reaches the node's client.
func TestServiceRoleClient_ReadWithNoInProcessServiceRunsAsTheServicePrincipal(t *testing.T) {
	systems := map[string]systemRoleServiceFunc{
		"no service source": nil,
		"no service":        func() role.RoleServicer { return nil },
	}
	for _, tc := range serviceRoleReads {
		for name, system := range systems {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				inner := &recordingTransportRoleClient{}
				bound := 0
				c := &serviceRoleClient{
					inner: inner,
					bind: func(ctx context.Context) (context.Context, error) {
						bound++
						return ctx, nil
					},
					system: system,
				}

				got, err := tc.read(qrdbsdk.ContextWithTenant(context.Background(), "tenant-a"), c)
				require.NoError(t, err)
				assert.Equal(t, "r1", got.ID)
				assert.Equal(t, 1, bound, "the read must bind the service principal")
				assert.Equal(t, []string{tc.name}, inner.reads, "the read must reach the node's client once")
			})
		}
	}
}
