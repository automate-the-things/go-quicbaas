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
	"slices"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// tokenPermissionResolver gives the OIDC token service the permissions of the
// user a token is issued to. It differs from serverPermissionResolver only in
// ListPermissions: see tokenRBACClient.
type tokenPermissionResolver struct {
	server *Server
}

// RBACClient returns the node's RBAC client for token issuance, or nil when
// the node client is not yet available.
func (r *tokenPermissionResolver) RBACClient() qrdbtransport.RBACClient {
	inner := (&serverPermissionResolver{server: r.server}).RBACClient()
	if inner == nil {
		return nil
	}
	return &tokenRBACClient{RBACClient: inner}
}

// tokenRBACClient resolves the permissions of a token's subject as that
// subject. A login request carries no identity, and go-qrdb does not let the
// service principal of the system tenant read permissions in another tenant.
// The subject reads its own permissions instead, in its own tenant and from
// the roles its user record holds. The service principal gains nothing.
type tokenRBACClient struct {
	qrdbtransport.RBACClient
}

// ListPermissions returns the permissions identity's roles grant in its own
// tenant. A call that already carries an identity keeps it, with that
// identity's own authority, and so does a system tenant token, which the
// service principal may resolve. A login ceremony the node runs calls back
// with the service principal the node bound because the login had no caller:
// that is no caller's identity, so the subject is resolved as itself.
func (c *tokenRBACClient) ListPermissions(ctx context.Context, identity *qrdbtransport.Identity) ([]qrdbtransport.PermissionInfo, error) {
	if identity == nil || identity.Subject == "" || identity.TenantID == "" {
		return nil, &qrdbtransport.InvalidIdentityError{Reason: "a token subject needs a subject and a tenant"}
	}
	ctx = withoutAnonymousPrincipal(ctx)
	if qrdbsdk.IdentityFromContext(ctx) != nil || qrdbsdk.IsSystemTenant(identity.TenantID) {
		return c.RBACClient.ListPermissions(ctx, identity)
	}
	if bound, ok := qrdbsdk.TenantFromContext(ctx); ok && bound != identity.TenantID {
		return nil, &qrdbtransport.InvalidIdentityError{Reason: "the token subject is not in the tenant of the call"}
	}
	self := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(ctx, identity.TenantID), &qrdbsdk.Identity{
		Subject:  identity.Subject,
		TenantID: identity.TenantID,
		Roles:    slices.Clone(identity.Roles),
	})
	return c.ListOwnPermissions(self)
}
