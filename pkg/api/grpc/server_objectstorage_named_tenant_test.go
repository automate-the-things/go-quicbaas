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
	"io"
	"net"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// osTestCallerKey is the metadata key that stands for the caller's credential
// in these tests: the test server binds its value as the authenticated tenant,
// as the auth interceptor binds the tenant of a verified identity.
const osTestCallerKey = "test-caller-tenant"

// bindTestCaller binds the caller's tenant the way the auth interceptor does.
func bindTestCaller(ctx context.Context) context.Context {
	md, _ := metadata.FromIncomingContext(ctx)
	if v := md.Get(osTestCallerKey); len(v) == 1 {
		return tenantctx.WithTenant(ctx, v[0])
	}
	return ctx
}

// objectCallerStream is a server stream whose context carries the caller's tenant.
type objectCallerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *objectCallerStream) Context() context.Context { return s.ctx }

// dialObjectStorage serves the real object service on a listener of the
// network and returns a client connected to it.
func dialObjectStorage(t *testing.T, network string) pb.ObjectStorageServiceClient {
	t.Helper()
	address, scheme := "127.0.0.1:0", ""
	if network == "unix" {
		address, scheme = filepath.Join(t.TempDir(), "s"), "unix://"
	}
	listener, err := net.Listen(network, address)
	require.NoError(t, err)
	server := grpc.NewServer(
		grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
			return next(bindTestCaller(ctx), req)
		}),
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, next grpc.StreamHandler) error {
			return next(srv, &objectCallerStream{ServerStream: ss, ctx: bindTestCaller(ss.Context())})
		}),
	)
	RegisterObjectStorageServer(server, newIsolationObjectStorageGRPC(t))
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, <-served)
	})
	conn, err := grpc.NewClient(scheme+listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	return pb.NewObjectStorageServiceClient(conn)
}

// osCallAs is a call of the caller's tenant that names the tenant named in
// x-tenant-id metadata.
func osCallAs(caller, named string) context.Context {
	return metadata.NewOutgoingContext(context.Background(),
		metadata.Pairs(osTestCallerKey, caller, namedTenantMetadataKey, named))
}

// osStreamPut uploads value in two chunks after its metadata.
func osStreamPut(ctx context.Context, c pb.ObjectStorageServiceClient, key, tenantID, value string) error {
	stream, err := c.StreamPutObject(ctx)
	if err != nil {
		return err
	}
	half := len(value) / 2
	for _, chunk := range []*pb.PutObjectChunk{
		{Payload: &pb.PutObjectChunk_Metadata{Metadata: &pb.PutObjectRequest{Key: key, TenantId: tenantID}}},
		{Payload: &pb.PutObjectChunk_Data{Data: []byte(value[:half])}},
		{Payload: &pb.PutObjectChunk_Data{Data: []byte(value[half:])}},
	} {
		// A server that refuses the metadata ends the stream; its status is
		// what CloseAndRecv returns.
		if err := stream.Send(chunk); err != nil {
			break
		}
	}
	_, err = stream.CloseAndRecv()
	return err
}

// osStreamGet downloads an object.
func osStreamGet(ctx context.Context, c pb.ObjectStorageServiceClient, key, tenantID string) (string, error) {
	stream, err := c.StreamGetObject(ctx, &pb.GetObjectRequest{Key: key, TenantId: tenantID})
	if err != nil {
		return "", err
	}
	var data []byte
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return string(data), nil
		}
		if err != nil {
			return "", err
		}
		data = append(data, chunk.Data...)
	}
}

// Two tenants use the same keys over TCP and over the Unix socket, each naming
// its own tenant in the metadata: every read, listing, stream, batch and
// delete acts on the caller's own object.
func TestObjectStorageGRPC_SameKeyInTwoTenants(t *testing.T) {
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			c := dialObjectStorage(t, network)
			tenants := []string{"acme", "globex"}
			for _, tenant := range tenants {
				ctx := osCallAs(tenant, tenant)
				_, err := c.PutObject(ctx, &pb.PutObjectRequest{Key: "docs:put", Value: []byte(tenant + " put")})
				require.NoError(t, err)
				require.NoError(t, osStreamPut(ctx, c, "docs:stream", "", tenant+" stream"))
				batch, err := c.BatchPutObjects(ctx, &pb.BatchPutObjectsRequest{Objects: []*pb.PutObjectRequest{
					{Key: "docs:batch", Value: []byte(tenant + " batch")},
				}})
				require.NoError(t, err)
				require.Equal(t, int32(1), batch.Succeeded)
			}

			keys := []string{"docs:put", "docs:stream", "docs:batch"}
			for _, tenant := range tenants {
				ctx := osCallAs(tenant, tenant)
				got, err := c.GetObject(ctx, &pb.GetObjectRequest{Key: "docs:put"})
				require.NoError(t, err)
				assert.Equal(t, tenant+" put", string(got.Value))
				streamed, err := osStreamGet(ctx, c, "docs:stream", tenant)
				require.NoError(t, err)
				assert.Equal(t, tenant+" stream", streamed)
				batch, err := c.BatchGetObjects(ctx, &pb.BatchGetObjectsRequest{Keys: []string{"docs:batch"}})
				require.NoError(t, err)
				require.Len(t, batch.Objects, 1)
				assert.Equal(t, tenant+" batch", string(batch.Objects[0].Value))

				list, err := c.ListObjects(ctx, &pb.ListObjectsRequest{})
				require.NoError(t, err)
				var listed []string
				for _, o := range list.Objects {
					listed = append(listed, o.Key)
				}
				assert.ElementsMatch(t, keys, listed)
				byTenant, err := c.ListByTenant(ctx, &pb.ListByTenantRequest{TenantId: tenant})
				require.NoError(t, err)
				assert.ElementsMatch(t, keys, byTenant.Keys)
			}

			acme, globex := osCallAs("acme", "acme"), osCallAs("globex", "globex")
			_, err := c.DeleteObject(acme, &pb.DeleteObjectRequest{Key: "docs:put", Permanent: true})
			require.NoError(t, err)
			removed, err := c.BatchDeleteObjects(acme, &pb.BatchDeleteObjectsRequest{Keys: []string{"docs:stream", "docs:batch"}})
			require.NoError(t, err)
			assert.Len(t, removed.DeletedKeys, 2)
			gone, err := c.ListByTenant(acme, &pb.ListByTenantRequest{TenantId: "acme"})
			require.NoError(t, err)
			assert.Empty(t, gone.Keys)
			kept, err := c.ListByTenant(globex, &pb.ListByTenantRequest{TenantId: "globex"})
			require.NoError(t, err)
			assert.ElementsMatch(t, keys, kept.Keys, "the other tenant's objects stay")
		})
	}
}

// The system tenant puts an object beside one of another tenant under the same
// key, and its listing by tenant returns its own object alone.
func TestObjectStorageGRPC_SystemTenantListsItsOwnObjects(t *testing.T) {
	c := dialObjectStorage(t, "tcp")
	system := osCallAs(tenantctx.SystemTenantID, tenantctx.SystemTenantID)
	for key, ctx := range map[string]context.Context{
		"docs:shared": osCallAs("acme", "acme"), "docs:acme": osCallAs("acme", "acme"), "docs:system": system,
	} {
		_, err := c.PutObject(ctx, &pb.PutObjectRequest{Key: key, Value: []byte("value")})
		require.NoError(t, err)
	}
	_, err := c.PutObject(system, &pb.PutObjectRequest{Key: "docs:shared", Value: []byte("the system's")})
	require.NoError(t, err)

	list, err := c.ListByTenant(system, &pb.ListByTenantRequest{TenantId: tenantctx.SystemTenantID})
	require.NoError(t, err)
	assert.Equal(t, []string{"docs:shared", "docs:system"}, list.Keys)

	usage, err := c.GetObjectStorageTenantUsage(system, &pb.GetObjectStorageTenantUsageRequest{TenantId: tenantctx.SystemTenantID})
	require.NoError(t, err)
	assert.Equal(t, int64(2), usage.Usage.ObjectCount)
	assert.Equal(t, int64(len("the system's")+len("value")), usage.Usage.TotalBytes)

	own, err := c.ListByTenant(osCallAs("acme", "acme"), &pb.ListByTenantRequest{TenantId: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []string{"docs:acme", "docs:shared"}, own.Keys)
}

// objectRPC is one object RPC; call names tenantID in the request when the
// request has a field for it.
type objectRPC struct {
	name  string
	field bool
	call  func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error
}

// objectRPCs are all RPCs of the object service.
func objectRPCs() []objectRPC {
	const key = "docs:a"
	return []objectRPC{
		{"PutObject", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.PutObject(ctx, &pb.PutObjectRequest{Key: "docs:new", Value: []byte("x"), TenantId: tenantID})
			return err
		}},
		{"GetObject", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.GetObject(ctx, &pb.GetObjectRequest{Key: key, TenantId: tenantID})
			return err
		}},
		{"DeleteObject", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.DeleteObject(ctx, &pb.DeleteObjectRequest{Key: key, TenantId: tenantID, Permanent: true})
			return err
		}},
		{"HeadObject", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.HeadObject(ctx, &pb.HeadObjectRequest{Key: key, TenantId: tenantID})
			return err
		}},
		{"ListObjects", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.ListObjects(ctx, &pb.ListObjectsRequest{TenantId: tenantID})
			return err
		}},
		{"ListByTag", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.ListByTag(ctx, &pb.ListByTagRequest{Tag: "env", Value: "prod", TenantId: tenantID})
			return err
		}},
		{"ListByTenant", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.ListByTenant(ctx, &pb.ListByTenantRequest{TenantId: tenantID})
			return err
		}},
		{"CopyObject", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.CopyObject(ctx, &pb.CopyObjectRequest{SourceKey: key, DestKey: "docs:copy", TenantId: tenantID})
			return err
		}},
		{"ReplicateObject", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.ReplicateObject(ctx, &pb.ReplicateObjectRequest{Key: key, TargetStores: []string{"primary"}})
			return err
		}},
		{"MigrateObject", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.MigrateObject(ctx, &pb.MigrateObjectRequest{Key: key, TargetBackend: "primary"})
			return err
		}},
		{"ArchiveObject", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.ArchiveObject(ctx, &pb.ArchiveObjectRequest{Key: key, TargetStore: "primary"})
			return err
		}},
		{"RestoreObject", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.RestoreObject(ctx, &pb.RestoreObjectRequest{Key: key, TargetBackend: "primary"})
			return err
		}},
		{"VerifyObject", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.VerifyObject(ctx, &pb.VerifyObjectRequest{Key: key})
			return err
		}},
		{"SetObjectPolicy", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.SetObjectPolicy(ctx, &pb.SetObjectPolicyRequest{Key: key, RetentionPolicy: &pb.RetentionPolicy{Enabled: true, RetentionDays: 1}})
			return err
		}},
		{"GetObjectPolicy", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.GetObjectPolicy(ctx, &pb.GetObjectPolicyRequest{Key: key})
			return err
		}},
		{"ListBackends", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.ListBackends(ctx, &pb.ListBackendsRequest{})
			return err
		}},
		{"GetBackendHealth", false, func(ctx context.Context, c pb.ObjectStorageServiceClient, _ string) error {
			_, err := c.GetBackendHealth(ctx, &pb.GetBackendHealthRequest{Name: "primary"})
			return err
		}},
		{"GetObjectStorageTenantUsage", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.GetObjectStorageTenantUsage(ctx, &pb.GetObjectStorageTenantUsageRequest{TenantId: tenantID})
			return err
		}},
		{"GetObjectStorageTenantQuotas", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.GetObjectStorageTenantQuotas(ctx, &pb.GetObjectStorageTenantQuotasRequest{TenantId: tenantID})
			return err
		}},
		{"SetObjectStorageTenantQuotas", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.SetObjectStorageTenantQuotas(ctx, &pb.SetObjectStorageTenantQuotasRequest{
				Quotas: &pb.ObjectStorageTenantQuotas{TenantId: tenantID, MaxObjectCount: 1},
			})
			return err
		}},
		{"StreamGetObject", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := osStreamGet(ctx, c, key, tenantID)
			return err
		}},
		{"StreamPutObject", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			return osStreamPut(ctx, c, "docs:new", tenantID, "data")
		}},
		{"BatchPutObjects", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.BatchPutObjects(ctx, &pb.BatchPutObjectsRequest{Objects: []*pb.PutObjectRequest{
				{Key: "docs:new-1", Value: []byte("x")},
				{Key: "docs:new-2", Value: []byte("x"), TenantId: tenantID},
			}})
			return err
		}},
		{"BatchGetObjects", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.BatchGetObjects(ctx, &pb.BatchGetObjectsRequest{Keys: []string{key}, TenantId: tenantID})
			return err
		}},
		{"BatchDeleteObjects", true, func(ctx context.Context, c pb.ObjectStorageServiceClient, tenantID string) error {
			_, err := c.BatchDeleteObjects(ctx, &pb.BatchDeleteObjectsRequest{Keys: []string{key}, TenantId: tenantID})
			return err
		}},
	}
}

// Every object RPC reads the tenant named in x-tenant-id, over TCP and over
// the Unix socket: naming another tenant than the caller's is refused, a
// request field that contradicts the metadata is an invalid argument, and
// neither changes an object of either tenant.
func TestObjectStorageGRPC_MetadataNamesTheTenant(t *testing.T) {
	require.Len(t, objectRPCs(), len(pb.ObjectStorageService_ServiceDesc.Methods)+len(pb.ObjectStorageService_ServiceDesc.Streams),
		"every RPC of the service is checked")
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			c := dialObjectStorage(t, network)
			for _, tenant := range []string{"acme", "globex"} {
				_, err := c.PutObject(osCallAs(tenant, tenant), &pb.PutObjectRequest{Key: "docs:a", Value: []byte(tenant)})
				require.NoError(t, err)
			}
			for _, rpc := range objectRPCs() {
				// The request names the tenant the metadata names, so only the
				// caller's own tenant decides.
				err := rpc.call(osCallAs("acme", "globex"), c, "globex")
				assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s naming another tenant: %v", rpc.name, err)
				if !rpc.field {
					continue
				}
				err = rpc.call(osCallAs("acme", "acme"), c, "globex")
				assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s, metadata acme and request globex: %v", rpc.name, err)
				err = rpc.call(osCallAs("acme", "globex"), c, "acme")
				assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s, metadata globex and request acme: %v", rpc.name, err)
			}
			for _, tenant := range []string{"acme", "globex"} {
				ctx := osCallAs(tenant, tenant)
				list, err := c.ListByTenant(ctx, &pb.ListByTenantRequest{TenantId: tenant})
				require.NoError(t, err)
				assert.Equal(t, []string{"docs:a"}, list.Keys, "a refused call changed the objects of %s", tenant)
				got, err := c.GetObject(ctx, &pb.GetObjectRequest{Key: "docs:a"})
				require.NoError(t, err)
				assert.Equal(t, tenant, string(got.Value))
			}
		})
	}
}

// A repair is an object call of the admin service: it reads the tenant named
// in the metadata too, and a refused one does not reach the service.
func TestObjectStorageAdminGRPC_RepairReadsTheNamedTenant(t *testing.T) {
	var tenants []string
	server := NewObjectStorageAdminServer(&mockObjectStorageAdminService{
		repairObjectFunc: func(ctx context.Context, req *service.RepairObjectRequest) (*service.RepairObjectResponse, error) {
			tenant, err := tenantctx.FromContext(ctx, "test.RepairObject")
			if err != nil {
				return nil, err
			}
			tenants = append(tenants, tenant)
			return &service.RepairObjectResponse{Key: req.Key, Success: true}, nil
		},
	})
	call := func(named string) error {
		ctx := metadata.NewIncomingContext(tenantctx.WithTenant(context.Background(), "acme"),
			metadata.Pairs(namedTenantMetadataKey, named))
		_, err := server.RepairObject(ctx, &pb.RepairObjectRequest{Key: "docs:a"})
		return err
	}
	assert.Equal(t, codes.PermissionDenied, status.Code(call("globex")))
	assert.Empty(t, tenants)
	require.NoError(t, call("acme"))
	assert.Equal(t, []string{"acme"}, tenants)
}
