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


// namedTenantSecretStore is a secrets service holding secret s1 in tenant-b.
// DeleteSecret removes the secret from the tenant the call runs in; every
// other method panics on the nil embedded service, which marks it reached.
type namedTenantSecretStore struct {
	service.SecretsService
	secrets map[string]map[string]bool
}

func (s *namedTenantSecretStore) DeleteSecret(ctx context.Context, req *service.DeleteSecretRequest) (*service.DeleteSecretResponse, error) {
	tenantID, _ := tenantctx.Lookup(ctx)
	delete(s.secrets[tenantID], req.SecretID)
	return &service.DeleteSecretResponse{SecretID: req.SecretID, Deleted: true, Timestamp: time.Now()}, nil
}

// namedTenantWatchStream is a watch stream whose context carries the caller.
type namedTenantWatchStream struct {
	pb.SecretsManagement_WatchSecretsByPrefixServer
	ctx context.Context
}

func (s *namedTenantWatchStream) Context() context.Context { return s.ctx }

// TestSecretsServer_EveryRPCRefusesAForeignNamedTenant checks every
// tenant-scoped secrets RPC refuses a caller in tenant-b naming tenant-a with
// PermissionDenied before the service is reached, and that the refused
// DeleteSecret leaves tenant-b's same-named secret in place.
func TestSecretsServer_EveryRPCRefusesAForeignNamedTenant(t *testing.T) {
	svc := &namedTenantSecretStore{secrets: map[string]map[string]bool{"tenant-b": {"s1": true}}}
	srv := NewSecretsServer(svc, newMockTestHelper(t).logger)
	foreign := namedTenantCase{caller: "tenant-b", named: "tenant-a"}.incoming

	calls := map[string]func() error{
		"DeleteSecret": func() error {
			_, err := srv.DeleteSecret(foreign(), &pb.DeleteSecretRequest{SecretId: "s1", PermanentlyDelete: true})
			return err
		},
		"ListSecrets": func() error { _, err := srv.ListSecrets(foreign(), &pb.ListSecretsRequest{}); return err },
		"GetSecretVersion": func() error {
			_, err := srv.GetSecretVersion(foreign(), &pb.GetSecretVersionRequest{SecretId: "s1", Version: 1})
			return err
		},
		"ListSecretVersions": func() error {
			_, err := srv.ListSecretVersions(foreign(), &pb.ListSecretVersionsRequest{SecretId: "s1"})
			return err
		},
		"RollbackSecret": func() error {
			_, err := srv.RollbackSecret(foreign(), &pb.RollbackSecretRequest{SecretId: "s1", TargetVersion: 1})
			return err
		},
		"RotateSecret": func() error {
			_, err := srv.RotateSecret(foreign(), &pb.RotateSecretRequest{SecretId: "s1", NewData: []byte("v")})
			return err
		},
		"SetRotationPolicy": func() error {
			_, err := srv.SetRotationPolicy(foreign(), &pb.SetRotationPolicyRequest{SecretId: "s1"})
			return err
		},
		"GetRotationPolicy": func() error {
			_, err := srv.GetRotationPolicy(foreign(), &pb.GetRotationPolicyRequest{SecretId: "s1"})
			return err
		},
		"UpdateSecretStatus": func() error {
			_, err := srv.UpdateSecretStatus(foreign(), &pb.UpdateSecretStatusRequest{SecretId: "s1"})
			return err
		},
		"GetSecretsByPrefix": func() error {
			_, err := srv.GetSecretsByPrefix(foreign(), &pb.GetSecretsByPrefixRequest{Prefix: "s"})
			return err
		},
		"WatchSecretsByPrefix": func() error {
			return srv.WatchSecretsByPrefix(&pb.WatchSecretsRequest{Prefix: "s"}, &namedTenantWatchStream{ctx: foreign()})
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			var err error
			reached := func() (reached bool) {
				defer func() {
					if recover() != nil {
						reached = true
					}
				}()
				err = call()
				return false
			}()
			assert.False(t, reached, "the service is reached")
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "err: %v", err)
		})
	}
	assert.True(t, svc.secrets["tenant-b"]["s1"], "the refused deletion removed tenant-b's own secret")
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
