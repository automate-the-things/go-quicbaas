package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// namedTenantCase is one caller naming (or not naming) a tenant.
type namedTenantCase struct {
	name    string
	caller  string
	named   string
	refused bool
}

func namedTenantCases() []namedTenantCase {
	return []namedTenantCase{
		{name: "own tenant", caller: "tenant-a", named: "tenant-a"},
		{name: "no tenant named", caller: "tenant-a", named: ""},
		{name: "system names itself", caller: tenantctx.SystemTenantID, named: tenantctx.SystemTenantID},
		{name: "tenant names another", caller: "tenant-b", named: "tenant-a", refused: true},
		{name: "tenant names system", caller: "tenant-a", named: tenantctx.SystemTenantID, refused: true},
		{name: "system names a tenant", caller: tenantctx.SystemTenantID, named: "tenant-a", refused: true},
	}
}

// incoming binds the caller's tenant and the named tenant metadata.
func (c namedTenantCase) incoming() context.Context {
	ctx := tenantctx.WithTenant(context.Background(), c.caller)
	if c.named != "" {
		ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-tenant-id", c.named))
	}
	return ctx
}

// TestServerKV_NamedTenant checks Put and Get run in the caller's tenant when
// it names itself or nothing, and refuse any other tenant with
// PermissionDenied before the service is reached.
func TestServerKV_NamedTenant(t *testing.T) {
	for _, tc := range namedTenantCases() {
		t.Run(tc.name, func(t *testing.T) {
			h := newMockTestHelper(t)
			var reached []string
			h.mock.PutFunc = func(ctx context.Context, req *service.PutRequest) (*service.PutResponse, error) {
				tenantID, _ := tenantctx.Lookup(ctx)
				reached = append(reached, tenantID)
				return &service.PutResponse{ID: req.ID, Version: 1}, nil
			}
			h.mock.GetFunc = func(ctx context.Context, req *service.GetRequest) (*service.GetResponse, error) {
				tenantID, _ := tenantctx.Lookup(ctx)
				reached = append(reached, tenantID)
				return &service.GetResponse{ID: req.ID, Found: true, Data: []byte(`{}`)}, nil
			}

			_, putErr := h.server.Put(tc.incoming(), &pb.PutRequest{EntityType: "user", Id: 1, Data: []byte(`{}`)})
			_, getErr := h.server.Get(tc.incoming(), &pb.GetRequest{EntityType: "user", Id: 1})

			if tc.refused {
				assert.Equal(t, codes.PermissionDenied, status.Code(putErr))
				assert.Equal(t, codes.PermissionDenied, status.Code(getErr))
				assert.Empty(t, reached, "the service is not reached")
				return
			}
			require.NoError(t, putErr)
			require.NoError(t, getErr)
			assert.Equal(t, []string{tc.caller, tc.caller}, reached)
		})
	}
}

// namedTenantSecrets records the tenant each reached call runs in.
type namedTenantSecrets struct {
	service.SecretsService
	reached []string
}

func (s *namedTenantSecrets) StoreSecret(ctx context.Context, _ *service.StoreSecretRequest) (*service.StoreSecretResponse, error) {
	tenantID, _ := tenantctx.Lookup(ctx)
	s.reached = append(s.reached, tenantID)
	return &service.StoreSecretResponse{SecretID: "s1", Version: 1, Timestamp: time.Now()}, nil
}

func (s *namedTenantSecrets) GetSecret(ctx context.Context, _ *service.GetSecretRequest) (*service.GetSecretResponse, error) {
	tenantID, _ := tenantctx.Lookup(ctx)
	s.reached = append(s.reached, tenantID)
	return &service.GetSecretResponse{SecretID: "s1", Version: 1, CreatedAt: time.Now(), Timestamp: time.Now()}, nil
}

// TestSecretsServer_NamedTenant checks StoreSecret and GetSecret run in the
// caller's tenant when it names itself or nothing, and refuse any other
// tenant with PermissionDenied before the service is reached.
func TestSecretsServer_NamedTenant(t *testing.T) {
	for _, tc := range namedTenantCases() {
		t.Run(tc.name, func(t *testing.T) {
			svc := &namedTenantSecrets{}
			srv := NewSecretsServer(svc, newMockTestHelper(t).logger)

			_, storeErr := srv.StoreSecret(tc.incoming(), &pb.StoreSecretRequest{Name: "s1", Data: []byte("v")})
			_, getErr := srv.GetSecret(tc.incoming(), &pb.GetSecretRequest{SecretId: "s1"})

			if tc.refused {
				assert.Equal(t, codes.PermissionDenied, status.Code(storeErr))
				assert.Equal(t, codes.PermissionDenied, status.Code(getErr))
				assert.Empty(t, svc.reached, "the service is not reached")
				return
			}
			require.NoError(t, storeErr)
			require.NoError(t, getErr)
			assert.Equal(t, []string{tc.caller, tc.caller}, svc.reached)
		})
	}
}

// TestNamedTenantGuard_EveryOperation checks the server's interceptors refuse
// a call on any operation, not only the KV and secrets four, whose
// x-tenant-id names another tenant than the caller's, before the handler is
// reached. The system tenant names another tenant only on the IAM
// administration service, whose routes it administers every tenant through.
func TestNamedTenantGuard_EveryOperation(t *testing.T) {
	methods := []string{
		"/quicbaas.v1.QuicBaaS/Delete",
		"/quicbaas.v1.QuicBaaS/Query",
		"/quicbaas.kms.v1.SecretsManagement/DeleteSecret",
		"/quicbaas.vector.v1.VectorDB/Search",
		"/qrdb.v1.QRDBService/Put",
	}
	for _, method := range methods {
		for _, tc := range namedTenantCases() {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				assertNamedTenantGuard(t, method, tc.incoming(), tc.refused)
			})
		}
	}

	const iamMethod = "/quicbaas.iam.v1.IAMService/GetTenant"
	t.Run("system administers a named tenant on IAM", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID),
			metadata.Pairs("x-tenant-id", "tenant-a"))
		assertNamedTenantGuard(t, iamMethod, ctx, false)
	})
	t.Run("tenant names another on IAM", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(tenantctx.WithTenant(context.Background(), "tenant-b"),
			metadata.Pairs("x-tenant-id", "tenant-a"))
		assertNamedTenantGuard(t, iamMethod, ctx, true)
	})
	t.Run("a second x-tenant-id value names another tenant", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(tenantctx.WithTenant(context.Background(), "tenant-a"),
			metadata.Pairs("x-tenant-id", "tenant-a", "x-tenant-id", "tenant-b"))
		assertNamedTenantGuard(t, "/quicbaas.v1.QuicBaaS/Delete", ctx, true)
	})
}

// assertNamedTenantGuard runs one call through the unary and the stream
// interceptor and checks it is refused with PermissionDenied before the
// handler, or reaches the handler.
func assertNamedTenantGuard(t *testing.T, method string, ctx context.Context, refused bool) {
	t.Helper()
	reached := 0
	_, unaryErr := UnaryQRDBDataTenantInterceptor()(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method},
		func(context.Context, interface{}) (interface{}, error) { reached++; return nil, nil })
	streamErr := StreamQRDBDataTenantInterceptor()(nil, &fakeServerStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: method},
		func(interface{}, grpc.ServerStream) error { reached++; return nil })
	if refused {
		assert.Equal(t, codes.PermissionDenied, status.Code(unaryErr))
		assert.Equal(t, codes.PermissionDenied, status.Code(streamErr))
		assert.Zero(t, reached, "the handler is not reached")
		return
	}
	require.NoError(t, unaryErr)
	require.NoError(t, streamErr)
	assert.Equal(t, 2, reached)
}
