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
type issuerRoleClient struct {
	transport.RoleClient
	bind qrdbCallContext
}

// newIssuerRoleClient wraps roles so a read with no caller runs on bind's
// context. A nil bind leaves every call on the caller's context.
func newIssuerRoleClient(roles transport.RoleClient, bind qrdbCallContext) transport.RoleClient {
	if bind == nil {
		return roles
	}
	return &issuerRoleClient{RoleClient: roles, bind: bind}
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
	ctx, err := c.readContext(ctx)
	if err != nil {
		return nil, err
	}
	return c.RoleClient.GetRole(ctx, id)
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
type issuerRBACClient struct {
	transport.RBACClient
	bind qrdbCallContext
}

// ListPermissions implements transport.RBACClient.
func (c *issuerRBACClient) ListPermissions(ctx context.Context, identity *transport.Identity) ([]transport.PermissionInfo, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return nil, err
	}
	return c.RBACClient.ListPermissions(ctx, identity)
}
