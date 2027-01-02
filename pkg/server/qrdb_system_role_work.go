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
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbperm "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
)

// System role work is the role writing no caller is behind: first-boot
// creating the system tenant's built-in roles, and a new tenant's built-in
// roles being seeded, provisioned or rolled back. Those roles carry every
// permission the build registers, which no principal is meant to be able to
// grant: go-qrdb's grant guard refuses a role create or update carrying a
// permission the calling principal does not hold, and the service principal
// holds only the role verbs themselves.
//
// go-qrdb's answer is that system work runs with no principal at all against
// the node's in-process role service, which the grant guard passes through
// (role.NewGrantGuard). That is the path go-xkms's first-boot takes. On an
// embedded node, quicbaas's system role work takes the same path; everything
// else keeps running as the service principal through the node's client.

// systemRoleWorkKey marks a context as system role work.
type systemRoleWorkKey struct{}

// withSystemRoleWork marks ctx as system role work and drops the caller's
// principal from it. System role work runs with no principal (see above): a
// tenant provisioned through the API carries its administrator's identity,
// and left in place that identity would send the seeding to the service
// principal, which go-qrdb refuses any role outside the system tenant. The
// API has already authorized the caller for the work that seeds the roles.
func withSystemRoleWork(ctx context.Context) context.Context {
	return auth.WithIdentity(context.WithValue(ctx, systemRoleWorkKey{}, true), nil)
}

// systemRoleWorkIn marks ctx as system role work in tenantID: go-qrdb acts
// in the tenant the context binds (an unbound context is the system tenant)
// and refuses work in any other, so the work is bound to the tenant whose
// roles it writes, never lifted across tenants.
func systemRoleWorkIn(ctx context.Context, tenantID string) context.Context {
	if tenantID != "" {
		ctx = qrdbsdk.ContextWithTenant(ctx, tenantID)
	}
	return withSystemRoleWork(ctx)
}

// systemRoleServiceFunc returns the node's in-process role service, or nil
// when there is none (no embedded node, or a sealed one).
type systemRoleServiceFunc func() role.RoleServicer

// nodeSystemRoleService returns the in-process role service of node, read on
// each call, or nil when there is no embedded node.
func nodeSystemRoleService(node *qrdbnode.Node) systemRoleServiceFunc {
	if node == nil {
		return nil
	}
	return func() role.RoleServicer {
		svcs := node.Services()
		if svcs == nil {
			return nil
		}
		return svcs.Role
	}
}

// systemRoles runs every role call of the wrapped adapter as system role
// work. It is handed only to first-boot, the tenant role seeder and the
// tenant provisioner, which write a tenant's built-in roles.
type systemRoles struct {
	*qrdbadapter.RoleAdapter
}

var (
	_ qrdbsdk.RoleNameResolver     = systemRoles{}
	_ qrdbsdk.FirstBootRoleCreator = systemRoles{}
	_ iam.TenantRoleSeeder         = systemRoles{}
)

// wrapSystemRoles wraps the role adapter of store as system role work.
func wrapSystemRoles(store *iam.IdentityStore) systemRoles {
	return systemRoles{RoleAdapter: qrdbadapter.WrapRole(store)}
}

// GetRoleByName implements qrdbsdk.RoleNameResolver.
func (r systemRoles) GetRoleByName(ctx context.Context, tenantID, name string) (*qrdbsdk.Role, error) {
	return r.RoleAdapter.GetRoleByName(systemRoleWorkIn(ctx, tenantID), tenantID, name)
}

// CreateRole implements qrdbsdk.FirstBootRoleCreator.
func (r systemRoles) CreateRole(ctx context.Context, req *qrdbsdk.CreateRoleRequest) (*qrdbsdk.Role, error) {
	if req == nil {
		return r.RoleAdapter.CreateRole(withSystemRoleWork(ctx), req)
	}
	return r.RoleAdapter.CreateRole(systemRoleWorkIn(ctx, req.TenantID), req)
}

// SeedBuiltInRoles implements iam.TenantRoleSeeder.
func (r systemRoles) SeedBuiltInRoles(ctx context.Context, tenantID string) error {
	return r.RoleAdapter.SeedBuiltInRoles(systemRoleWorkIn(ctx, tenantID), tenantID)
}

// DeleteBuiltInRoles implements iam.TenantRoleSeeder.
func (r systemRoles) DeleteBuiltInRoles(ctx context.Context, tenantID string) error {
	return r.RoleAdapter.DeleteBuiltInRoles(systemRoleWorkIn(ctx, tenantID), tenantID)
}

// systemRoleService returns the in-process role service when the node has
// one and ctx carries no principal, or nil.
//
// The platform role store is quicbaas's own store: a call reaching it with no
// principal is either system role work (see systemRoleWorkIn) or a role write
// quicbaas's IAM layer has already authorized for its caller. Neither can run
// as the service principal: it lives in the system tenant and go-qrdb refuses
// it any role in another tenant, and the grant guard refuses it any role
// carrying a permission beyond the role verbs it holds. Both therefore run on
// the in-process role service, in the tenant the context binds (an unbound
// context is the system tenant), which refuses work in any other tenant. A
// context carrying a principal keeps it and is checked as that principal.
func (c *serviceRoleClient) systemRoleService(ctx context.Context) role.RoleServicer {
	if c.system == nil || auth.IdentityFromContext(ctx) != nil {
		return nil
	}
	return c.system()
}

// systemRoleReader returns the in-process role service for a role read and
// the context to read with, or ctx and nil when the node has no such service.
//
// A role read made for a signed-in caller carries that caller's principal.
// Run as the service principal it would be refused in every tenant but the
// system tenant, where that principal lives. It therefore runs as system role
// work, with no principal. The tenant is neither bound nor changed here:
// go-qrdb's role store answers a bound tenant only with that tenant's roles.
func (c *serviceRoleClient) systemRoleReader(ctx context.Context) (context.Context, role.RoleServicer) {
	if c.system == nil {
		return ctx, nil
	}
	svc := c.system()
	if svc == nil {
		return ctx, nil
	}
	return withSystemRoleWork(ctx), svc
}

// roleFromService converts a role of the in-process role service to the
// transport form the role client returns, as go-qrdb's embedded transport
// does.
func roleFromService(rl *role.Role) *transport.Role {
	if rl == nil {
		return nil
	}
	return &transport.Role{
		ID:                 rl.ID,
		Name:               rl.Name,
		TenantID:           rl.TenantID,
		Permissions:        permissionStrings(rl.Permissions),
		System:             rl.System,
		CreatedAt:          rl.CreatedAt.Format(time.RFC3339),
		UpdatedAt:          rl.UpdatedAt.Format(time.RFC3339),
		RetiredPermissions: permissionStrings(rl.RetiredPermissions),
	}
}

func permissionStrings(perms []qrdbperm.Permission) []string {
	if perms == nil {
		return nil
	}
	out := make([]string, len(perms))
	for i, p := range perms {
		out[i] = p.String()
	}
	return out
}

func servicePermissions(ss []string) []qrdbperm.Permission {
	if ss == nil {
		return nil
	}
	out := make([]qrdbperm.Permission, len(ss))
	for i, s := range ss {
		out[i] = qrdbperm.Permission(s)
	}
	return out
}
