package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// namedTenantListStream is a List stream whose context carries the caller.
type namedTenantListStream struct {
	pb.QuicBaaS_ListServer
	ctx context.Context
}

func (s *namedTenantListStream) Context() context.Context     { return s.ctx }
func (s *namedTenantListStream) Send(*pb.ListResponse) error  { return nil }
func (s *namedTenantListStream) SetHeader(metadata.MD) error  { return nil }
func (s *namedTenantListStream) SendHeader(metadata.MD) error { return nil }
func (s *namedTenantListStream) SetTrailer(metadata.MD)       {}

// TestServerKV_NamedTenantDeleteAndList checks Delete and List run in the
// caller's tenant when it names itself or nothing, and refuse any other
// tenant with PermissionDenied before the service is reached, so a foreign
// target never deletes the caller's own record.
func TestServerKV_NamedTenantDeleteAndList(t *testing.T) {
	for _, tc := range namedTenantCases() {
		t.Run(tc.name, func(t *testing.T) {
			h := newMockTestHelper(t)
			var reached []string
			h.mock.DeleteFunc = func(ctx context.Context, _ *service.DeleteRequest) (*service.DeleteResponse, error) {
				tenantID, _ := tenantctx.Lookup(ctx)
				reached = append(reached, tenantID)
				return &service.DeleteResponse{Deleted: true}, nil
			}
			h.mock.ListFunc = func(ctx context.Context, _ *service.ListRequest, out chan<- *service.ListResponse) error {
				tenantID, _ := tenantctx.Lookup(ctx)
				reached = append(reached, tenantID)
				close(out)
				return nil
			}

			_, delErr := h.server.Delete(tc.incoming(), &pb.DeleteRequest{EntityType: "user", Id: 1})
			listErr := h.server.List(&pb.ListRequest{EntityType: "user", PageSize: 10}, &namedTenantListStream{ctx: tc.incoming()})

			if tc.refused {
				assert.Equal(t, codes.PermissionDenied, status.Code(delErr))
				assert.Equal(t, codes.PermissionDenied, status.Code(listErr))
				assert.Empty(t, reached, "the service is not reached")
				return
			}
			require.NoError(t, delErr)
			require.NoError(t, listErr)
			assert.Equal(t, []string{tc.caller, tc.caller}, reached)
		})
	}
}

// TestServerKV_ConflictingNamedTenantRefused checks that x-tenant-id metadata
// naming two different tenants is refused even when the first is the
// caller's own, and that a repeated identical value is accepted.
func TestServerKV_ConflictingNamedTenantRefused(t *testing.T) {
	h := newMockTestHelper(t)
	var reached int
	h.mock.PutFunc = func(_ context.Context, req *service.PutRequest) (*service.PutResponse, error) {
		reached++
		return &service.PutResponse{ID: req.ID, Version: 1}, nil
	}
	incoming := func(values ...string) context.Context {
		md := metadata.MD{}
		md.Append("x-tenant-id", values...)
		return metadata.NewIncomingContext(tenantctx.WithTenant(context.Background(), "tenant-a"), md)
	}
	put := &pb.PutRequest{EntityType: "user", Id: 1, Data: []byte(`{}`)}

	_, err := h.server.Put(incoming("tenant-a", "tenant-b"), put)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = h.server.Put(incoming("tenant-a", ""), put)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Zero(t, reached, "a conflicting target never reaches the service")

	_, err = h.server.Put(incoming("tenant-a", "tenant-a"), put)
	require.NoError(t, err)
	assert.Equal(t, 1, reached)
}
