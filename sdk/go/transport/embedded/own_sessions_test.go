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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// userRoleContext is alice, whose only role is the built-in role user.
func userRoleContext() context.Context {
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject: "alice", TenantID: endTenant, Roles: []string{string(qrdbsdk.PermissionRoleUser)},
	})
}

// verb returns the session verb name of callerVerbs.
func verb(t *testing.T, name string) callerVerb {
	t.Helper()
	for _, v := range callerVerbs() {
		if v.name() == name {
			return v
		}
	}
	require.FailNow(t, "no such verb", name)
	return callerVerb{}
}

// TestOwnSessions_BuiltInUserRoleEndsThem: in one process, a user that holds
// only the built-in role user lists and reads its sessions, ends one, all
// others and all, and signs out. The facade behind the sign-out is a double
// here, so that step proves only that the transport admits it.
func TestOwnSessions_BuiltInUserRoleEndsThem(t *testing.T) {
	c := newCallerFixture(t)
	a, b := c.login(endUserID, "sid-a"), c.login(endUserID, "sid-b")
	c.record("t-1.sid-a", endTenant, endUserID)
	c.record("t-1.sid-b", endTenant, endUserID)
	must := func(method, sessionID string) interface{} {
		t.Helper()
		out, err := c.call(userRoleContext(), verb(t, sessionServiceName+"/"+method), sessionID, "")
		require.NoError(t, err, method)
		return out
	}

	listed, ok := must("List", "").(*iamsdk.ListSessionsResponse)
	require.True(t, ok)
	ids := make([]string, 0, len(listed.Sessions))
	for _, session := range listed.Sessions {
		ids = append(ids, session.ID)
	}
	assert.ElementsMatch(t, []string{callerOwnID, "t-1.sid-a", "t-1.sid-b"}, ids)
	got, ok := must("Get", "t-1.sid-a").(*iamsdk.Session)
	require.True(t, ok)
	assert.Equal(t, "t-1.sid-a", got.ID)

	must("Revoke", "t-1.sid-a")
	c.requireEnded("revoke", a)
	c.requireRecordGone("t-1.sid-a")
	c.requireLive("revoke", b)

	must("RevokeOthers", callerOwnID)
	c.requireEnded("revoke others", b)
	c.requireRecordGone("t-1.sid-b")
	c.requireLive("revoke others", c.own)

	must("RevokeAll", "")
	c.requireEnded("revoke all", c.own)
	c.requireRecordGone(callerOwnID)
	c.requireLive("another account", c.foreign)
	c.requireRecordKept(callerForeignID)

	signOut, err := New(&mockQuicBaaS{})
	require.NoError(t, err)
	_, err = signOut.Request(userRoleContext(), authServiceName, "Logout", &service.LogoutRequest{AccessToken: c.own.access})
	require.NoError(t, err)
}

// TestOwnSessions_AnotherAccountRefused: the same user is refused another
// account's session by each verb, and that session stands.
func TestOwnSessions_AnotherAccountRefused(t *testing.T) {
	for _, v := range callerVerbs() {
		if v.selfOnly {
			continue // the request names nobody
		}
		t.Run(v.name(), func(t *testing.T) {
			c := newCallerFixture(t)
			out, err := c.call(userRoleContext(), v, callerForeignID, "10002")
			requireDenied(t, err)
			assert.Nil(t, out)
			c.requireUntouched()
		})
	}
}
