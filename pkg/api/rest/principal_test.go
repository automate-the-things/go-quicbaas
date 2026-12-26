//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package rest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ctxWithTestSubject returns a context carrying an authenticated Subject
// exactly as the production authz middleware injects it (injectPrincipal ->
// auth.SubjectIntoContext). All REST handler tests must use this instead of
// ad-hoc context keys. userID is both the login name and the verified
// account, as for a bearer token whose sub and uid agree.
func ctxWithTestSubject(parent context.Context, userID, tenantID string) context.Context {
	subject := interfaces.Subject{
		ID:            userID,
		TenantID:      tenantID,
		Authenticated: true,
	}
	// A numeric login name is also the verified user id, as a token minted
	// for that account would carry it in its uid claim.
	if uid, err := strconv.ParseUint(userID, 10, 64); err == nil {
		subject.UserID = uid
	}
	return auth.SubjectIntoContext(parent, subject)
}

// ctxWithTestUser is ctxWithTestSubject for handlers that act on the
// caller's verified qrdb user id (Subject.UserID) rather than the login name.
func ctxWithTestUser(parent context.Context, userID uint64, tenantID string) context.Context {
	return auth.SubjectIntoContext(parent, interfaces.Subject{
		ID:            strconv.FormatUint(userID, 10),
		UserID:        userID,
		TenantID:      tenantID,
		Authenticated: true,
	})
}

// newSystemRequest is httptest.NewRequest with the system tenant bound, as
// the auth middleware binds it for a platform caller: the AdminManager
// refuses a request with no tenant (#2861).
func newSystemRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	return req.WithContext(tenantctx.WithSystem(req.Context()))
}

func TestRequireSubject_Authenticated(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(ctxWithTestSubject(req.Context(), "30001", "t1"))
	w := httptest.NewRecorder()

	subject, ok := requireSubject(w, req)
	require.True(t, ok)
	assert.Equal(t, "30001", subject.ID)
	assert.Equal(t, "t1", subject.TenantID)
}

func TestRequireSubject_MissingPrincipal(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	w := httptest.NewRecorder()

	_, ok := requireSubject(w, req)
	assert.False(t, ok)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "user not authenticated")
}

func TestRequireSubject_UnauthenticatedSubject(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(auth.SubjectIntoContext(req.Context(),
		interfaces.Subject{ID: "u1", Authenticated: false}))
	w := httptest.NewRecorder()

	_, ok := requireSubject(w, req)
	assert.False(t, ok)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestRequireSubject_EmptySubjectID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(ctxWithTestSubject(req.Context(), "", "t1"))
	w := httptest.NewRecorder()

	_, ok := requireSubject(w, req)
	assert.False(t, ok)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestRequireTenantSubject_WithTenant(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(ctxWithTestSubject(req.Context(), "30001", "t1"))
	w := httptest.NewRecorder()

	subject, ok := requireTenantSubject(w, req)
	require.True(t, ok)
	assert.Equal(t, "t1", subject.TenantID)
}

func TestRequireTenantSubject_MissingTenant(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(ctxWithTestSubject(req.Context(), "30001", ""))
	w := httptest.NewRecorder()

	_, ok := requireTenantSubject(w, req)
	assert.False(t, ok)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tenant ID is required")
}

func TestRequireTenantSubject_MissingPrincipal(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	w := httptest.NewRecorder()

	_, ok := requireTenantSubject(w, req)
	assert.False(t, ok)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestRequireTenantSubject_SystemTenantRejected proves a principal carrying
// the literal system tenant is rejected exactly like an empty TenantID: the
// system tenant is the structurally privileged platform scope, not an
// isolated tenant namespace, so tenant-scoped handlers (e.g. sessions) must
// never treat it as "has a tenant".
func TestRequireTenantSubject_SystemTenantRejected(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(ctxWithTestSubject(req.Context(), "u1", qrdbsdk.SystemTenantID))
	w := httptest.NewRecorder()

	_, ok := requireTenantSubject(w, req)
	assert.False(t, ok)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tenant ID is required")
}

// TestRequireTenantSubject_OrdinaryTenantStillIsolated proves the system-tenant
// carve-out does not widen ordinary tenants' reach: a lookalike ID that merely
// shares the "system" prefix is still an ordinary, isolated tenant and passes
// the gate normally.
func TestRequireTenantSubject_OrdinaryTenantStillIsolated(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(ctxWithTestSubject(req.Context(), "30001", "system-2"))
	w := httptest.NewRecorder()

	subject, ok := requireTenantSubject(w, req)
	require.True(t, ok)
	assert.Equal(t, "system-2", subject.TenantID)
}

func TestQueryIdentityMatches_NoParams(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	w := httptest.NewRecorder()

	assert.True(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "u1", TenantID: "t1", Authenticated: true}, unusedCallerAccount(t)))
}

func TestQueryIdentityMatches_MatchingParams(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=u1&tenant_id=t1", nil)
	w := httptest.NewRecorder()

	assert.True(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "u1", TenantID: "t1", Authenticated: true}, unusedCallerAccount(t)))
}

func TestQueryIdentityMatches_UserMismatch(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=victim", nil)
	w := httptest.NewRecorder()

	assert.False(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "u1", TenantID: "t1", Authenticated: true}, unusedCallerAccount(t)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "user_id parameter does not match")
}

func TestQueryIdentityMatches_TenantMismatch(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?tenant_id=other", nil)
	w := httptest.NewRecorder()

	assert.False(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "u1", TenantID: "t1", Authenticated: true}, unusedCallerAccount(t)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "tenant_id parameter does not match")
}

// The platform mints two first-class identifiers for a principal: the stable
// subject ID (token sub) and the username claim. A self-reference with either
// representation must pass.
func TestQueryIdentityMatches_UsernameRepresentation(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=admin", nil)
	w := httptest.NewRecorder()

	assert.True(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "9b2f2c1e-uuid", Username: "admin", TenantID: "t1", Authenticated: true}, unusedCallerAccount(t)))
}

// A foreign identity is still hard-403 even when the Subject carries a
// username: neither representation of the principal matches.
func TestQueryIdentityMatches_ForeignUserWithUsername(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=victim", nil)
	w := httptest.NewRecorder()

	assert.False(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "9b2f2c1e-uuid", Username: "admin", TenantID: "t1", Authenticated: true}, unusedCallerAccount(t)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "user_id parameter does not match")
}

// An empty Subject.Username never matches: only the subject ID counts.
func TestQueryIdentityMatches_EmptyUsernameNoMatch(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=admin", nil)
	w := httptest.NewRecorder()

	assert.False(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "9b2f2c1e-uuid", Username: "", TenantID: "t1", Authenticated: true}, unusedCallerAccount(t)))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestSubjectUserMatches(t *testing.T) {
	subject := interfaces.Subject{ID: "uuid-1", Username: "alice"}

	assert.True(t, subjectUserMatches(subject, "uuid-1"))
	assert.True(t, subjectUserMatches(subject, "alice"))
	assert.False(t, subjectUserMatches(subject, "bob"))
	assert.False(t, subjectUserMatches(subject, ""))
	assert.False(t, subjectUserMatches(interfaces.Subject{ID: "uuid-1"}, "alice"))
}

// unusedCallerAccount fails the test if the user_id check resolves the
// caller when the query alone settles the answer.
func unusedCallerAccount(t *testing.T) callerAccountFunc {
	t.Helper()
	return func() (uint64, bool) {
		t.Error("caller account resolved for a query that needs no resolution")
		return 0, false
	}
}

// A username login carries the name in the subject; the caller's own
// numeric account ID must still be accepted as their user_id.
func TestQueryIdentityMatches_OwnAccountIDUnderUsernameLogin(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=30001", nil)
	w := httptest.NewRecorder()

	assert.True(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "alice", Username: "alice", TenantID: "t1", Authenticated: true},
		resolvedCallerAccount(30001)))
}

func TestQueryIdentityMatches_ForeignAccountIDUnderUsernameLogin(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=30002", nil)
	w := httptest.NewRecorder()

	assert.False(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "alice", Username: "alice", TenantID: "t1", Authenticated: true},
		resolvedCallerAccount(30001)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "user_id parameter does not match")
}

// A resolution failure is never a match: the resolver's own response stands.
func TestQueryIdentityMatches_ResolverFailureIsRefused(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=30001", nil)
	w := httptest.NewRecorder()
	failing := func() (uint64, bool) {
		RespondIAMError(w, req, http.StatusForbidden, NewIAMAPIError(ErrForbidden, "caller is not a user"))
		return 0, false
	}

	assert.False(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "alice", Username: "alice", TenantID: "t1", Authenticated: true},
		failing))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "caller is not a user")
}

// An account go-qrdb resolved reaches its own record by its name and by its id.
// Another account whose username is that id is refused under it: a numeric
// user_id names an account id, never a username.
func TestQueryIdentityMatches_ResolvedAccountByNameAndID(t *testing.T) {
	const ownerID, namesakeID uint64 = 30001, 30002
	ownerIDText := strconv.FormatUint(ownerID, 10)
	cases := map[string]struct {
		accountID uint64
		username  string
		userID    string
		want      bool
	}{
		"owner by name":                       {accountID: ownerID, username: "alice", userID: "alice", want: true},
		"owner by id":                         {accountID: ownerID, username: "alice", userID: ownerIDText, want: true},
		"owner under another name":            {accountID: ownerID, username: "alice", userID: "bob"},
		"account named as the owner's id":     {accountID: namesakeID, username: ownerIDText, userID: ownerIDText},
		"account named so, by its own id":     {accountID: namesakeID, username: ownerIDText, userID: strconv.FormatUint(namesakeID, 10), want: true},
		"account named so, by the owner name": {accountID: namesakeID, username: ownerIDText, userID: "alice"},
	}
	credentials := map[string]func(uint64, string) *qrdbsdk.Identity{
		"certificate": func(uint64, string) *qrdbsdk.Identity { return &qrdbsdk.Identity{TenantID: "t1"} },
		"token": func(id uint64, name string) *qrdbsdk.Identity {
			return auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: name, UserID: id, TenantID: "t1"}, id)
		},
	}
	srv := newModuleSupportServer(t)
	for name, tc := range cases {
		for credential, build := range credentials {
			t.Run(name+"/"+credential, func(t *testing.T) {
				identity := build(tc.accountID, tc.username)
				identity.BindUser(tc.accountID, tc.username)
				req := httptest.NewRequest(http.MethodGet, "/x?user_id="+tc.userID, nil)
				w := httptest.NewRecorder()

				var matched bool
				srv.projectQRDBIdentity(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					subject, ok := requireSubject(w, r)
					require.True(t, ok)
					assert.Equal(t, tc.username, GetUsername(r.Context()))
					assert.Equal(t, tc.accountID, subject.UserID)
					matched = queryIdentityMatches(w, r, subject, resolvedCallerAccount(subject.UserID))
				})).ServeHTTP(w, req.WithContext(qrdbsdk.WithIdentity(req.Context(), identity)))

				assert.Equal(t, tc.want, matched)
				if !tc.want {
					assert.Equal(t, http.StatusForbidden, w.Code)
				}
			})
		}
	}
}

// A tenant_id mismatch is still refused after the user_id matched by account.
func TestQueryIdentityMatches_OwnAccountIDWithForeignTenant(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x?user_id=30001&tenant_id=other", nil)
	w := httptest.NewRecorder()

	assert.False(t, queryIdentityMatches(w, req,
		interfaces.Subject{ID: "alice", Username: "alice", TenantID: "t1", Authenticated: true},
		resolvedCallerAccount(30001)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "tenant_id parameter does not match")
}

func TestCallerAccountMatches(t *testing.T) {
	matched, ok := callerAccountMatches("30001", resolvedCallerAccount(30001))
	assert.True(t, matched)
	assert.True(t, ok)

	matched, ok = callerAccountMatches("0", unusedCallerAccount(t))
	assert.False(t, matched)
	assert.True(t, ok)

	matched, ok = callerAccountMatches("bob", unusedCallerAccount(t))
	assert.False(t, matched)
	assert.True(t, ok)
}
