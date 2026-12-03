package apimodule

import (
	"context"
	"net"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// argumentIAM is a grpcapi.IAMService whose UpdateUser records that it ran;
// every other method is the nil embedded interface.
type argumentIAM struct {
	grpcapi.IAMService
	updated bool
}

func (s *argumentIAM) UpdateUser(_ context.Context, user *iam.User) (*iam.User, error) {
	s.updated = true
	return &iam.User{ID: user.ID, TenantID: user.TenantID}, nil
}

func (s *argumentIAM) CreateUser(context.Context, *iam.User, time.Duration) (*iam.User, string, *iam.InviteRecord, error) {
	panic("not used")
}

// grantAuthorizer is a go-qrdb authorizer that grants the permissions in its set.
type grantAuthorizer map[string]bool

func (g grantAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	if g[resource+":"+action] {
		return nil
	}
	return &qrdbsdk.PermissionDeniedError{}
}

// TestModule_IAMUpdateUserWithRolesNeedsRolesAssign drives the unified
// listener, which enforces only UpdateUser's descriptor permission: a role
// write must still be refused without roles:assign, by the shared handler.
// TestModule_IAMUpdateUserWithRolesNeedsRolesAssignAndUnassign drives the
// unified listener, which enforces only UpdateUser's descriptor permission: a
// role list replaces the user's roles, so the shared handler must still refuse
// it unless both roles:assign and roles:unassign are allowed by the token's
// scope ceiling and by the PDP.
func TestModule_IAMUpdateUserWithRolesNeedsRolesAssignAndUnassign(t *testing.T) {
	req := &iampb.UpdateUserRequest{TenantId: "tenant-a", UserId: "7", Roles: []string{"admin"}}

	fake := &argumentIAM{}
	grants := grantAuthorizer{"users:update": true}
	client := iampb.NewIAMServiceClient(startScopedModule(t, argumentModule(t, fake, grants), "tenant-a",
		"users:update", "roles:assign", "roles:unassign"))

	// (a) The PDP grants users:update only.
	_, err := client.UpdateUser(context.Background(), req)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "got %v", err)
	assert.False(t, fake.updated, "the service must not run without roles:assign")

	// (b) roles:assign alone is not enough: the role list can remove roles.
	grants["roles:assign"] = true
	_, err = client.UpdateUser(context.Background(), req)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "got %v", err)
	assert.False(t, fake.updated, "the service must not run without roles:unassign")

	// (c) With both granted, and both in scope, the call passes.
	grants["roles:unassign"] = true
	_, err = client.UpdateUser(context.Background(), req)
	require.NoError(t, err, "with roles:assign and roles:unassign the same call passes")
	assert.True(t, fake.updated)

	// (d) The PDP grants all three, but the token's scope lacks roles:unassign.
	narrowFake := &argumentIAM{}
	narrowGrants := grantAuthorizer{"users:update": true, "roles:assign": true, "roles:unassign": true}
	narrow := iampb.NewIAMServiceClient(startScopedModule(t, argumentModule(t, narrowFake, narrowGrants), "tenant-a",
		"users:update", "roles:assign"))
	_, err = narrow.UpdateUser(context.Background(), req)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "got %v", err)
	assert.False(t, narrowFake.updated, "the service must not run when the scope lacks roles:unassign")
}

// argumentModule builds a unified module whose IAM server is backed by fake and
// asks grants for argument permissions.
func argumentModule(t *testing.T, fake *argumentIAM, grants grantAuthorizer) *Module {
	t.Helper()
	srv := grpcapi.NewIAMServer(fake, testLogger(t))
	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return grants })
	m, err := NewModule(func() service.QuicBaaS { return &mocks.MockQuicBaaS{} }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{IAM: srv}, nil
		}))
	require.NoError(t, err)
	return m
}

// startScopedModule serves m on an in-memory listener whose interceptor binds
// alice in tenantID with the token scope ceiling scopes.
func startScopedModule(t *testing.T, m *Module, tenantID string, scopes ...string) *grpc.ClientConn {
	t.Helper()
	interceptor := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx = qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "alice", TenantID: tenantID, ScopePermissions: scopes})
		ctx = qrdbsdk.ContextWithTenant(ctx, tenantID)
		return handler(ctx, req)
	}
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.UnaryInterceptor(interceptor))
	m.RegisterGRPC(server)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}
