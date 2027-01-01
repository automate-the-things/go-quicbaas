//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	authmw "github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// The outcomes a transport's answer is reduced to.
const (
	ownOK              = "ok"
	ownForbidden       = "forbidden"
	ownUnauthenticated = "unauthenticated"
	ownNotFound        = "not found"
)

// ownTenant is the tenant whose accounts call.
const ownTenant = "acme"

// ownVerb is a session verb or the sign-out.
type ownVerb string

const (
	ownList         ownVerb = "list"
	ownGet          ownVerb = "get"
	ownRevoke       ownVerb = "revoke"
	ownRevokeOthers ownVerb = "revoke others"
	ownRevokeAll    ownVerb = "revoke all"
	ownLogout       ownVerb = "logout"
)

// ownRequest is one call. session is the session read, ended or kept; account
// is the account a list or a revoke-all names, empty for the caller's own;
// token is the access token a sign-out names, where the transport has one.
type ownRequest struct {
	verb    ownVerb
	bearer  string
	token   string
	session string
	account string
}

// ownTransport sends a call and answers its outcome and its body or error.
type ownTransport func(t *testing.T, req ownRequest) (outcome, body string)

// ownSession is one login of an account: its session ID and its tokens.
type ownSession struct{ sid, access, refresh string }

// ownListedID matches the ID of a session in the answer of any transport; the
// MCP answer holds the sessions as an escaped text.
var ownListedID = regexp.MustCompile(`"id\\?":\s*\\?"([^"\\]+)`)

// ownListed answers the IDs of the sessions a caller is shown, each once.
func ownListed(t *testing.T, call ownTransport, bearer string) []string {
	t.Helper()
	outcome, body := call(t, ownRequest{verb: ownList, bearer: bearer})
	require.Equal(t, ownOK, outcome, body)
	var ids []string
	for _, match := range ownListedID.FindAllStringSubmatch(body, -1) {
		if !slices.Contains(ids, match[1]) {
			ids = append(ids, match[1])
		}
	}
	return ids
}

// ownSessionsNode is a booted node that enforces authorization and serves
// every transport.
type ownSessionsNode struct {
	srv        *Server
	provider   *iam.OIDCProvider
	identities *iam.IdentityStore
	transports map[string]ownTransport
	// callers holds the identity behind each access token, for QUIC, whose
	// server reads the caller from the connection's certificate.
	callers map[string]*qrdbsdk.Identity
}

func newOwnSessionsNode(t *testing.T) *ownSessionsNode {
	t.Helper()
	socket := shortTTUnixSocketPath(t)
	ports := getFreePorts(t, 3)
	srv := startTTNetworkNodeUnix(t, socket, withRequireAuthz, func(s *Server) {
		s.config.Server.REST.Enabled, s.config.Server.REST.Port = true, ports[0]
		s.config.Server.MCP.Enabled, s.config.Server.MCP.Port = true, ports[1]
		s.config.Server.GRPC.Enabled, s.config.Server.GRPC.Port = true, ports[2]
	})
	getter, ok := srv.quicBaaSService.(grpcOIDCProviderGetter)
	require.True(t, ok, "the service facade exposes the OIDC provider")
	provider, err := getter.GetOIDCProvider(t.Context())
	require.NoError(t, err)
	stores, ok := srv.quicBaaSService.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	require.True(t, ok, "the service facade exposes the identity store")
	identities, err := stores.GetIdentityStore(t.Context())
	require.NoError(t, err)

	provisionCertModeTenant(t, srv.iamComponents, ownTenant)

	bundle, err := srv.xkmsCA.CABundle()
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(bundle))
	clientTLS := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "localhost"}
	tcp, err := ggrpc.NewClient(fmt.Sprintf("127.0.0.1:%d", ports[2]),
		ggrpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tcp.Close() })
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: clientTLS}}
	t.Cleanup(client.CloseIdleConnections)

	callers := make(map[string]*qrdbsdk.Identity)
	return &ownSessionsNode{srv: srv, provider: provider, identities: identities, callers: callers, transports: map[string]ownTransport{
		"REST": ownOverREST(client, fmt.Sprintf("https://127.0.0.1:%d", ports[0])),
		"gRPC": ownOverGRPC(tcp),
		"QUIC": ownOverGRPC(newOwnQUICConn(t, srv, callers)),
		"Unix": ownOverGRPC(dialTTNodeUnix(t, srv, socket)),
		"MCP":  ownOverMCP(client, fmt.Sprintf("https://127.0.0.1:%d/mcp", ports[1])),
	}}
}

// ctx is the test's context bound to the accounts' tenant.
func (n *ownSessionsNode) ctx(t *testing.T) context.Context {
	return qrdbsdk.ContextWithTenant(t.Context(), ownTenant)
}

// user creates an active account whose only role is the built-in role user.
func (n *ownSessionsNode) user(t *testing.T, name string) *iam.User {
	t.Helper()
	return n.userIn(t, ownTenant, name)
}

// userIn is user for an account of another tenant.
func (n *ownSessionsNode) userIn(t *testing.T, tenant, name string) *iam.User {
	t.Helper()
	ctx := qrdbsdk.ContextWithTenant(t.Context(), tenant)
	role, err := n.identities.GetRoleByName(ctx, tenant, string(qrdbsdk.PermissionRoleUser))
	require.NoError(t, err, "the node seeds the built-in role")
	user, err := n.identities.CreateUser(ctx, tenant, iam.CreateUserOptions{
		Email: name + "@example.com", Username: name, Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	require.NoError(t, n.identities.AssignRole(ctx, tenant, user.ID, role.ID))
	return user
}

// login mints the tokens of a new session of user, as a login does: no session
// record is stored.
func (n *ownSessionsNode) login(t *testing.T, user *iam.User, sid string) ownSession {
	t.Helper()
	return n.loginWithKey(t, user, sid, nil)
}

// loginWithKey is login with tokens bound to a DPoP key, unless key is nil.
func (n *ownSessionsNode) loginWithKey(t *testing.T, user *iam.User, sid string, key *ownDPoPKey) ownSession {
	t.Helper()
	ctx := qrdbsdk.ContextWithTenant(t.Context(), user.TenantID)
	refresh, _, err := n.provider.IssueSessionRefresh(ctx, iam.SessionRefreshOptions{
		Subject:  user.Username,
		TenantID: user.TenantID,
		Scopes:   []string{"openid"},
		Session: iam.TokenSessionContext{
			UserID:     user.ID,
			Audience:   iam.BuildAudience(n.provider.Issuer(), ""),
			AuthMethod: "fido2",
			SessionID:  sid,
			Jkt:        key.thumbprint(),
		},
	})
	require.NoError(t, err)
	renewed, err := n.provider.RefreshSession(ctx, key.renewal(t, refresh))
	require.NoError(t, err)
	account, err := n.identities.GetUser(ctx, user.TenantID, user.ID)
	require.NoError(t, err)
	n.callers[renewed.AccessToken] = &qrdbsdk.Identity{Subject: account.Username, TenantID: user.TenantID, Roles: account.Roles}
	return ownSession{sid: sid, access: renewed.AccessToken, refresh: renewed.RefreshToken}
}

func (n *ownSessionsNode) requireEnded(t *testing.T, what string, session ownSession) {
	t.Helper()
	_, err := n.provider.ValidateAccessToken(n.ctx(t), session.access)
	require.Error(t, err, "%s: the access token of %s still validates", what, session.sid)
	_, err = n.provider.RefreshSession(n.ctx(t), iam.SessionRefreshRequest{RefreshToken: session.refresh})
	require.Error(t, err, "%s: the refresh token of %s still renews", what, session.sid)
}

// requireStands checks that the access token validates and that the refresh
// token is stored and live; renewing would spend it, so that is not tried.
func (n *ownSessionsNode) requireStands(t *testing.T, what string, session ownSession) {
	t.Helper()
	_, err := n.provider.ValidateAccessToken(n.ctx(t), session.access)
	require.NoError(t, err, "%s: the access token of %s ended", what, session.sid)
	components, ok := n.srv.iamComponents.(*iamComponents)
	require.True(t, ok, "the node's own IAM components")
	tokens, ok := components.appStorage.(iam.TokenStorage)
	require.True(t, ok, "the provider's token store")
	refresh, err := tokens.GetTokenByValue(n.ctx(t), session.refresh)
	require.NoError(t, err, "%s: the refresh token of %s is gone", what, session.sid)
	require.Equal(t, iam.TokenTypeRefresh, refresh.TokenType)
	require.True(t, refresh.Expires.After(time.Now()), "%s: the refresh token of %s expired", what, session.sid)
	revoked, err := tokens.IsTokenRevoked(n.ctx(t), refresh.JTI)
	require.NoError(t, err)
	require.False(t, revoked, "%s: the refresh token of %s ended", what, session.sid)
}

// TestOwnSessions_BuiltInUserRoleEndsThem: over every network transport of a
// booted node, an account that holds only the built-in role user lists and
// reads its sessions, ends one, all others and all, and signs out.
func TestOwnSessions_BuiltInUserRoleEndsThem(t *testing.T) {
	for _, perm := range []qrdbsdk.Permission{"users:read", "users:update", "user_authfactors:login"} {
		require.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleUser, perm),
			"the built-in role user holds %s, so this test would prove nothing", perm)
	}
	n := newOwnSessionsNode(t)
	for name, call := range n.transports {
		t.Run(name, func(t *testing.T) {
			prefix := "own-" + strings.ToLower(name)
			user := n.user(t, prefix)
			current := n.login(t, user, prefix+"-current")
			own := ownListed(t, call, current.access)
			require.Len(t, own, 1, "the list shows the login it is asked with")
			currentID := own[0]
			a := n.login(t, user, prefix+"-a")
			own = ownListed(t, call, current.access)
			require.Len(t, own, 2, "the list shows a new login")
			aID := own[0]
			if aID == currentID {
				aID = own[1]
			}
			b, c := n.login(t, user, prefix+"-b"), n.login(t, user, prefix+"-c")
			must := func(req ownRequest) string {
				t.Helper()
				outcome, body := call(t, req)
				require.Equal(t, ownOK, outcome, "%s: %s", req.verb, body)
				return body
			}

			assert.Len(t, ownListed(t, call, current.access), 4)
			assert.Contains(t, must(ownRequest{verb: ownGet, bearer: current.access, session: aID}), aID)

			must(ownRequest{verb: ownRevoke, bearer: current.access, session: aID})
			n.requireEnded(t, "revoke", a)
			n.requireStands(t, "revoke", b)
			n.requireStands(t, "revoke", current)
			own = ownListed(t, call, current.access)
			assert.Len(t, own, 3)
			assert.NotContains(t, own, aID, "an ended session is listed")

			must(ownRequest{verb: ownRevokeOthers, bearer: current.access, session: currentID})
			n.requireEnded(t, "revoke others", b)
			n.requireEnded(t, "revoke others", c)
			n.requireStands(t, "revoke others", current)
			assert.Equal(t, []string{currentID}, ownListed(t, call, current.access))

			must(ownRequest{verb: ownRevokeAll, bearer: current.access})
			n.requireEnded(t, "revoke all", current)

			last := n.login(t, user, prefix+"-last")
			must(ownRequest{verb: ownLogout, bearer: last.access, token: last.access})
			_, err := n.provider.ValidateAccessToken(n.ctx(t), last.access)
			require.Error(t, err, "the access token still validates after the sign-out")
		})
	}
}

// TestOwnSessions_AnotherAccountRefused: over every network transport, the
// same kind of account is refused the list and the end of another account, and
// does not find a session of it by the ID its owner is shown. A call without a
// bearer is refused as unauthenticated. The other account's session stands.
func TestOwnSessions_AnotherAccountRefused(t *testing.T) {
	n := newOwnSessionsNode(t)
	for name, call := range n.transports {
		t.Run(name, func(t *testing.T) {
			prefix := "other-" + strings.ToLower(name)
			caller, owner := n.user(t, prefix+"-caller"), n.user(t, prefix+"-owner")
			mine, theirs := n.login(t, caller, prefix+"-mine"), n.login(t, owner, prefix+"-theirs")
			account := strconv.FormatUint(owner.ID, 10)

			shown := ownListed(t, call, theirs.access)
			require.Len(t, shown, 1)
			theirID := shown[0]

			for _, tc := range []struct {
				req  ownRequest
				want string
			}{
				{ownRequest{verb: ownList, account: account}, ownForbidden},
				{ownRequest{verb: ownGet, session: theirID}, ownNotFound},
				{ownRequest{verb: ownRevoke, session: theirID}, ownNotFound},
				{ownRequest{verb: ownRevokeOthers, session: theirID}, ownNotFound},
				{ownRequest{verb: ownRevokeAll, account: account}, ownForbidden},
			} {
				req := tc.req
				req.bearer = mine.access
				outcome, body := call(t, req)
				assert.Equal(t, tc.want, outcome, "%s: %s", req.verb, body)
				assert.NotContains(t, body, ownTenant+"."+theirs.sid, "%s", req.verb)
				assert.NotContains(t, body, owner.Username, "%s", req.verb)
				if req.session == "" { // an answer may repeat the ID it was asked for
					assert.NotContains(t, body, theirID, "%s", req.verb)
				}
				n.requireStands(t, string(req.verb), theirs)
				n.requireStands(t, string(req.verb), mine)
			}

			own := ownListed(t, call, mine.access)
			assert.Len(t, own, 1)
			assert.NotContains(t, own, theirID, "a list holds only the caller's own sessions")

			for _, verb := range []ownVerb{ownList, ownGet, ownRevoke, ownRevokeOthers, ownRevokeAll, ownLogout} {
				outcome, body := call(t, ownRequest{verb: verb, session: theirID, token: theirs.access})
				assert.Equal(t, ownUnauthenticated, outcome, "%s without a bearer: %s", verb, body)
			}
			n.requireStands(t, "no bearer", theirs)

			outcome, body := call(t, ownRequest{verb: ownRevokeAll, bearer: mine.access})
			require.Equal(t, ownOK, outcome, body)
			n.requireStands(t, "the caller ends all of its own", theirs)
		})
	}
}

// TestOwnSessions_SignOutNeedsTheCallersOwnToken: where a sign-out names an
// access token, a token of another account is refused, whether the caller is of
// its tenant or of another one and whether the token is bound to a key, and
// that login goes on. The caller's own token signs out.
func TestOwnSessions_SignOutNeedsTheCallersOwnToken(t *testing.T) {
	n := newOwnSessionsNode(t)
	const otherTenant = "globex"
	provisionCertModeTenant(t, n.srv.iamComponents, otherTenant)
	for _, name := range []string{"gRPC", "QUIC", "Unix", "MCP"} {
		call := n.transports[name]
		t.Run(name, func(t *testing.T) {
			prefix := "signout-" + strings.ToLower(name)
			owner := n.user(t, prefix+"-owner")
			mine := n.login(t, n.user(t, prefix+"-caller"), prefix+"-mine")
			foreign := n.login(t, n.userIn(t, otherTenant, prefix+"-foreign"), prefix+"-foreign")
			key := newOwnDPoPKey(t)
			for what, tc := range map[string]struct {
				caller ownSession
				key    *ownDPoPKey
			}{
				"another account":                   {caller: mine},
				"another tenant":                    {caller: foreign},
				"another account's key-bound token": {caller: mine, key: key},
				"another tenant's key-bound token":  {caller: foreign, key: key},
			} {
				theirs := n.loginWithKey(t, owner, prefix+"-"+strings.ReplaceAll(what, " ", "-"), tc.key)
				outcome, body := call(t, ownRequest{verb: ownLogout, bearer: tc.caller.access, token: theirs.access})
				assert.Equal(t, ownForbidden, outcome, "%s: %s", what, body)
				assert.NotContains(t, body, theirs.sid, what)
				n.requireStands(t, what, theirs)
				_, err := n.provider.RefreshSession(n.ctx(t), tc.key.renewal(t, theirs.refresh))
				require.NoError(t, err, "%s: the refresh token no longer renews", what)
			}

			outcome, body := call(t, ownRequest{verb: ownLogout, bearer: mine.access, token: mine.access})
			require.Equal(t, ownOK, outcome, body)
			n.requireEnded(t, "the caller's own token", mine)
		})
	}
}

// TestOwnSessions_ServiceTokenSignsOutItselfOnly: a service token names no
// account, so it ends with the request it authenticates, and no other one.
func TestOwnSessions_ServiceTokenSignsOutItselfOnly(t *testing.T) {
	n := newOwnSessionsNode(t)
	app, err := n.srv.iamComponents.GetAppManager().RegisterApp(n.ctx(t), ownTenant, iam.RegisterAppOptions{
		Name: "own-sessions-service", GrantTypes: []string{iam.GrantTypeClientCredentials},
	})
	require.NoError(t, err)
	mint := func() string {
		tokens, err := n.provider.Token(n.ctx(t), &iam.TokenRequest{
			GrantType: iam.GrantTypeClientCredentials, ClientID: app.ClientID, ClientSecret: app.ClientSecret,
		})
		require.NoError(t, err)
		return tokens.AccessToken
	}
	user := n.user(t, "service-owner")
	for _, name := range []string{"REST", "gRPC", "Unix", "MCP"} {
		call := n.transports[name]
		t.Run(name, func(t *testing.T) {
			service, other := mint(), mint()
			login := n.login(t, user, "service-"+strings.ToLower(name))
			if name != "REST" { // the REST sign-out names no token but its bearer
				for what, token := range map[string]string{"another service token": other, "a user's token": login.access} {
					outcome, body := call(t, ownRequest{verb: ownLogout, bearer: service, token: token})
					assert.Equal(t, ownForbidden, outcome, "%s: %s", what, body)
				}
				outcome, body := call(t, ownRequest{verb: ownLogout, bearer: login.access, token: other})
				assert.Equal(t, ownForbidden, outcome, "a user ends a service token: %s", body)
			}
			outcome, body := call(t, ownRequest{verb: ownLogout, bearer: service, token: service})
			require.Equal(t, ownOK, outcome, body)
			_, err := n.provider.ValidateAccessToken(n.ctx(t), service)
			require.Error(t, err, "the service token still validates after its sign-out")
			_, err = n.provider.ValidateAccessToken(n.ctx(t), other)
			require.NoError(t, err, "the client's other token ended")
			n.requireStands(t, "a service token", login)
		})
	}
}

// ownHTTP sends an HTTP request and answers its status and body.
func ownHTTP(t *testing.T, client *http.Client, method, url, bearer, body string) (int, string) {
	t.Helper()
	code, answer, _ := ownHTTPSession(t, client, method, url, bearer, "", body)
	return code, answer
}

// ownHTTPSession is ownHTTP within an MCP session, empty for none; it also
// answers the MCP session the server opened.
func ownHTTPSession(t *testing.T, client *http.Client, method, url, bearer, session, body string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(answer), resp.Header.Get("Mcp-Session-Id")
}

func ownOverREST(client *http.Client, base string) ownTransport {
	return func(t *testing.T, req ownRequest) (string, string) {
		t.Helper()
		const sessions = "/api/v1/iam/sessions"
		query := ""
		if req.account != "" {
			query = "?user_id=" + req.account
		}
		call := map[ownVerb]struct{ method, path, body string }{
			ownList:         {http.MethodGet, sessions + query, ""},
			ownGet:          {http.MethodGet, sessions + "/" + req.session, ""},
			ownRevoke:       {http.MethodDelete, sessions + "/" + req.session, ""},
			ownRevokeOthers: {http.MethodPost, sessions + "/revoke-others", `{"keep_session_id":"` + req.session + `"}`},
			ownRevokeAll:    {http.MethodDelete, sessions + query, ""},
			ownLogout:       {http.MethodPost, "/api/v1/iam/logout", ""},
		}[req.verb]
		code, body := ownHTTP(t, client, call.method, base+call.path, req.bearer, call.body)
		answer := strconv.Itoa(code) + " " + body
		switch {
		case code >= http.StatusOK && code < http.StatusMultipleChoices:
			return ownOK, answer
		case code == http.StatusForbidden:
			return ownForbidden, answer
		case code == http.StatusUnauthorized:
			return ownUnauthenticated, answer
		case code == http.StatusNotFound:
			return ownNotFound, answer
		}
		return "other", answer
	}
}

func ownOverGRPC(conn ggrpc.ClientConnInterface) ownTransport {
	sessions, core := iampb.NewSessionServiceClient(conn), pb.NewQuicBaaSClient(conn)
	return func(t *testing.T, req ownRequest) (string, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if req.bearer != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+req.bearer)
		}
		const tenant = ownTenant
		var resp proto.Message
		var err error
		switch req.verb {
		case ownList:
			resp, err = sessions.ListSessions(ctx, &iampb.ListSessionsRequest{TenantId: tenant, UserId: req.account})
		case ownGet:
			resp, err = sessions.GetSession(ctx, &iampb.GetSessionRequest{SessionId: req.session})
		case ownRevoke:
			resp, err = sessions.RevokeSession(ctx, &iampb.RevokeSessionRequest{SessionId: req.session})
		case ownRevokeOthers:
			resp, err = sessions.RevokeOtherSessions(ctx, &iampb.RevokeOtherSessionsRequest{TenantId: tenant, KeepSessionId: req.session})
		case ownRevokeAll:
			resp, err = sessions.RevokeAllSessions(ctx, &iampb.RevokeAllSessionsRequest{TenantId: tenant, UserId: req.account})
		case ownLogout:
			resp, err = core.Logout(ctx, &pb.LogoutRequest{AccessToken: req.token})
		}
		switch status.Code(err) {
		case codes.OK:
			return ownOK, protojson.Format(resp)
		case codes.PermissionDenied:
			return ownForbidden, err.Error()
		case codes.Unauthenticated:
			return ownUnauthenticated, err.Error()
		case codes.NotFound:
			return ownNotFound, err.Error()
		default:
			return "other", err.Error()
		}
	}
}

func ownOverMCP(client *http.Client, url string) ownTransport {
	tools := map[ownVerb]string{
		ownList:         "quicbaas_iam_session_list",
		ownGet:          "quicbaas_iam_session_get",
		ownRevoke:       "quicbaas_iam_session_revoke",
		ownRevokeOthers: "quicbaas_iam_session_revoke_others",
		ownRevokeAll:    "quicbaas_iam_session_revoke_all",
		ownLogout:       "quicbaas_logout",
	}
	return func(t *testing.T, req ownRequest) (string, string) {
		t.Helper()
		args := map[string]any{}
		switch req.verb {
		case ownGet, ownRevoke:
			args["session_id"] = req.session
		case ownRevokeOthers:
			args["keep_session_id"] = req.session
		case ownLogout:
			args["accessToken"] = req.token
		case ownList, ownRevokeAll:
			if req.account != "" {
				args["user_id"] = req.account
			}
		}
		call, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tools[req.verb], "arguments": args},
		})
		require.NoError(t, err)
		const hello = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-03-26",` +
			`"capabilities":{},"clientInfo":{"name":"own-sessions-test","version":"1"}}}`
		code, body, session := ownHTTPSession(t, client, http.MethodPost, url, req.bearer, "", hello)
		if code == http.StatusOK {
			code, body, _ = ownHTTPSession(t, client, http.MethodPost, url, req.bearer, session, string(call))
		}
		if code == http.StatusUnauthorized {
			return ownUnauthenticated, body
		}
		require.Equal(t, http.StatusOK, code, body)
		var answer struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &answer), body)
		if answer.Error == nil && !answer.Result.IsError {
			return ownOK, body
		}
		lower := strings.ToLower(body)
		switch {
		case strings.Contains(lower, "unauthenticated"):
			return ownUnauthenticated, body
		case strings.Contains(lower, "forbidden"), strings.Contains(lower, "permission denied"):
			return ownForbidden, body
		case strings.Contains(lower, "not found"):
			return ownNotFound, body
		}
		return "other", body
	}
}

// ownQUICConn calls the methods the node's module registers over QUIC the way
// go-qrdb's QUIC server does: it authorizes the frame with go-qrdb's own QUIC
// check, the permission the method declares and the node's own authorizer,
// then runs the registered handler. go-qrdb does not export that server, so
// the connection and its certificate login are not part of this test.
type ownQUICConn struct {
	handlers map[string]ggrpc.MethodDesc
	perms    *authmw.QUICMethodRegistry
	gate     *authmw.AuthMiddleware
	callers  map[string]*qrdbsdk.Identity
}

var _ ggrpc.ClientConnInterface = (*ownQUICConn)(nil)

func newOwnQUICConn(t *testing.T, srv *Server, callers map[string]*qrdbsdk.Identity) *ownQUICConn {
	t.Helper()
	module, err := srv.newQuicBaaSModule()
	require.NoError(t, err)
	authorizer := srv.capturedNodeAuthorizer()
	require.NotNil(t, authorizer, "the node composed an authorizer")
	conn := &ownQUICConn{
		handlers: make(map[string]ggrpc.MethodDesc),
		perms:    authmw.NewQUICMethodRegistry(),
		gate:     authmw.New(authorizer),
		callers:  callers,
	}
	module.RegisterQUIC(conn)
	return conn
}

// RegisterService records each unary method under the permission its
// descriptor declares; a method that declares none stays unregistered, which
// the QUIC check refuses.
func (c *ownQUICConn) RegisterService(desc *ggrpc.ServiceDesc, _ any) {
	for _, md := range desc.Methods {
		method := "/" + desc.ServiceName + "/" + md.MethodName
		if perm, ok := authmw.LookupGRPCFromDescriptor(method); ok {
			c.perms.Register(method, perm)
		}
		c.handlers[method] = md
	}
}

func (c *ownQUICConn) Invoke(ctx context.Context, method string, args, reply any, _ ...ggrpc.CallOption) error {
	in, out := args.(proto.Message), reply.(proto.Message)
	payload, err := proto.Marshal(in)
	if err != nil {
		return err
	}
	call := context.Background()
	outgoing, _ := metadata.FromOutgoingContext(ctx)
	identity := c.callers[strings.TrimPrefix(strings.Join(outgoing.Get("authorization"), ""), "Bearer ")]
	if identity != nil {
		call = qrdbsdk.ContextWithTenant(qrdbsdk.WithIdentity(call, identity), identity.TenantID)
	}
	if err := c.gate.AuthorizeQUIC(call, c.perms, method, payload); err != nil {
		if identity == nil {
			return status.Error(codes.Unauthenticated, err.Error())
		}
		return status.Error(codes.PermissionDenied, "refused before the handler: "+err.Error())
	}
	answer, err := c.handlers[method].Handler(nil, call, func(v any) error {
		return proto.Unmarshal(payload, v.(proto.Message))
	}, nil)
	if err != nil {
		return err
	}
	proto.Merge(out, answer.(proto.Message))
	return nil
}

func (c *ownQUICConn) NewStream(context.Context, *ggrpc.StreamDesc, string, ...ggrpc.CallOption) (ggrpc.ClientStream, error) {
	return nil, status.Error(codes.Unimplemented, "the session verbs are unary")
}
