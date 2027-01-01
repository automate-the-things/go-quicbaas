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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

func TestQRDBDataTenantGuard_SetMatchesMapping(t *testing.T) {
	want := make(map[string]bool, len(qrdbDataSurfaceMethods))
	for name := range qrdbDataSurfaceMethods {
		want["/qrdb.v1.QRDBService/"+name] = true
	}
	assert.Equal(t, want, qrdbRegistryDataMethods)
	for method := range qrdbRegistryDataMethods {
		_, _, mapped := grpcResourceAndAction(method)
		assert.True(t, mapped, method)
	}
}

// TestQRDBDataTenantGuard_TenantDEKMethods pins that the six tenant DEK
// keyring RPCs are refused before dispatch without a bound tenant (go-qrdb
// would act on the system keyring), and pass with a tenant or an explicit
// system binding.
func TestQRDBDataTenantGuard_TenantDEKMethods(t *testing.T) {
	methods := []string{"TenantDEKStatus", "TenantDEKRotate", "TenantDEKRetire", "TenantDEKEncrypt", "TenantDEKDecrypt", "TenantDEKRewrap"}
	require.Len(t, qrdbTenantDEKMethods, len(methods))
	call := func(ctx context.Context, method string) (bool, error) {
		ran := false
		_, err := UnaryQRDBDataTenantInterceptor()(ctx, nil,
			&grpc.UnaryServerInfo{FullMethod: method},
			func(context.Context, interface{}) (interface{}, error) { ran = true; return nil, nil })
		return ran, err
	}
	for _, name := range methods {
		method := "/qrdb.v1.QRDBService/" + name
		t.Run(name, func(t *testing.T) {
			assert.True(t, qrdbTenantDEKMethods[method], method)
			_, _, mapped := grpcResourceAndAction(method)
			assert.True(t, mapped, method)

			ran, err := call(context.Background(), method)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, ran, "the DEK handler must not run without a bound tenant")

			ran, err = call(tenantctx.WithTenant(context.Background(), "acme"), method)
			require.NoError(t, err)
			assert.True(t, ran)
		})
		t.Run(name+"/explicit system binding", func(t *testing.T) {
			ran, err := call(tenantctx.WithSystem(context.Background()), method)
			require.NoError(t, err)
			assert.True(t, ran)
		})
	}
}

// TestQRDBDataTenantGuard_VectorMethods pins that the 20 vector RPCs the Unix
// socket serves through the scoped registry are refused before dispatch
// without a bound tenant (go-qrdb would act on the system tenant's
// namespaces), and pass with a tenant or an explicit system binding. The set
// is every qrdb.v1 vector method the permission mapping admits.
func TestQRDBDataTenantGuard_VectorMethods(t *testing.T) {
	want := map[string]bool{}
	for method := range grpcMethodPermissions {
		if strings.HasPrefix(method, "/qrdb.v1.QRDBService/Vector") {
			want[method] = true
		}
	}
	require.Len(t, want, 20)
	assert.Equal(t, want, qrdbVectorDataMethods)

	call := func(ctx context.Context, method string) (bool, error) {
		ran := false
		_, err := UnaryQRDBDataTenantInterceptor()(ctx, nil,
			&grpc.UnaryServerInfo{FullMethod: method},
			func(context.Context, interface{}) (interface{}, error) { ran = true; return nil, nil })
		return ran, err
	}
	for method := range want {
		t.Run(method, func(t *testing.T) {
			resource, _, mapped := grpcResourceAndAction(method)
			require.True(t, mapped, method)
			assert.Equal(t, "vector", resource)

			ran, err := call(context.Background(), method)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, ran, "the vector handler must not run without a bound tenant")

			ran, err = call(tenantctx.WithTenant(context.Background(), "acme"), method)
			require.NoError(t, err)
			assert.True(t, ran)

			ran, err = call(tenantctx.WithSystem(context.Background()), method)
			require.NoError(t, err)
			assert.True(t, ran, "an explicit system binding passes")
		})
	}

	ran := false
	err := StreamQRDBDataTenantInterceptor()(nil, &fakeServerStream{ctx: context.Background()},
		&grpc.StreamServerInfo{FullMethod: "/qrdb.v1.QRDBService/VectorBatchUpsert"},
		func(interface{}, grpc.ServerStream) error { ran = true; return nil })
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, ran)
}

// qrdbDataGuardFullChain runs the authorization interceptor with a token
// carrying authzCtx, then the tenant guard, for the qrdb Put method.
func qrdbDataGuardFullChain(t *testing.T, authzCtx *platformtoken.AuthorizedContext) (bool, string, error) {
	t.Helper()
	authz := UnaryAuthorizationInterceptor(&fakeValidatorAuthorizer{token: "good", grantedPerm: "kv:put", authzCtx: authzCtx}, WithRBACAuthorizer(allowRBAC{}))
	guard := UnaryQRDBDataTenantInterceptor()
	const method = "/qrdb.v1.QRDBService/Put"
	info := &grpc.UnaryServerInfo{FullMethod: method}
	ran := false
	var tenant string
	_, err := authz(ctxWithBearer("good"), nil, info, func(ctx context.Context, req interface{}) (interface{}, error) {
		return guard(ctx, req, info, func(ctx context.Context, _ interface{}) (interface{}, error) {
			ran = true
			tid, terr := tenantctx.FromContext(ctx, method)
			if terr == nil {
				tenant = tid
			}
			return nil, nil
		})
	})
	return ran, tenant, err
}

func TestQRDBDataTenantGuard_FullChain_TokenWithoutTenantDenied(t *testing.T) {
	ran, _, err := qrdbDataGuardFullChain(t, &platformtoken.AuthorizedContext{Subject: "u1"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, ran, "the data handler must not run without a bound tenant")
}

func TestQRDBDataTenantGuard_FullChain_TenantTokenAdmitted(t *testing.T) {
	ran, tenant, err := qrdbDataGuardFullChain(t, &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1652"})
	require.NoError(t, err)
	assert.True(t, ran)
	assert.Equal(t, "t1652", tenant)
}

func TestQRDBDataTenantGuard_NonDataMethodPassesThrough(t *testing.T) {
	ran := false
	_, err := UnaryQRDBDataTenantInterceptor()(context.Background(), nil,
		&grpc.UnaryServerInfo{FullMethod: "/qrdb.v1.QRDBService/Status"},
		func(context.Context, interface{}) (interface{}, error) { ran = true; return nil, nil })
	require.NoError(t, err)
	assert.True(t, ran)
}

func TestStreamQRDBDataTenantGuard_DeniesUnbound(t *testing.T) {
	ran := false
	err := StreamQRDBDataTenantInterceptor()(nil, &fakeServerStream{ctx: context.Background()},
		&grpc.StreamServerInfo{FullMethod: "/qrdb.v1.QRDBService/BatchImport", IsClientStream: true},
		func(interface{}, grpc.ServerStream) error { ran = true; return nil })
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, ran)
}
