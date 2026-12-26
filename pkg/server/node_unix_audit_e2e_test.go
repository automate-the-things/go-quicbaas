//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

package server

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// errFailingAuditSink is the write failure unixAuditFlagSink reports while its
// fail flag is set.
var errFailingAuditSink = errors.New("test audit sink: write refused")

// unixAuditFlagSink is a node audit sink over a real ring buffer whose Emit
// refuses every write while fail is set. Query and Close delegate to the ring
// buffer, so what the sink holds is exactly what the node wrote.
type unixAuditFlagSink struct {
	qrdbsdk.NodeAuditLogger
	fail atomic.Bool
}

func (s *unixAuditFlagSink) Emit(ctx context.Context, ev qrdbsdk.NodeAuditEvent) error {
	if s.fail.Load() {
		return errFailingAuditSink
	}
	return s.NodeAuditLogger.Emit(ctx, ev)
}

// TestNodeUnixSocket_CallWritesAuditDecision_TT boots the full server with
// network serving, TLS and RequireAuthz on, so the embedded qrdb node owns
// server.unix.socket, and drives qrdb.v1.AuditService/Query over that socket
// with a bearer minted by the real issuance path. It pins that the node's
// authorization middleware writes each decision to the sink quicbaas hands the
// node (qrdb_node.go's WithAuditLogger seam), that a call with no identity is
// refused Unauthenticated, and that a decision the sink cannot record fails
// the call closed as Unavailable.
func TestNodeUnixSocket_CallWritesAuditDecision_TT(t *testing.T) {
	sink := &unixAuditFlagSink{NodeAuditLogger: qrdbsdk.NewAuditRingBuffer(256)}
	socket := shortTTUnixSocketPath(t)
	srv := startTTNetworkNodeUnix(t, socket, withRequireAuthz, func(s *Server) { s.qrdbAuditSink = sink })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Mint a real bearer for the bootstrap admin through the login-ceremony
	// issuance path.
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
	// go-qrdb's first boot creates the admin with no email login key; it is
	// found by its username.
	admin, err := identities.GetUserByUsername(ctx, qrdbsdk.SystemTenantID, bootstrapAdminUsername)
	require.NoError(t, err, "first boot creates the bootstrap admin in the system tenant")
	require.NotEmpty(t, admin.Username)
	// go-qrdb records the actor of a decision as the identity's subject: an
	// identity resolved to an account carries the account's immutable id.
	adminActor := qrdbauth.UserSubject(admin.ID)
	token, _, err := provider.IssueSessionToken(ctx, iam.SessionIdentity{
		Subject:    admin.Username,
		UserID:     admin.ID,
		TenantID:   qrdbsdk.SystemTenantID,
		AuthMethod: "mtls",
	})
	require.NoError(t, err, "the bootstrap admin obtains a session bearer")

	client := qrdbv1.NewAuditServiceClient(dialTTNodeUnix(t, srv, socket))
	authed := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)

	successes := func() []qrdbsdk.NodeAuditEvent {
		t.Helper()
		page, err := sink.Query(ctx, qrdbsdk.NodeAuditFilter{Action: "auth.authorize", Outcome: "success"})
		require.NoError(t, err)
		var out []qrdbsdk.NodeAuditEvent
		for _, ev := range page.Events {
			if ev.Actor == adminActor && ev.TenantID == qrdbsdk.SystemTenantID &&
				strings.Contains(ev.Resource, "audit") && strings.Contains(ev.Resource, "query") {
				out = append(out, ev)
			}
		}
		return out
	}

	// (c) The authenticated call succeeds and its decision is in the sink.
	_, err = client.Query(authed, &qrdbv1.AuditQueryRequest{})
	require.NoError(t, err, "status=%s", status.Code(err))
	recorded := successes()
	require.NotEmpty(t, recorded,
		"the node must write an auth.authorize success decision for the admin's audit query to the sink quicbaas gave it")
	ev := recorded[len(recorded)-1]
	assert.Equal(t, "auth.authorize", ev.Action)
	assert.Equal(t, adminActor, ev.Actor)
	assert.Equal(t, qrdbsdk.SystemTenantID, ev.TenantID)
	assert.Equal(t, "success", ev.Outcome)

	// (d) No identity: refused before authorization.
	_, err = client.Query(ctx, &qrdbv1.AuditQueryRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err), "a call with no bearer is unauthenticated")

	// (d2) An authenticated caller without audit:query: refused by
	// authorization, so authentication alone never opens the audit trail.
	plain, err := identities.CreateUser(ctx, qrdbsdk.SystemTenantID, iam.CreateUserOptions{
		Email:     "audit-nogrant@example.com",
		Username:  "audit-nogrant",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err, "a plain user with no roles is created in the system tenant")
	plainToken, _, err := provider.IssueSessionToken(ctx, iam.SessionIdentity{
		Subject:    plain.Username,
		UserID:     plain.ID,
		TenantID:   qrdbsdk.SystemTenantID,
		AuthMethod: "mtls",
	})
	require.NoError(t, err, "the plain user obtains a session bearer")
	plainCtx := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+plainToken)
	denied, err := client.Query(plainCtx, &qrdbv1.AuditQueryRequest{})
	require.Error(t, err, "a caller without audit:query must not read the audit trail")
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "a caller without the grant is denied")
	assert.Nil(t, denied)

	// (e) The sink cannot write: the call fails closed.
	before := len(successes())
	sink.fail.Store(true)
	resp, err := client.Query(authed, &qrdbv1.AuditQueryRequest{})
	sink.fail.Store(false)
	require.Error(t, err, "a decision the sink cannot record must not let the call through")
	assert.Equal(t, codes.Unavailable, status.Code(err), "an unrecordable decision is answered Unavailable")
	assert.Nil(t, resp)
	assert.Len(t, successes(), before, "a refused write leaves no success record for the call")

	// Recovery: with the sink writing again, the call succeeds.
	_, err = client.Query(authed, &qrdbv1.AuditQueryRequest{})
	require.NoError(t, err, "the call succeeds once the sink writes again")
	assert.Len(t, successes(), before+1, "the recovered call's decision is recorded")
}
