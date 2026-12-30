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

package grpc

import (
	"context"
	stderrors "errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ceilingIAMService is the argument fixture's IAM service with roles to look
// up and role writes that record whether they ran.
type ceilingIAMService struct {
	*argumentIAMService
	roles                                  map[string]*iam.Role
	roleCreated, roleUpdated, roleAssigned bool
}

func (s *ceilingIAMService) GetRole(_ context.Context, _, roleID string) (*iam.Role, error) {
	role, ok := s.roles[roleID]
	if !ok {
		return nil, iam.ErrRoleNotFound
	}
	return role, nil
}

func (s *ceilingIAMService) CreateRole(_ context.Context, role *iam.Role) (*iam.Role, error) {
	s.roleCreated = true
	return role, nil
}

func (s *ceilingIAMService) UpdateRole(_ context.Context, role *iam.Role) (*iam.Role, error) {
	s.roleUpdated = true
	return role, nil
}

func (s *ceilingIAMService) AssignRole(context.Context, string, uint64, string) error {
	s.roleAssigned = true
	return nil
}

// ceilingRouteGrants are the method and argument permissions the user and
// role writes ask before the ceiling; the tests hold them so what they
// observe is the ceiling alone.
var ceilingRouteGrants = []string{"users:create", "users:update", "roles:assign", "roles:unassign"}

// newCeilingIAMServer builds the argument fixture's server over a service
// whose "reader" role grants kv:get and whose "admin" role grants kv:get and
// users:delete. The authorizer holds the route grants plus held.
func newCeilingIAMServer(t *testing.T, held ...string) (*IAMServer, *ceilingIAMService, *recordingAuthorizer) {
	t.Helper()
	authz := newRecordingAuthorizer(append(append([]string(nil), ceilingRouteGrants...), held...)...)
	srv, arg := newArgumentIAMServer(t, authz)
	svc := &ceilingIAMService{
		argumentIAMService: arg,
		roles: map[string]*iam.Role{
			"reader": {ID: "reader", TenantID: argumentTenant, Permissions: []string{"kv:get"}},
			"admin":  {ID: "admin", TenantID: argumentTenant, Permissions: []string{"kv:get", "users:delete"}},
		},
	}
	srv.iamService = svc
	return srv, svc, authz
}

// ceilingAsked returns the permissions authz was asked other than the route
// grants.
func ceilingAsked(authz *recordingAuthorizer) []string {
	authz.mu.Lock()
	defer authz.mu.Unlock()
	var out []string
	for _, p := range authz.asked {
		route := false
		for _, g := range ceilingRouteGrants {
			if p == g {
				route = true
				break
			}
		}
		if !route {
			out = append(out, p)
		}
	}
	return out
}

func requireCeilingRefusal(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "got %v", err)
	assert.NotContains(t, status.Convert(err).Message(), "users:delete", "the refusal must name no permission")
	assert.NotContains(t, status.Convert(err).Message(), "delete", "the refusal must name no permission")
}

func TestIAMServer_RoleCeiling_CreateRoleRefusedAboveGrants(t *testing.T) {
	srv, svc, _ := newCeilingIAMServer(t, "kv:get")
	_, err := srv.CreateRole(argumentAuthzContext(), &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"kv:get", "users:delete"},
	})
	requireCeilingRefusal(t, err)
	assert.False(t, svc.roleCreated, "a refused role must not be written")
}

func TestIAMServer_RoleCeiling_UpdateRoleRefusedAboveGrants(t *testing.T) {
	srv, svc, _ := newCeilingIAMServer(t, "kv:get")
	_, err := srv.UpdateRole(argumentAuthzContext(), &iampb.UpdateRoleRequest{
		TenantId: argumentTenant, RoleId: "r1", Name: "R1", Permissions: []string{"users:delete"},
	})
	requireCeilingRefusal(t, err)
	assert.False(t, svc.roleUpdated, "a refused role must not be written")
}

func TestIAMServer_RoleCeiling_AssignRoleRefusedAboveGrants(t *testing.T) {
	srv, svc, _ := newCeilingIAMServer(t, "kv:get")
	_, err := srv.AssignRole(argumentAuthzContext(), &iampb.AssignRoleRequest{
		TenantId: argumentTenant, UserId: "7", Role: "admin",
	})
	requireCeilingRefusal(t, err)
	assert.False(t, svc.roleAssigned, "a refused role must not be assigned")
}

func TestIAMServer_RoleCeiling_CreateUserWithRolesRefusedAboveGrants(t *testing.T) {
	srv, svc, _ := newCeilingIAMServer(t, "kv:get")
	_, err := srv.CreateUser(argumentAuthzContext(), &iampb.CreateUserRequest{
		TenantId: argumentTenant, Email: "bob@example.com", Roles: []string{"reader", "admin"},
	})
	requireCeilingRefusal(t, err)
	assert.False(t, svc.created, "a refused user must not be written")
}

func TestIAMServer_RoleCeiling_UpdateUserWithRolesRefusedAboveGrants(t *testing.T) {
	srv, svc, _ := newCeilingIAMServer(t, "kv:get")
	_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Roles: []string{"admin"},
	})
	requireCeilingRefusal(t, err)
	assert.False(t, svc.updated, "a refused user must not be written")
}

// ceilingScopedContext is argumentAuthzContext with a token scope that also
// carries extra: a caller delegates only permissions both its token scope and
// the PDP allow.
func ceilingScopedContext(extra ...string) context.Context {
	scope := append([]string{"users:*", "roles:*"}, extra...)
	ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), argumentTenant),
		&qrdbsdk.Identity{Subject: "alice", TenantID: argumentTenant, ScopePermissions: scope})
	return withArgumentBearer(auth.ContextWithIdentitySubject(ctx))
}

// outageAuthorizer is the recording authorizer, except that it cannot decide
// the permissions in fail: it answers them with an error that is not a
// denial, as go-qrdb's authorizer does when the stored-user lookup fails.
type outageAuthorizer struct {
	*recordingAuthorizer
	fail map[string]bool
}

func (a *outageAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if a.fail[resource+":"+action] {
		return stderrors.New("stored-user lookup failed")
	}
	return a.recordingAuthorizer.Authorize(ctx, identity, resource, action)
}

// Finding 2 (#2963 review): the PDP decides on the account's stored roles,
// so a token whose scope lacks a permission cannot delegate it even though
// the account holds it. Nothing is written and the PDP is never asked it.
func TestIAMServer_RoleCeiling_TokenScopeBoundsDelegation(t *testing.T) {
	srv, svc, authz := newCeilingIAMServer(t, "kv:get", "users:delete")
	ctx := argumentAuthzContext() // scope users:*, roles:*

	_, err := srv.CreateRole(ctx, &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"kv:get"},
	})
	requireCeilingRefusal(t, err)
	assert.False(t, svc.roleCreated)
	_, err = srv.AssignRole(ctx, &iampb.AssignRoleRequest{TenantId: argumentTenant, UserId: "7", Role: "reader"})
	requireCeilingRefusal(t, err)
	assert.False(t, svc.roleAssigned)
	assert.NotContains(t, ceilingAsked(authz), "kv:get", "a permission outside the token scope is refused before the PDP")

	// Within the token scope the same writes are decided by the PDP.
	_, err = srv.CreateRole(ceilingScopedContext("kv:get"), &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"kv:get"},
	})
	require.NoError(t, err)
	assert.True(t, svc.roleCreated)
}

// Finding 8 (#2963 review): an authorizer that cannot decide is Unavailable,
// not PermissionDenied, with the same fixed text, and nothing is written.
func TestIAMServer_RoleCeiling_AuthorizerOutageUnavailable(t *testing.T) {
	srv, svc, rec := newCeilingIAMServer(t)
	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer {
		return &outageAuthorizer{recordingAuthorizer: rec, fail: map[string]bool{"kv:get": true}}
	})
	_, err := srv.CreateRole(ceilingScopedContext("kv:get"), &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"kv:get"},
	})
	require.Error(t, err)
	assert.Equal(t, codes.Unavailable, status.Code(err), "got %v", err)
	assert.Equal(t, (&iam.RoleCeilingError{}).Error(), status.Convert(err).Message())
	assert.False(t, svc.roleCreated)

	_, err = srv.AssignRole(ceilingScopedContext("kv:get"), &iampb.AssignRoleRequest{TenantId: argumentTenant, UserId: "7", Role: "reader"})
	require.Error(t, err)
	assert.Equal(t, codes.Unavailable, status.Code(err), "got %v", err)
	assert.False(t, svc.roleAssigned)
}

func TestIAMServer_RoleCeiling_HeldPermissionsAllowed(t *testing.T) {
	srv, svc, _ := newCeilingIAMServer(t, "kv:get", "users:delete")
	ctx := ceilingScopedContext("kv:get", "users:delete")

	_, err := srv.CreateRole(ctx, &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"kv:get", "users:delete"},
	})
	require.NoError(t, err)
	_, err = srv.UpdateRole(ctx, &iampb.UpdateRoleRequest{
		TenantId: argumentTenant, RoleId: "r1", Name: "R1", Permissions: []string{"kv:get"},
	})
	require.NoError(t, err)
	_, err = srv.AssignRole(ctx, &iampb.AssignRoleRequest{TenantId: argumentTenant, UserId: "7", Role: "admin"})
	require.NoError(t, err)
	_, err = srv.CreateUser(ctx, &iampb.CreateUserRequest{
		TenantId: argumentTenant, Email: "bob@example.com", Roles: []string{"admin"},
	})
	require.NoError(t, err)
	_, err = srv.UpdateUser(ctx, &iampb.UpdateUserRequest{TenantId: argumentTenant, UserId: "7", Roles: []string{"reader"}})
	require.NoError(t, err)

	assert.True(t, svc.roleCreated)
	assert.True(t, svc.roleUpdated)
	assert.True(t, svc.roleAssigned)
	assert.True(t, svc.created)
	assert.True(t, svc.updated)
}

func TestIAMServer_RoleCeiling_EmptyPermissionsAskNothing(t *testing.T) {
	srv, svc, authz := newCeilingIAMServer(t)
	_, err := srv.CreateRole(argumentAuthzContext(), &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"", "  "},
	})
	require.NoError(t, err)
	assert.True(t, svc.roleCreated)
	assert.Empty(t, ceilingAsked(authz), "an empty permission set asks nothing")
}

func TestIAMServer_RoleCeiling_MissingRoleNotFound(t *testing.T) {
	srv, svc, authz := newCeilingIAMServer(t, "kv:get", "users:delete")
	_, err := srv.AssignRole(argumentAuthzContext(), &iampb.AssignRoleRequest{
		TenantId: argumentTenant, UserId: "7", Role: "missing",
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err), "got %v", err)
	assert.False(t, svc.roleAssigned)
	assert.Empty(t, ceilingAsked(authz), "a missing role is refused before any ceiling decision")
}

func TestIAMServer_RoleCeiling_NoAuthorizerUnavailable(t *testing.T) {
	srv, svc, _ := newCeilingIAMServer(t, "kv:get")
	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return nil })
	_, err := srv.CreateRole(argumentAuthzContext(), &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"kv:get"},
	})
	require.Error(t, err)
	assert.Equal(t, codes.Unavailable, status.Code(err), "got %v", err)
	assert.False(t, svc.roleCreated, "no authorizer must refuse the write")
}

func TestIAMServer_RoleCeiling_AsksInTargetTenant(t *testing.T) {
	srv, _, authz := newCeilingIAMServer(t, "kv:get")
	_, err := srv.CreateRole(ceilingScopedContext("kv:get"), &iampb.CreateRoleRequest{
		TenantId: argumentTenant, Id: "r1", Name: "R1", Permissions: []string{"kv:get"},
	})
	require.NoError(t, err)

	authz.mu.Lock()
	defer authz.mu.Unlock()
	require.Equal(t, []string{"kv:get"}, authz.asked)
	require.Len(t, authz.tenants, 1)
	assert.Equal(t, argumentTenant, authz.tenants[0])
	require.Len(t, authz.identities, 1)
	assert.Equal(t, "alice", authz.identities[0].Subject, "the ceiling is decided with the caller's own identity")
}
