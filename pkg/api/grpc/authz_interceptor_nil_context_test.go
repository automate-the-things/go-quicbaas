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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// nilContextAuthorizer accepts every token and returns no authorized
// context on both the Authorize and the Validate seams: a validator bug the
// interceptor must refuse rather than bind.
type nilContextAuthorizer struct{}

func (nilContextAuthorizer) Authorize(context.Context, string, string, string, string, string) (*platformtoken.AuthorizedContext, error) {
	return nil, nil
}

func (nilContextAuthorizer) Validate(context.Context, string, string, string, string) (*platformtoken.AuthorizedContext, error) {
	return nil, nil
}

type nilContextServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *nilContextServerStream) Context() context.Context { return s.ctx }

// callNoPanic runs fn and turns a panic into an error, so a missing guard
// fails the test instead of crashing the binary.
func callNoPanic(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return fn()
}

func TestAuthorizationInterceptors_NilAuthorizedContextIsRefused(t *testing.T) {
	methods := []string{
		"/qrdb.v1.QRDBService/BackupCreate",           // system-tenant-only backup verb
		"/quicbaas.v1.QuicBaaS/Put",                   // normal mapped method
		"/qrdb.v1.QRDBService/BarrierShareClaimBegin", // identity-gated (Validate path)
	}
	for _, method := range methods {
		t.Run("unary"+method, func(t *testing.T) {
			reached := false
			interceptor := UnaryAuthorizationInterceptor(nilContextAuthorizer{})
			err := callNoPanic(func() error {
				_, err := interceptor(ctxWithBearer("tok"), struct{}{}, &grpc.UnaryServerInfo{FullMethod: method},
					func(context.Context, interface{}) (interface{}, error) {
						reached = true
						return nil, nil
					})
				return err
			})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), err.Error())
			assert.False(t, reached, "handler must not run")
		})
		t.Run("stream"+method, func(t *testing.T) {
			reached := false
			interceptor := StreamAuthorizationInterceptor(nilContextAuthorizer{})
			err := callNoPanic(func() error {
				return interceptor(nil, &nilContextServerStream{ctx: ctxWithBearer("tok")}, &grpc.StreamServerInfo{FullMethod: method},
					func(interface{}, grpc.ServerStream) error {
						reached = true
						return nil
					})
			})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), err.Error())
			assert.False(t, reached, "handler must not run")
		})
	}
}
