//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestNodeUnixSocket_AuditQueryConfinedToCallerTenant_TT boots the full
// server with network serving, TLS and RequireAuthz on, so the embedded qrdb
// node owns server.unix.socket, and queries qrdb.v1.AuditService over that
// socket through the production interceptor chain (no stand-in binds the
// tenant). The caller is a tenant-A user whose only role grants audit:query,
// with a bearer minted by the real issuance path. The sink holds events of
// tenant A and of another tenant; the caller receives tenant A's only, with
// no tenant filter and with a filter naming the other tenant (#3060 item 4).
func TestNodeUnixSocket_AuditQueryConfinedToCallerTenant_TT(t *testing.T) {
	const (
		tenantA    = "audit-tenant-a"
		tenantB    = "audit-tenant-b"
		seedAction = "test.seed"
	)
	sink := qrdbsdk.NewAuditRingBuffer(512)
	socket := shortTTUnixSocketPath(t)
	srv := startTTNetworkNodeUnix(t, socket, withRequireAuthz, func(s *Server) { s.qrdbAuditSink = sink })

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	getter, ok := srv.quicBaaSService.(grpcOIDCProviderGetter)
	require.True(t, ok, "the service facade exposes the OIDC provider")
	provider, err := getter.GetOIDCProvider(ctx)
	require.NoError(t, err)
	facade, ok := srv.quicBaaSService.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
		GetTenantManager(ctx context.Context) (iam.TenantManager, error)
	})
	require.True(t, ok, "the service facade exposes the identity store and tenant manager")
	identities, err := facade.GetIdentityStore(ctx)
	require.NoError(t, err)
	tenants, err := facade.GetTenantManager(ctx)
	require.NoError(t, err)

	sys := tenantctx.WithSystem(ctx)
	for _, id := range []string{tenantA, tenantB} {
		_, err := tenants.CreateTenant(sys, iam.CreateTenantOptions{
			ID: id, Name: id,
			EngineOptions: []qrdbsdk.CreateTenantOption{fixtureFirstAdmin()},
		})
		require.NoError(t, err, "create tenant %s", id)
	}

	// A tenant-A user whose only role grants audit:query.
	writer := roleWriterContext(ctx, tenantA)
	user, err := identities.CreateUser(writer, tenantA, iam.CreateUserOptions{
		Email:     "auditor-a@example.com",
		Username:  "auditor-a",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err, "create the tenant-A user")
	role, err := identities.CreateRole(roleWriterContext(ctx, tenantA, "audit:query"), tenantA, iam.CreateRoleOptions{
		Name:        "audit-query-only",
		Description: "grants only audit:query",
		Permissions: []string{"audit:query"},
	})
	require.NoError(t, err, "create the tenant-A audit:query role")
	require.NoError(t, identities.AssignRole(writer, tenantA, user.ID, role.ID))
	token, _, err := provider.IssueSessionToken(writer, iam.SessionIdentity{
		Subject:    user.Username,
		UserID:     user.ID,
		TenantID:   tenantA,
		AuthMethod: "mtls",
	})
	require.NoError(t, err, "the tenant-A user obtains a session bearer")

	now := time.Now().UTC()
	for _, id := range []string{tenantA, tenantB} {
		require.NoError(t, sink.Emit(ctx, qrdbsdk.NodeAuditEvent{
			Timestamp: now, Actor: "seed-" + id, TenantID: id,
			Resource: "kv", Action: seedAction, Outcome: "success",
		}))
	}

	client := qrdbv1.NewAuditServiceClient(dialTTNodeUnix(t, srv, socket))
	authed := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)

	// No tenant filter: the caller's own tenant, its seeded event included.
	resp, err := client.Query(authed, &qrdbv1.AuditQueryRequest{Limit: 1000})
	require.NoError(t, err, "a tenant-A caller with audit:query reads its audit trail: status=%s", status.Code(err))
	require.NotEmpty(t, resp.GetEvents())
	seenSeed := false
	for _, ev := range resp.GetEvents() {
		require.Equal(t, tenantA, ev.GetTenantId(), "a tenant-A caller received another tenant's event: %v", ev)
		if ev.GetAction() == seedAction {
			seenSeed = true
		}
	}
	require.True(t, seenSeed, "the tenant-A caller receives its tenant's seeded event")

	// A filter naming the other tenant does not lift the confinement: the
	// query is refused and returns none of tenant B's events.
	resp, err = client.Query(authed, &qrdbv1.AuditQueryRequest{TenantId: tenantB, Limit: 1000})
	require.Error(t, err, "a tenant-A caller naming tenant B must be refused")
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	require.Empty(t, resp.GetEvents())
}
