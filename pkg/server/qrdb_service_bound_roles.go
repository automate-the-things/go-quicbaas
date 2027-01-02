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
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// issuerRoleClient is the platform role client the IAM role store runs on.
//
// go-qrdb authorizes every call through the embedded client and refuses one
// that carries no identity. A request's role call carries its caller and runs
// as that caller, writes always: go-qrdb's grantor rule (a role's creator must
// hold every permission it grants) is decided against the caller. A role READ
// with no caller bound is the server reading role definitions for itself, as
// token issuance does when it names the roles a token states (no
// authenticated request is behind a login); it runs as the server's service
// principal, whose grant holds only the role reads.
//
// go-qrdb confines that principal, a system-tenant identity, to its own
// tenant, so a role read by id with no caller for another tenant (the role
// names of a tenant user's login session) is made on the node's own Role
// service instead, when the context names the tenant and nodeRoles serves
// one, and only a role of that tenant is answered.
type issuerRoleClient struct {
	transport.RoleClient
	bind      qrdbCallContext
	nodeRoles func() qrdbsdk.RoleServicer
}

// newIssuerRoleClient wraps roles so a read with no caller runs on bind's
// context, and a read by id with no caller in a tenant the context names on
// nodeRoles' service when it serves one. A nil bind leaves every call on the
// caller's context.
func newIssuerRoleClient(roles transport.RoleClient, bind qrdbCallContext, nodeRoles func() qrdbsdk.RoleServicer) transport.RoleClient {
	if bind == nil {
		return roles
	}
	return &issuerRoleClient{RoleClient: roles, bind: bind, nodeRoles: nodeRoles}
}

// readContext keeps a context that carries a caller and binds the service
// principal to one that carries none.
func (c *issuerRoleClient) readContext(ctx context.Context) (context.Context, error) {
	if qrdbsdk.IdentityFromContext(ctx) != nil {
		return ctx, nil
	}
	return c.bind(ctx)
}

// GetRole implements transport.RoleClient.
func (c *issuerRoleClient) GetRole(ctx context.Context, id string) (*transport.Role, error) {
	if roles, tenantID := c.nodeTenantRoles(ctx); roles != nil {
		return nodeTenantRole(ctx, roles, tenantID, id)
	}
	ctx, err := c.readContext(ctx)
	if err != nil {
		return nil, err
	}
	return c.RoleClient.GetRole(ctx, id)
}

// nodeTenantRoles returns the node's own Role service and the tenant a read
// with no caller is confined to, or nil when the read carries a caller, the
// context names no tenant, or the node serves no Role service.
func (c *issuerRoleClient) nodeTenantRoles(ctx context.Context) (qrdbsdk.RoleServicer, string) {
	if c.nodeRoles == nil || qrdbsdk.IdentityFromContext(ctx) != nil {
		return nil, ""
	}
	tenantID, named := qrdbsdk.TenantFromContext(ctx)
	if !named || tenantID == "" {
		return nil, ""
	}
	return c.nodeRoles(), tenantID
}

// nodeTenantRole reads id on roles and answers it only when the role belongs
// to tenantID; a role of another tenant is not found.
func nodeTenantRole(ctx context.Context, roles qrdbsdk.RoleServicer, tenantID, id string) (*transport.Role, error) {
	rl, err := roles.GetRole(ctx, id)
	if err != nil {
		return nil, err
	}
	if rl == nil || rl.TenantID != tenantID {
		return nil, &qrdbsdk.RoleNotFoundError{ID: id}
	}
	perms := make([]string, len(rl.Permissions))
	for i, p := range rl.Permissions {
		perms[i] = p.String()
	}
	retired := make([]string, 0, len(rl.RetiredPermissions))
	for _, p := range rl.RetiredPermissions {
		retired = append(retired, p.String())
	}
	return &transport.Role{
		ID:                 rl.ID,
		Name:               rl.Name,
		TenantID:           rl.TenantID,
		Permissions:        perms,
		System:             rl.System,
		CreatedAt:          rl.CreatedAt.Format(time.RFC3339),
		UpdatedAt:          rl.UpdatedAt.Format(time.RFC3339),
		RetiredPermissions: retired,
	}, nil
}

// GetRoleByName implements transport.RoleClient.
func (c *issuerRoleClient) GetRoleByName(ctx context.Context, req *transport.GetRoleByNameRequest) (*transport.Role, error) {
	ctx, err := c.readContext(ctx)
	if err != nil {
		return nil, err
	}
	return c.RoleClient.GetRoleByName(ctx, req)
}

// ListRoles implements transport.RoleClient.
func (c *issuerRoleClient) ListRoles(ctx context.Context, req *transport.ListRolesRequest) (*transport.ListRolesResponse, error) {
	ctx, err := c.readContext(ctx)
	if err != nil {
		return nil, err
	}
	return c.RoleClient.ListRoles(ctx, req)
}

// issuerRBACClient is the RBAC client token issuance and the application
// grantor gate resolve a subject's effective permissions through. The subject
// is the call's argument, not its caller: the server resolves it for its own
// decision (what a token states, what a registrar holds), so the resolve runs
// as the server's service principal, granted permissions:resolve.
//
// go-qrdb confines that principal, a system-tenant identity, to its own
// tenant, so the permissions of a subject in a named tenant are resolved on
// the node's own Role service in the subject's tenant, when nodeRoles serves
// one, as go-qrdb's embedded client resolves them once it has authorized
// the call.
type issuerRBACClient struct {
	transport.RBACClient
	bind      qrdbCallContext
	nodeRoles func() qrdbsdk.RoleServicer
}

// ListPermissions implements transport.RBACClient.
func (c *issuerRBACClient) ListPermissions(ctx context.Context, identity *transport.Identity) ([]transport.PermissionInfo, error) {
	if identity != nil && identity.TenantID != "" && c.nodeRoles != nil {
		if roles := c.nodeRoles(); roles != nil {
			return nodeEffectivePermissions(qrdbsdk.ContextWithTenant(ctx, identity.TenantID), roles, identity.Roles)
		}
	}
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return nil, err
	}
	return c.RBACClient.ListPermissions(ctx, identity)
}

// nodeEffectivePermissions resolves roleIDs on roles in the context tenant
// and projects each permission into the SDK shape.
func nodeEffectivePermissions(ctx context.Context, roles qrdbsdk.RoleServicer, roleIDs []string) ([]transport.PermissionInfo, error) {
	names, err := qrdbsdk.EffectivePermissions(ctx, roles, roleIDs)
	if err != nil {
		return nil, err
	}
	out := make([]transport.PermissionInfo, len(names))
	for i, p := range names {
		info, err := transport.PermissionInfoFromDomain(p)
		if err != nil {
			return nil, err
		}
		out[i] = info
	}
	return out, nil
}
