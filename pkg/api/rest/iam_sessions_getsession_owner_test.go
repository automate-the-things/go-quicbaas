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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// TestGetSession_ChecksTheOwnerBeforeItDeletes: the session manager's Get
// deletes an expired record, a read that also deletes, so the handler reads
// without it. Another account's session is refused, expired or not, and no
// read removes a record; the caller's own expired session answers that it is
// expired.
func TestGetSession_ChecksTheOwnerBeforeItDeletes(t *testing.T) {
	now := time.Now().UTC()
	live := iam.SessionExt{Created: now, LastActive: now, ExpiresAt: now.Add(24 * time.Hour)}
	expired := iam.SessionExt{Created: now.Add(-2 * time.Hour), LastActive: now, ExpiresAt: now.Add(-time.Hour)}

	for _, tc := range []struct {
		name       string
		record     iam.SessionExt
		userID     uint64
		tenantID   string
		wantStatus int
		wantText   string
	}{
		{"own live", live, 30001, "t1", http.StatusOK, "sess-1"},
		{"own expired", expired, 30001, "t1", http.StatusForbidden, "session expired"},
		{"another account live", live, 40001, "t1", http.StatusForbidden, "access denied"},
		{"another account expired", expired, 40001, "t1", http.StatusForbidden, "access denied"},
		{"another tenant expired", expired, 30001, "t2", http.StatusForbidden, "access denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := iam.NewMemorySessionExtStorage()
			mgr, err := iam.NewSessionManager(iam.WithSessionStorage(storage))
			require.NoError(t, err)
			record := tc.record
			record.ID, record.UserID, record.TenantID = "sess-1", tc.userID, tc.tenantID
			record.TokenHash = "hash-1"
			require.NoError(t, storage.Create(context.Background(), &record))

			svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())}
			handler, cleanup := setupHandlerWithService(t, svc)
			defer cleanup()
			req := withChiParams(
				httptest.NewRequest(http.MethodGet, "/api/v1/iam/sessions/sess-1", nil).
					WithContext(ctxWithTestSubject(context.Background(), "30001", "t1")),
				map[string]string{"id": "sess-1"},
			)
			w := httptest.NewRecorder()

			handler.GetSession(w, req)

			assert.Equal(t, tc.wantStatus, w.Code, "body: %s", w.Body.String())
			assert.Contains(t, w.Body.String(), tc.wantText)
			_, err = storage.Get(context.Background(), "sess-1")
			assert.NoError(t, err, "a read must leave the record as it was")
		})
	}
}
