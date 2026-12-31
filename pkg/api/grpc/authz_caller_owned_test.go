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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// callerOwnedMethodNames is every method that acts on the caller's own
// sessions, written out so that a method joining or leaving the class shows.
var callerOwnedMethodNames = []string{
	"/quicbaas.iam.v1.SessionService/ListSessions",
	"/quicbaas.iam.v1.SessionService/GetSession",
	"/quicbaas.iam.v1.SessionService/RevokeSession",
	"/quicbaas.iam.v1.SessionService/RevokeAllSessions",
	"/quicbaas.iam.v1.SessionService/RevokeOtherSessions",
	"/quicbaas.v1.QuicBaaS/Logout",
}

type callerOwnedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *callerOwnedStream) Context() context.Context { return s.ctx }

// callCallerOwned runs method through the unary and the stream interceptor
// and answers, for each, the error and whether the handler ran as u1.
func callCallerOwned(t *testing.T, ctx context.Context, authorizer GRPCValidatorAuthorizer, method string) map[string]error {
	t.Helper()
	ran := 0
	check := func(ctx context.Context) {
		ran++
		subject, ok := auth.SubjectFromContext(ctx)
		require.True(t, ok, "%s: the handler needs the caller", method)
		assert.True(t, subject.Authenticated)
		assert.Equal(t, "u1", subject.ID)
		assert.Equal(t, "t1", subject.TenantID)
	}
	_, unaryErr := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(ctx, nil,
		&grpc.UnaryServerInfo{FullMethod: method},
		func(ctx context.Context, _ interface{}) (interface{}, error) { check(ctx); return nil, nil })
	streamErr := StreamAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(nil,
		&callerOwnedStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: method},
		func(_ interface{}, ss grpc.ServerStream) error { check(ss.Context()); return nil })
	want := 0
	for _, err := range []error{unaryErr, streamErr} {
		if err == nil {
			want++
		}
	}
	assert.Equal(t, want, ran, "%s: the handler runs only when the call is admitted", method)
	return map[string]error{"unary": unaryErr, "stream": streamErr}
}

// TestCallerOwnedMethods_AdmitWithoutAPermission: any validated caller
// reaches the handler, whatever permissions its token carries, and no
// permission is asked. The handler refuses another account.
func TestCallerOwnedMethods_AdmitWithoutAPermission(t *testing.T) {
	for _, method := range callerOwnedMethodNames {
		authorizer := &fakeAuthenticatingAuthorizer{fakeValidatorAuthorizer: fakeValidatorAuthorizer{
			token: "good", grantedPerm: "kv:get",
			authzCtx: &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
		}}
		for kind, err := range callCallerOwned(t, ctxWithBearer("good"), authorizer, method) {
			assert.NoError(t, err, "%s (%s)", method, kind)
		}
		assert.Equal(t, 2, authorizer.validateCalls, "%s: every call validates the token", method)
		assert.Empty(t, authorizer.lastPerm, "%s: no permission is asked", method)
	}
}

// TestCallerOwnedMethods_RefuseWithoutAValidToken: a missing token, a token
// the validator refuses, a validator that names no caller and an authorizer
// that cannot validate all keep the handler from running.
func TestCallerOwnedMethods_RefuseWithoutAValidToken(t *testing.T) {
	caller := &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"}
	for _, method := range callerOwnedMethodNames {
		for name, tc := range map[string]struct {
			ctx        context.Context
			authorizer GRPCValidatorAuthorizer
			code       codes.Code
		}{
			"no token": {context.Background(), &fakeAuthenticatingAuthorizer{
				fakeValidatorAuthorizer: fakeValidatorAuthorizer{token: "good", authzCtx: caller}}, codes.Unauthenticated},
			"ended token": {ctxWithBearer("ended"), &fakeAuthenticatingAuthorizer{
				fakeValidatorAuthorizer: fakeValidatorAuthorizer{token: "good", authzCtx: caller},
				validateErr:             &platformtoken.InvalidTokenError{Detail: "session ended"}}, codes.Unauthenticated},
			"no caller": {ctxWithBearer("good"), &fakeAuthenticatingAuthorizer{
				fakeValidatorAuthorizer: fakeValidatorAuthorizer{token: "good"}}, codes.PermissionDenied},
			"cannot validate": {ctxWithBearer("good"), &fakeValidatorAuthorizer{token: "good", authzCtx: caller}, codes.PermissionDenied},
		} {
			for kind, err := range callCallerOwned(t, tc.ctx, tc.authorizer, method) {
				assert.Equal(t, tc.code, status.Code(err), "%s, %s (%s): %v", method, name, kind, err)
			}
		}
	}
}

// TestGRPCMethodClasses_AreDisjoint pins the members of callerOwnedMethods and
// that no method stands in two classes.
func TestGRPCMethodClasses_AreDisjoint(t *testing.T) {
	members := make([]string, 0, len(callerOwnedMethods))
	for method := range callerOwnedMethods {
		members = append(members, method)
	}
	assert.ElementsMatch(t, callerOwnedMethodNames, members)

	classes := make(map[string][]string)
	for method := range publicGRPCMethods {
		classes[method] = append(classes[method], "public")
	}
	for method := range qrdbIdentityGatedMethods {
		classes[method] = append(classes[method], "identity-gated")
	}
	for method := range callerOwnedMethods {
		classes[method] = append(classes[method], "caller-owned")
	}
	for method := range grpcMethodPermissions {
		classes[method] = append(classes[method], "mapped")
	}
	for method, in := range classes {
		assert.Len(t, in, 1, "%s stands in %v", method, in)
	}
}
