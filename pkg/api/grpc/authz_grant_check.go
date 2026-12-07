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
<<<<<<< HEAD
	ctx = iam.WithCallerGrantDecider(ctx, iam.CallerGrantDecider(check))
	return context.WithValue(ctx, grantCheckerKey{}, check)
}

// ContextWithCallerGrantDecider binds decide as the caller-grant decision for
// a request served outside the legacy authorization interceptor: the
// handlers' requireCallerGrant and the IAM manager's RequireCallerGrant both
// consult it. A nil decide binds nothing, so both refuse.
=======
	return ContextWithCallerGrantDecider(ctx, iam.CallerGrantDecider(check))
}

// ContextWithCallerGrantDecider binds decide to ctx as the decider of the
// further permissions a request's own fields demand: both for this package's
// handlers (requireCallerGrant) and for iam (iam.RequireCallerGrant). A nil
// decide binds nothing, so every grant-gated request is refused.
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
func ContextWithCallerGrantDecider(ctx context.Context, decide iam.CallerGrantDecider) context.Context {
	if decide == nil {
		return ctx
	}
	ctx = iam.WithCallerGrantDecider(ctx, decide)
	return context.WithValue(ctx, grantCheckerKey{}, grantChecker(decide))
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
<<<<<<< HEAD

// requireCallerGrants decides each of perms in order with requireCallerGrant
// and returns the first refusal.
func requireCallerGrants(ctx context.Context, perms []methodPermission) error {
	for _, p := range perms {
		if err := requireCallerGrant(ctx, p.resource, p.action); err != nil {
			return err
		}
	}
	return nil
}
=======
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
