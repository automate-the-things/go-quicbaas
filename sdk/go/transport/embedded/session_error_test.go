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
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// errSessionBackend stands for what a backend says of itself.
var errSessionBackend = errors.New("dial backend-7: connection refused")

// faultySessions is a session manager whose record lookup or activity stamp
// fails while its error is set.
type faultySessions struct {
	service.SessionManager
	lookupErr   error
	activityErr error
}

func (m *faultySessions) Lookup(ctx context.Context, sessionID string) (*iam.SessionExt, error) {
	if m.lookupErr != nil {
		return nil, m.lookupErr
	}
	return m.SessionManager.Lookup(ctx, sessionID)
}

func (m *faultySessions) UpdateActivity(ctx context.Context, sessionID string) error {
	if m.activityErr != nil {
		return m.activityErr
	}
	return m.SessionManager.UpdateActivity(ctx, sessionID)
}

// sessionFailures are the errors a failing dependency returns. Each names an
// operation and a session ID around its cause.
var sessionFailures = []struct {
	name  string
	cause error
	code  sdkerrors.ErrorCode
	text  string
}{
	{"backend", errSessionBackend, sdkerrors.CodeInternal, "the session request failed"},
	{"canceled", context.Canceled, sdkerrors.CodeCanceled, "the request was canceled"},
	{"deadline", context.DeadlineExceeded, sdkerrors.CodeTimeout, "the request ran out of time"},
}

// requireFixedSessionError calls v with each failure set by inject, and
// requires the code and the whole text of the answer and the cause behind it.
func requireFixedSessionError(t *testing.T, ctx context.Context, v callerVerb, inject func(*callerFixture, *faultySessions, error)) {
	t.Helper()
	for _, failure := range sessionFailures {
		t.Run(failure.name, func(t *testing.T) {
			c := newCallerFixture(t)
			sessions := &faultySessions{SessionManager: c.mgr}
			c.svc.sessions = sessions
			inject(c, sessions, fmt.Errorf("store.Read %s: %w", callerOwnID, failure.cause))

			out, err := c.call(ctx, v, callerOwnID, "10001")
			assert.Nil(t, out)
			require.ErrorIs(t, err, failure.cause)
			assert.Equal(t, failure.code, sdkerrors.Code(err))
			assert.Equal(t, fmt.Sprintf("%s: %s: %s: cause withheld", failure.code, v.name(), failure.text), err.Error())
		})
	}
}

// Every session verb answers a fixed text when a store, the account resolver,
// the record lookup or the provider fails. A canceled request and a passed
// deadline keep their codes.
func TestSessionError_EveryVerbHidesItsCause(t *testing.T) {
	const (
		allSessions = "acts on all sessions of the account and looks up no single record"
		recordOnly  = "stamps the session record and uses neither the token store nor the provider"
	)
	// The record goes first: a single read asks the token store only for a
	// login that has none.
	failTokens := func(c *callerFixture, _ *faultySessions, err error) {
		require.NoError(c.t, c.mgr.Revoke(context.Background(), callerOwnID))
		c.tokens.listErr = err
	}
	faults := []struct {
		name   string
		inject func(*callerFixture, *faultySessions, error)
		// unreached holds the verbs that never reach the dependency, and why.
		unreached map[string]string
	}{
		{"token store", failTokens, map[string]string{
			sessionServiceName + "/Touch": recordOnly,
		}},
		{"account resolver", func(c *callerFixture, _ *faultySessions, err error) { c.svc.accountErr = err }, nil},
		{"record lookup", func(_ *callerFixture, m *faultySessions, err error) { m.lookupErr = err }, map[string]string{
			sessionServiceName + "/List":           allSessions,
			sessionServiceName + "/RevokeAll":      allSessions,
			authServiceName + "/ListSessions":      allSessions,
			authServiceName + "/RevokeAllSessions": allSessions,
		}},
		{"provider", func(c *callerFixture, _ *faultySessions, err error) { c.svc.oidcErr = err }, map[string]string{
			sessionServiceName + "/Touch": recordOnly,
		}},
	}
	for _, fault := range faults {
		for _, v := range callerVerbs() {
			if _, ok := fault.unreached[v.name()]; ok {
				continue
			}
			t.Run(fault.name+"/"+v.name(), func(t *testing.T) {
				requireFixedSessionError(t, identityContext("alice", endTenant), v, fault.inject)
			})
		}
	}
}

// Touch hides the error of the activity stamp, which is its only write.
func TestSessionError_TouchHidesAFailingStamp(t *testing.T) {
	requireFixedSessionError(t, identityContext("alice", endTenant), verb(t, sessionServiceName+"/Touch"),
		func(_ *callerFixture, m *faultySessions, err error) { m.activityErr = err })
}

// The host process has no account, so a single read looks the owner up in the
// session's record. That lookup's error is hidden too.
func TestSessionError_HostReadHidesAFailingLookup(t *testing.T) {
	for _, name := range []string{sessionServiceName + "/Get", authServiceName + "/GetSession"} {
		t.Run(name, func(t *testing.T) {
			requireFixedSessionError(t, context.Background(), verb(t, name),
				func(_ *callerFixture, m *faultySessions, err error) { m.lookupErr = err })
		})
	}
}

// A token store that fails while a session is ended answers a fixed text. The
// store's error is still found in the chain.
func TestSessionError_RevokeHidesAFailingStore(t *testing.T) {
	c := newCallerFixture(t)
	c.tokens.setFail(true)
	_, err := c.call(identityContext("alice", endTenant), verb(t, sessionServiceName+"/Revoke"), callerOwnID, "")
	require.ErrorIs(t, err, errEndTokenStore)
	assert.Equal(t, sdkerrors.CodeInternal, sdkerrors.Code(err))
	assert.Equal(t, "INTERNAL: quicbaas.IAM.Session/Revoke: the session request failed: cause withheld", err.Error())
	c.requireRecordKept(callerOwnID)
}
