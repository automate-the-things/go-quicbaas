//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

package server

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestNodeUnixSocket_QRDBDataRPCsGrantOnlyTheProtoPermission_TT boots the full
// server with network serving, TLS and RequireAuthz on, so the embedded qrdb
// node owns server.unix.socket, and calls each of the 32 data RPCs over that
// socket with bearers minted by the real issuance path. A call with no bearer
// is refused Unauthenticated; a user with no role is refused PermissionDenied
// on every one; a user whose only role grants the method's declared
// permission gets past authorization, and the same user is refused a method
// that needs another permission.
func TestNodeUnixSocket_QRDBDataRPCsGrantOnlyTheProtoPermission_TT(t *testing.T) {
	socket := shortTTUnixSocketPath(t)
	srv := startTTNetworkNodeUnix(t, socket, withRequireAuthz)
	requireNodeServesUnixSocket(t, srv, socket)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	getter, ok := srv.quicBaaSService.(grpcOIDCProviderGetter)
	require.True(t, ok, "the service facade exposes the OIDC provider")
	provider, err := getter.GetOIDCProvider(ctx)
	require.NoError(t, err)
	stores, ok := srv.quicBaaSService.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	require.True(t, ok, "the service facade exposes the identity store")
	identities, err := stores.GetIdentityStore(ctx)
	require.NoError(t, err)

	// bearer creates an active system-tenant user holding only the given
	// permissions, through a role of its own, and mints its session bearer.
	bearer := func(name string, perms ...string) context.Context {
		t.Helper()
		user, err := identities.CreateUser(ctx, qrdbsdk.SystemTenantID, iam.CreateUserOptions{
			Email:     name + "@example.com",
			Username:  name,
			Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err, "create user %s", name)
		if len(perms) > 0 {
			role, err := identities.CreateRole(ctx, qrdbsdk.SystemTenantID, iam.CreateRoleOptions{
				Name:        "role-" + name,
				Description: "grants only " + strings.Join(perms, ", "),
				Permissions: perms,
			})
			require.NoError(t, err, "create role for %s", name)
			require.NoError(t, identities.AssignRole(ctx, qrdbsdk.SystemTenantID, user.ID, role.ID), "assign role to %s", name)
		}
		token, _, err := provider.IssueSessionToken(ctx, iam.SessionIdentity{
			Subject:    user.Username,
			TenantID:   qrdbsdk.SystemTenantID,
			AuthMethod: "mtls",
		})
		require.NoError(t, err, "issue a bearer for %s", name)
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}

	conn := dialTTNodeUnix(t, srv, socket)
	// Compaction and restore change the store under every later call, so
	// they run last.
	methods := slices.Clone(qrdbUnixDataMethods)
	slices.SortStableFunc(methods, func(a, b string) int {
		last := func(m string) int {
			if m == "Compact" || m == "RestoreToRevision" {
				return 1
			}
			return 0
		}
		return last(a) - last(b)
	})

	norole := bearer("dataauthz-norole")
	for _, m := range methods {
		err := qrdbInvoke(ctx, t, conn, m)
		require.Equal(t, codes.Unauthenticated, status.Code(err), "%s with no bearer: %v", m, err)
		err = qrdbInvoke(norole, t, conn, m)
		require.Equal(t, codes.PermissionDenied, status.Code(err), "%s for a user with no role: %v", m, err)
	}

	granted := map[string]context.Context{}
	for _, m := range methods {
		want := qrdbProtoPermission(t, m)
		as, ok := granted[want]
		if !ok {
			as = bearer("dataauthz-"+strings.NewReplacer(":", "-", "_", "-").Replace(want), want)
			granted[want] = as
		}
		err := qrdbInvoke(as, t, conn, m)
		require.NotContains(t, []codes.Code{codes.PermissionDenied, codes.Unauthenticated}, status.Code(err),
			"%s for a user granted only %s: %v", m, want, err)

		other := slices.IndexFunc(methods, func(o string) bool {
			return qrdbProtoPermission(t, o) != want && o != "Compact" && o != "RestoreToRevision"
		})
		require.GreaterOrEqual(t, other, 0)
		err = qrdbInvoke(as, t, conn, methods[other])
		require.Equal(t, codes.PermissionDenied, status.Code(err),
			"%s for a user granted only %s: %v", methods[other], want, err)
	}
}
