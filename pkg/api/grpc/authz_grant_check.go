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

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// GrantUndecidableError is returned when a handler needs a further permission
// decided for its caller but the request carries no way to decide it (the
// authorization interceptor did not run). The call is refused.
type GrantUndecidableError struct {
	Permission string
}

func (e *GrantUndecidableError) Error() string {
	return "cannot decide permission " + e.Permission + " for this request"
}

// grantChecker decides whether the caller of the current request holds
// resource:action, returning a gRPC status error when it does not.
type grantChecker func(ctx context.Context, resource, action string) error

type grantCheckerKey struct{}

// contextWithGrantChecker binds to ctx a grantChecker that decides further
// permissions with the same token and authorizer as the method grant. It is
// for handlers whose further grant depends on stored state the request
// fields alone do not show (grpcRequestPermissions covers the rest). The
// same checker is bound as the iam.CallerGrantDecider, so a manager
// operation that decides such a grant itself decides it for this caller.
func contextWithGrantChecker(ctx context.Context, authorizer GRPCValidatorAuthorizer) context.Context {
	token := bearerFromContext(ctx)
	check := grantChecker(func(ctx context.Context, resource, action string) error {
		if authorizer == nil || token == "" {
			return status.Error(codes.PermissionDenied, (&GrantUndecidableError{Permission: resource + ":" + action}).Error())
		}
		if _, err := authorizer.Authorize(ctx, token, resource+":"+action, "", "", ""); err != nil {
			return validatorGRPCStatus(err)
		}
		return nil
	})
	ctx = iam.WithCallerGrantDecider(ctx, iam.CallerGrantDecider(check))
	return context.WithValue(ctx, grantCheckerKey{}, check)
}

// requireCallerGrant decides resource:action for the caller of the current
// request with the checker the authorization interceptor bound. It fails
// closed: with no checker bound the call is refused.
func requireCallerGrant(ctx context.Context, resource, action string) error {
	check, ok := ctx.Value(grantCheckerKey{}).(grantChecker)
	if !ok || check == nil {
		return status.Error(codes.PermissionDenied, (&GrantUndecidableError{Permission: resource + ":" + action}).Error())
	}
	return check(ctx, resource, action)
}

// admitEveryGrant is the grant checker of a server that enforces no
// authorization: every RPC there is admitted without a permission check, so
// the further grants a handler or manager operation decides are admitted too.
func admitEveryGrant(context.Context, string, string) error { return nil }

// contextWithAuthorizationDisabled binds admitEveryGrant as the request's
// grant checker and iam.CallerGrantDecider.
func contextWithAuthorizationDisabled(ctx context.Context) context.Context {
	check := grantChecker(admitEveryGrant)
	ctx = iam.WithCallerGrantDecider(ctx, iam.CallerGrantDecider(check))
	return context.WithValue(ctx, grantCheckerKey{}, check)
}

// UnaryAuthorizationDisabledInterceptor is installed in place of
// UnaryAuthorizationInterceptor on a server configured to enforce no
// authorization (Security.RequireAuthz false). It states that server's
// policy for the grants a handler decides from stored state: they are
// admitted, as the RPC itself is. A server that enforces authorization
// never installs it, and a request that reaches a handler with neither
// interceptor bound is still refused those grants.
func UnaryAuthorizationDisabledInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		return handler(contextWithAuthorizationDisabled(ctx), req)
	}
}
