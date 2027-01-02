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
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// TestRevokeSession_GetError covers the branch where mgr.Get returns an error
// before the ownership check in RevokeSession.
func TestRevokeSession_GetError(t *testing.T) {
	mgr := &mockSessionManager{getErr: stderrors.New("lookup failed")}
	svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())}
	handler, cleanup := setupHandlerWithService(t, svc)
	defer cleanup()

	ctx := ctxWithTestSubject(context.Background(), "30001", "t1")
	req := withChiParams(
		httptest.NewRequest(http.MethodDelete, "/x", nil).WithContext(ctx),
		map[string]string{"id": "sess-1"},
	)
	w := httptest.NewRecorder()

	handler.RevokeSession(w, req)
	assert.NotEqual(t, http.StatusNoContent, w.Code)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "lookup failed")
}

// TestRevokeSession_RevokeError covers the branch where mgr.Revoke fails after a
// successful ownership check.
func TestRevokeSession_RevokeError(t *testing.T) {
	mgr := &mockSessionManager{
		sessions:  []*iam.SessionExt{{ID: "sess-1", UserID: 30001, TenantID: "t1"}},
		revokeErr: stderrors.New("revoke failed"),
	}
	svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())}
	handler, cleanup := setupHandlerWithService(t, svc)
	defer cleanup()

	ctx := ctxWithTestSubject(context.Background(), "30001", "t1")
	req := withChiParams(
		httptest.NewRequest(http.MethodDelete, "/x", nil).WithContext(ctx),
		map[string]string{"id": "sess-1"},
	)
	w := httptest.NewRecorder()

	handler.RevokeSession(w, req)
	assert.NotEqual(t, http.StatusNoContent, w.Code)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "revoke failed")
}

// TestRevokeAllSessions_RevokeAllForUserError covers the no-except branch where
// deleting a session record of the caller returns an error.
func TestRevokeAllSessions_RevokeAllForUserError(t *testing.T) {
	mgr := &mockSessionManager{
		sessions:  []*iam.SessionExt{{ID: "sess-1", UserID: 30001, TenantID: "t1"}},
		revokeErr: stderrors.New("bulk revoke failed"),
	}
	svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())}
	handler, cleanup := setupHandlerWithService(t, svc)
	defer cleanup()

	ctx := ctxWithTestSubject(context.Background(), "30001", "t1")
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/iam/sessions", nil).WithContext(ctx)
	w := httptest.NewRecorder()

	handler.RevokeAllSessions(w, req)
	assert.NotEqual(t, http.StatusNoContent, w.Code)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "bulk revoke failed")
}

// TestRevokeAllSessions_RevokeAllExceptError covers the except branch where
// deleting another session record fails after the ownership check passes.
func TestRevokeAllSessions_RevokeAllExceptError(t *testing.T) {
	mgr := &mockSessionManager{
		sessions: []*iam.SessionExt{
			{ID: "keep", UserID: 30001, TenantID: "t1"},
			{ID: "other", UserID: 30001, TenantID: "t1"},
		},
		revokeErr: stderrors.New("revoke except failed"),
	}
	svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())}
	handler, cleanup := setupHandlerWithService(t, svc)
	defer cleanup()

	ctx := ctxWithTestSubject(context.Background(), "30001", "t1")
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/iam/sessions?except=keep", nil).WithContext(ctx)
	w := httptest.NewRecorder()

	handler.RevokeAllSessions(w, req)
	assert.NotEqual(t, http.StatusNoContent, w.Code)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "revoke except failed")
}

// TestRevokeOtherSessions_GetError covers the branch where the current-session
// lookup fails in RevokeOtherSessions.
func TestRevokeOtherSessions_GetError(t *testing.T) {
	mgr := &mockSessionManager{getErr: stderrors.New("lookup failed")}
	svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())}
	handler, cleanup := setupHandlerWithService(t, svc)
	defer cleanup()

	ctx := ctxWithTestSubject(context.Background(), "30001", "t1")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/sessions/revoke-others",
		strings.NewReader(`{"keep_session_id":"current"}`)).WithContext(ctx)
	w := httptest.NewRecorder()

	handler.RevokeOtherSessions(w, req)
	assert.NotEqual(t, http.StatusOK, w.Code)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "lookup failed")
}
