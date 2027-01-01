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

package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

const (
	callerOwnID     = "t-1.sid-own"
	callerForeignID = "t-1.sid-foreign"
)

// callerVerb is one session verb. named verbs take the session id in the
// request; the others take the account id, or no account at all when
// request ignores it (selfOnly).
type callerVerb struct {
	service  string
	method   string
	named    bool
	selfOnly bool
	ends     bool
	request  func(sessionID, userID string) interface{}
}

func (v callerVerb) name() string { return v.service + "/" + v.method }

// endsSessions reports a verb that ends sessions. RevokeOthers keeps the one
// it names, so ends is false for it.
func (v callerVerb) endsSessions() bool { return v.ends || v.method == "RevokeOthers" }

func bySessionID(sessionID, _ string) interface{} {
	return &embeddedSessionIDEnvelope{SessionID: sessionID}
}

func callerVerbs() []callerVerb {
	return []callerVerb{
		{service: sessionServiceName, method: "Get", named: true, request: bySessionID},
		{service: sessionServiceName, method: "Touch", named: true, request: bySessionID},
		{service: sessionServiceName, method: "Revoke", named: true, ends: true, request: bySessionID},
		{service: sessionServiceName, method: "RevokeOthers", named: true, request: func(sessionID, _ string) interface{} {
			return &embeddedRevokeOthersEnvelope{KeepSessionID: sessionID}
		}},
		{service: sessionServiceName, method: "List", request: func(_, userID string) interface{} {
			return &embeddedListSessionsEnvelope{Request: &iamsdk.ListSessionsRequest{TenantID: endTenant, UserID: userID}}
		}},
		{service: sessionServiceName, method: "RevokeAll", ends: true, request: func(_, userID string) interface{} {
			return &embeddedRevokeAllEnvelope{TenantID: endTenant, UserID: userID}
		}},
		{service: authServiceName, method: "GetSession", named: true, request: bySessionID},
		{service: authServiceName, method: "RevokeSession", named: true, ends: true, request: bySessionID},
		{service: authServiceName, method: "ListSessions", selfOnly: true, request: func(_, _ string) interface{} { return nil }},
		{service: authServiceName, method: "RevokeAllSessions", selfOnly: true, ends: true, request: func(_, _ string) interface{} { return nil }},
	}
}

// callerFixture is the session surface behind a Transport, with a session of
// alice and one of bob in the same tenant, each with its tokens and record.
type callerFixture struct {
	*sessionEndFixture
	transport *Transport
	own       *endTokens
	foreign   *endTokens
}

func newCallerFixture(t *testing.T) *callerFixture {
	t.Helper()
	f := newSessionEndFixture(t)
	tr, err := New(f.svc)
	require.NoError(t, err)
	c := &callerFixture{
		sessionEndFixture: f, transport: tr,
		own: f.login(endUserID, "sid-own"), foreign: f.login(10002, "sid-foreign"),
	}
	f.record(callerOwnID, endTenant, endUserID)
	f.record(callerForeignID, endTenant, 10002)
	return c
}

func (c *callerFixture) call(ctx context.Context, v callerVerb, sessionID, userID string) (interface{}, error) {
	return c.transport.Request(ctx, v.service, v.method, v.request(sessionID, userID))
}

func (c *callerFixture) requireUntouched() {
	c.t.Helper()
	c.requireLive("own", c.own)
	c.requireLive("foreign", c.foreign)
	c.requireRecordKept(callerOwnID)
	c.requireRecordKept(callerForeignID)
}

func identityContext(username, tenantID string) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: username, TenantID: tenantID})
}

func requireDenied(t *testing.T, err error) {
	t.Helper()
	var denied *PermissionDeniedError
	require.ErrorAs(t, err, &denied)
}

// A caller that carries only a go-qrdb identity reaches its own session with
// every verb.
func TestSessionCaller_IdentityOnlyReachesItsOwn(t *testing.T) {
	for _, v := range callerVerbs() {
		t.Run(v.name(), func(t *testing.T) {
			c := newCallerFixture(t)
			out, err := c.call(identityContext("alice", endTenant), v, callerOwnID, "10001")
			require.NoError(t, err)

			switch got := out.(type) {
			case *iamsdk.Session:
				assert.Equal(t, callerOwnID, got.ID)
			case *service.AuthSession:
				assert.Equal(t, callerOwnID, got.ID)
			case *iamsdk.ListSessionsResponse:
				require.Len(t, got.Sessions, 1)
				assert.Equal(t, callerOwnID, got.Sessions[0].ID)
			case *service.AuthListSessionsResponse:
				require.Len(t, got.Sessions, 1)
				assert.Equal(t, callerOwnID, got.Sessions[0].ID)
			default:
				require.Nil(t, out)
			}
			if v.ends {
				c.requireEnded("own", c.own)
				c.requireRecordGone(callerOwnID)
			} else {
				c.requireLive("own", c.own)
				c.requireRecordKept(callerOwnID)
			}
			c.requireLive("foreign", c.foreign)
			c.requireRecordKept(callerForeignID)
		})
	}
}

// The same caller is refused the session, or the account, of another user of
// its tenant.
func TestSessionCaller_IdentityOnlyRefusedAnotherAccount(t *testing.T) {
	for _, v := range callerVerbs() {
		if v.selfOnly {
			continue // the request names nobody
		}
		t.Run(v.name(), func(t *testing.T) {
			c := newCallerFixture(t)
			out, err := c.call(identityContext("alice", endTenant), v, callerForeignID, "10002")
			requireDenied(t, err)
			assert.Nil(t, out)
			c.requireUntouched()
		})
	}
}

// A subject that is not authenticated is refused by every verb, for the
// session it names as its own too.
func TestSessionCaller_UnauthenticatedSubjectRefused(t *testing.T) {
	for _, v := range callerVerbs() {
		t.Run(v.name(), func(t *testing.T) {
			c := newCallerFixture(t)
			ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
				ID: "10001", TenantID: endTenant, IDKind: interfaces.SubjectIDUserID,
			})
			_, err := c.call(ctx, v, callerOwnID, "10001")
			requireDenied(t, err)
			c.requireUntouched()
		})
	}
}

// An identity and a subject that name different callers are refused by every
// verb, whichever of the two owns the session.
func TestSessionCaller_DisagreeingCarriersRefused(t *testing.T) {
	for _, v := range callerVerbs() {
		t.Run(v.name(), func(t *testing.T) {
			c := newCallerFixture(t)
			ctx := auth.SubjectIntoContext(identityContext("alice", endTenant), interfaces.Subject{
				ID: "bob", TenantID: endTenant, IDKind: interfaces.SubjectIDUsername, Authenticated: true,
			})
			_, err := c.call(ctx, v, callerOwnID, "")
			requireDenied(t, err)
			_, err = c.call(ctx, v, callerForeignID, "")
			requireDenied(t, err)
			c.requireUntouched()
		})
	}
}

// The host process, with neither an identity nor a subject, still reads and
// touches the session or the account it names. The "current user" verbs have no
// user then, and a verb that ends sessions is refused: no token and no record
// of any account changes.
func TestSessionCaller_HostReadsAndEndsNothing(t *testing.T) {
	for _, v := range callerVerbs() {
		t.Run(v.name(), func(t *testing.T) {
			c := newCallerFixture(t)
			_, err := c.call(context.Background(), v, callerForeignID, "10002")
			if v.selfOnly || v.endsSessions() {
				requireSessionDenied(t, err, "no authenticated subject")
			} else {
				require.NoError(t, err)
			}
			c.requireUntouched()
		})
	}
}

// A refused caller, and an owner whose call fails, leave an expired record
// where it is: the owner is read without deleting it.
func TestSessionCaller_ReadingTheOwnerKeepsAnExpiredRecord(t *testing.T) {
	const expiredID = "t-1.sid-expired"
	alice := identityContext("alice", endTenant)
	host := context.Background()
	for _, v := range callerVerbs() {
		if !v.named {
			continue
		}
		t.Run(v.name(), func(t *testing.T) {
			c := newCallerFixture(t)
			c.login(10002, "sid-expired")
			require.NoError(t, c.mgr.Create(host, &iam.SessionExt{
				ID: expiredID, UserID: 10002, TenantID: endTenant, TokenHash: "hash-expired",
				ExpiresAt: time.Now().Add(20 * time.Millisecond),
			}))
			time.Sleep(40 * time.Millisecond)

			_, err := c.call(alice, v, expiredID, "")
			requireDenied(t, err)
			_, err = c.mgr.Lookup(host, expiredID)
			require.NoError(t, err, "the refused call deleted the record")

			if !v.ends {
				return
			}
			c.tokens.setFail(true)
			_, err = c.call(subjectCtx("10002", endTenant), v, expiredID, "")
			require.ErrorIs(t, err, errEndTokenStore)
			_, err = c.mgr.Lookup(host, expiredID)
			require.NoError(t, err, "the failed call deleted the record")
		})
	}
}
