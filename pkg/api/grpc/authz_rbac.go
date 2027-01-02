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

package grpc

import (
	"context"
	"errors"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// GRPCRBACAuthorizer is go-qrdb's decision point as the gRPC gate sees it:
// the embedded node's composed RBAC and ABAC authorizer, asked with go-qrdb's
// full qrdbsdk.Identity. The gate asks it after the platform-token Validator
// has authenticated the caller and granted the permission from the token's
// scp, so a request passes only when the token and go-qrdb both allow it.
// Interceptors built without one refuse every protected method as
// Unavailable.
type GRPCRBACAuthorizer interface {
	Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error
}

// WithRBACAuthorizer installs go-qrdb's authorizer on the gRPC authorization
// interceptors. The server always installs it under RequireAuthz.
func WithRBACAuthorizer(rbac GRPCRBACAuthorizer) AuthzInterceptorOption {
	return func(cfg *authzInterceptorConfig) {
		cfg.rbac = rbac
	}
}

// authorizedContextToQRDBIdentity projects the validated token onto go-qrdb's
// full qrdbsdk.Identity: the token's subject, tenant and roles verbatim and
// its verified scp as ScopePermissions, as the REST and platform-bearer paths
// build it, and nothing the caller supplies outside the token. Like REST's, the
// identity carries the token's verified uid mark, so the server's authorizer
// can load the user record's attributes for go-qrdb's ABAC policies, and the
// token's login claims, which those policies select on by claim name. A nil
// AuthorizedContext projects to an empty, unmarked identity, which go-qrdb
// denies.
func authorizedContextToQRDBIdentity(authzCtx *platformtoken.AuthorizedContext) *qrdbsdk.Identity {
	if authzCtx == nil {
		return &qrdbsdk.Identity{}
	}
	return auth.MarkTokenIdentity(&qrdbsdk.Identity{
		Subject:          authzCtx.Subject,
		TenantID:         authzCtx.TenantID,
		Roles:            authzCtx.Roles,
		ScopePermissions: authzCtx.Scopes,
	}, authzCtx.UserID, authzCtx.AuthAttributes)
}

// rbacGRPCStatus maps a go-qrdb authorizer error to a coarse gRPC status,
// fail-closed. go-qrdb's RBAC denial and its ABAC decorator's explicit deny
// are PermissionDenied; every other error (the node is not up, role
// resolution failed, the context was cancelled) means go-qrdb could not
// decide, and is Unavailable. There is no allow path.
func rbacGRPCStatus(err error) error {
	var rbacDenied *qrdbsdk.PermissionDeniedError
	if errors.As(err, &rbacDenied) {
		return status.Error(codes.PermissionDenied, "permission denied")
	}
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	if errors.As(err, &abacDenied) {
		return status.Error(codes.PermissionDenied, "permission denied")
	}
	return status.Error(codes.Unavailable, "authorization decision unavailable")
}

// rbacAuthorize asks go-qrdb's authorizer, when one is installed, whether the
// validated caller holds perm ("resource:action"). ctx must carry the
// caller's tenant (contextWithAuthorizedSubject binds it), because go-qrdb
// reads the tenant from the context. Without an installed authorizer a
// protected method fails closed as Unavailable: the token alone never grants
// it. Public and sealed-bypass methods never reach this check.
func rbacAuthorize(ctx context.Context, cfg authzInterceptorConfig, authzCtx *platformtoken.AuthorizedContext, perm string) error {
	if cfg.rbac == nil {
		return status.Error(codes.Unavailable, "authorization decision unavailable")
	}
	resource, action, ok := strings.Cut(perm, ":")
	if !ok {
		return status.Error(codes.PermissionDenied, "permission denied")
	}
	if err := cfg.rbac.Authorize(ctx, authorizedContextToQRDBIdentity(authzCtx), resource, action); err != nil {
		return rbacGRPCStatus(err)
	}
	return nil
}
