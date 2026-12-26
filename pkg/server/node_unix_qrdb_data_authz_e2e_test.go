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

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestNodeUnixSocket_QRDBDataRPCsGrantOnlyTheProtoPermission_TT boots the full
// server with network serving, TLS and RequireAuthz on, so the embedded qrdb
// node owns server.unix.socket, and calls each of the 32 data RPCs over that
// socket with bearers minted by the real issuance path. A call with no bearer
// is refused Unauthenticated; a user with no role is refused PermissionDenied
// on every one; a user whose only role grants the method's declared
// permission is authorized for it, which the node's audit sink records as a
// success decision for that user and permission, and gets the result the
// method's handler gives the request (never Unimplemented); and every user whose only
// role grants a different permission is refused the method.
func TestNodeUnixSocket_QRDBDataRPCsGrantOnlyTheProtoPermission_TT(t *testing.T) {
	socket := shortTTUnixSocketPath(t)
	sink := qrdbsdk.NewAuditRingBuffer(4096)
	srv := startTTNetworkNodeUnix(t, socket, withRequireAuthz, func(s *Server) { s.qrdbAuditSink = sink })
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
	// permissions, through a role of its own, and mints its session bearer;
	// it returns the actor the node's decisions name the user by.
	bearer := func(name string, perms ...string) (context.Context, string) {
		t.Helper()
		user, err := identities.CreateUser(ctx, qrdbsdk.SystemTenantID, iam.CreateUserOptions{
			Email:     name + "@example.com",
			Username:  name,
			Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err, "create user %s", name)
		if len(perms) > 0 {
			role, err := identities.CreateRole(roleWriterContext(ctx, qrdbsdk.SystemTenantID, perms...), qrdbsdk.SystemTenantID, iam.CreateRoleOptions{
				Name:        "role-" + name,
				Description: "grants only " + strings.Join(perms, ", "),
				Permissions: perms,
			})
			require.NoError(t, err, "create role for %s", name)
			require.NoError(t, identities.AssignRole(ctx, qrdbsdk.SystemTenantID, user.ID, role.ID), "assign role to %s", name)
		}
		token, _, err := provider.IssueSessionToken(ctx, iam.SessionIdentity{
			Subject:    user.Username,
			UserID:     user.ID,
			TenantID:   qrdbsdk.SystemTenantID,
			AuthMethod: "mtls",
		})
		require.NoError(t, err, "issue a bearer for %s", name)
		// The node records a decision's actor as the identity's subject, the
		// account's immutable id.
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token), qrdbauth.UserSubject(user.ID)
	}

	// authorized counts the node's success decisions for actor on perm.
	authorized := func(actor, perm string) int {
		t.Helper()
		page, err := sink.Query(ctx, qrdbsdk.NodeAuditFilter{
			Action: "auth.authorize", Outcome: "success", Actor: actor, Resource: perm, Limit: 1000,
		})
		require.NoError(t, err)
		require.Empty(t, page.Next, "one page holds every decision for %s on %s", actor, perm)
		return len(page.Events)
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

	norole, _ := bearer("dataauthz-norole")
	for _, m := range methods {
		err := qrdbInvoke(ctx, t, conn, m)
		require.Equal(t, codes.Unauthenticated, status.Code(err), "%s with no bearer: %v", m, err)
		err = qrdbInvoke(norole, t, conn, m)
		require.Equal(t, codes.PermissionDenied, status.Code(err), "%s for a user with no role: %v", m, err)
	}

	// One user per declared permission, holding only that permission.
	type grantee struct {
		as    context.Context
		actor string
	}
	granted := map[string]grantee{}
	var perms []string
	for _, m := range methods {
		want := qrdbProtoPermission(t, m)
		if _, ok := granted[want]; ok {
			continue
		}
		as, actor := bearer("dataauthz-"+strings.NewReplacer(":", "-", "_", "-").Replace(want), want)
		granted[want] = grantee{as: as, actor: actor}
		perms = append(perms, want)
	}
	require.Greater(t, len(perms), 1)

	for _, m := range methods {
		want := qrdbProtoPermission(t, m)

		// Every user holding only another permission is refused this method.
		for _, other := range perms {
			if other == want {
				continue
			}
			err := qrdbInvoke(granted[other].as, t, conn, m)
			require.Equal(t, codes.PermissionDenied, status.Code(err),
				"%s (needs %s) for a user granted only %s: %v", m, want, other, err)
		}

		// A user holding only this method's permission is authorized for it.
		g := granted[want]
		before := authorized(g.actor, want)
		err := qrdbInvoke(g.as, t, conn, m)
		requireQRDBHandlerResult(t, m, err)
		require.Greater(t, authorized(g.actor, want), before,
			"the node records a success decision for %s on %s", g.actor, want)
	}
}
