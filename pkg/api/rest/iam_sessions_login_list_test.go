//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

func (s *sessionEndTokenStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*iam.Token, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
}

func (f *sessionEndFixture) getList() *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.handler.ListSessions(w, httptest.NewRequest(http.MethodGet, "/api/v1/iam/sessions", nil).WithContext(sessionEndCaller()))
	return w
}

// list returns the IDs of the sessions the caller is shown.
func (f *sessionEndFixture) list() []string {
	f.t.Helper()
	w := f.getList()
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	require.NoError(f.t, json.Unmarshal(w.Body.Bytes(), &body))
	ids := make([]string, 0, len(body.Sessions))
	for _, session := range body.Sessions {
		ids = append(ids, session.ID)
	}
	return ids
}

func (f *sessionEndFixture) get(sessionID string) *httptest.ResponseRecorder {
	f.t.Helper()
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", sessionID)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/iam/sessions/"+sessionID, nil)
	w := httptest.NewRecorder()
	f.handler.GetSession(w, r.WithContext(context.WithValue(sessionEndCaller(), chi.RouteCtxKey, rctx)))
	return w
}

// A session that only a login created is listed, read by the ID from the list
// and ended by it; an ended one and another account's are not listed.
func TestRESTSessionList_LoginWithoutRecord(t *testing.T) {
	f := newSessionEndFixture(t)
	access, refresh := f.login(logoutSubject, logoutUserID, "sid-a")
	f.login(sessionEndOtherSubject, sessionEndOtherUserID, "sid-o")

	ids := f.list()
	require.Len(t, ids, 1)
	w := f.get(ids[0])
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"id":"`+ids[0]+`"`)
	refresh = f.requireLive("listed session", access, refresh)

	ids = f.list()
	require.Len(t, ids, 1, "a renewed login is one session")
	w = f.revoke(ids[0])
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	f.requireEnded("session ended by its listed ID", access, refresh)
	assert.Empty(t, f.list())
}

// Another account's login is not found by the single read.
func TestRESTSessionList_AnotherAccountsLoginNotFound(t *testing.T) {
	f := newSessionEndFixture(t)
	f.login(sessionEndOtherSubject, sessionEndOtherUserID, "sid-o")
	w := f.get("sid-o")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

// A token store that fails is an error with no cause in it, not a short list.
func TestRESTSessionList_StoreErrorFails(t *testing.T) {
	f := newSessionEndFixture(t)
	f.record(logoutTenant+".sid-r", logoutTenant, logoutUserID)
	f.tokens.listErr = stderrors.New("shard-9 down")
	w := f.getList()
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "shard-9")
}
