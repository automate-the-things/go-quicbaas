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

//go:build rest

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// TestListSessions_HonoursTheLimit: the caller's own list reads limit as the
// list of a named user does. Zero or absent is unlimited, and a negative or
// non-numeric value is a client error.
func TestListSessions_HonoursTheLimit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		query      string
		wantStatus int
		wantIDs    []string
	}{
		{"absent", "", http.StatusOK, []string{"s1", "s2", "s3"}},
		{"zero", "?limit=0", http.StatusOK, []string{"s1", "s2", "s3"}},
		{"truncates", "?limit=2", http.StatusOK, []string{"s1", "s2"}},
		{"above the count", "?limit=9", http.StatusOK, []string{"s1", "s2", "s3"}},
		{"with the caller's identity", "?limit=1&tenant_id=t1&user_id=30001", http.StatusOK, []string{"s1"}},
		{"negative", "?limit=-1", http.StatusBadRequest, nil},
		{"not a number", "?limit=abc", http.StatusBadRequest, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := &mockSessionManager{sessions: []*iam.SessionExt{
				{ID: "s1", UserID: 30001, TenantID: "t1"},
				{ID: "s2", UserID: 30001, TenantID: "t1"},
				{ID: "s3", UserID: 30001, TenantID: "t1"},
			}}
			svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())}
			handler, cleanup := setupHandlerWithService(t, svc)
			defer cleanup()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/iam/sessions"+tc.query, nil).
				WithContext(ctxWithTestSubject(context.Background(), "30001", "t1"))
			w := httptest.NewRecorder()

			handler.ListSessions(w, req)

			require.Equal(t, tc.wantStatus, w.Code, "body: %s", w.Body.String())
			if tc.wantStatus != http.StatusOK {
				assert.Contains(t, w.Body.String(), "invalid limit parameter")
				return
			}
			var body struct {
				Sessions []struct {
					ID string `json:"id"`
				} `json:"sessions"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			ids := make([]string, 0, len(body.Sessions))
			for _, session := range body.Sessions {
				ids = append(ids, session.ID)
			}
			assert.Equal(t, tc.wantIDs, ids)
		})
	}
}
