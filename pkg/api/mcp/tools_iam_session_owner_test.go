//go:build mcp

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

package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestCallerSession_ChecksTheOwnerBeforeItDeletes: the session manager's Get
// deletes an expired record, a read that also deletes, so get and touch read
// without it. Another account's session is refused, expired or not, and its
// record stands; the caller's own expired session answers that it is
// expired. The answers are those of the REST GetSession handler.
func TestCallerSession_ChecksTheOwnerBeforeItDeletes(t *testing.T) {
	now := time.Now().UTC()
	live := iam.SessionExt{Created: now, LastActive: now, ExpiresAt: now.Add(24 * time.Hour)}
	expired := iam.SessionExt{Created: now.Add(-2 * time.Hour), LastActive: now, ExpiresAt: now.Add(-time.Hour)}
	refused := func(t *testing.T, err error) { requireForbidden(t, err) }
	isExpired := func(t *testing.T, err error) { require.ErrorIs(t, err, iam.ErrSessionExpired) }
	answered := func(t *testing.T, err error) { require.NoError(t, err) }

	tools := map[string]func(*ToolRegistry) (interface{}, error){
		"get": func(reg *ToolRegistry) (interface{}, error) {
			return reg.executeIAMSessionGet(sessionCallerCtx(), map[string]interface{}{"session_id": "sess-1"})
		},
		"touch": func(reg *ToolRegistry) (interface{}, error) {
			return reg.executeIAMSessionTouch(sessionCallerCtx(), map[string]interface{}{"session_id": "sess-1"})
		},
	}
	for _, tc := range []struct {
		name     string
		record   iam.SessionExt
		userID   uint64
		tenantID string
		check    func(*testing.T, error)
	}{
		{"own live", live, mcpEndUserID, sessionCallerTenant, answered},
		{"own expired", expired, mcpEndUserID, sessionCallerTenant, isExpired},
		{"another account live", live, mcpEndOtherUserID, sessionCallerTenant, refused},
		{"another account expired", expired, mcpEndOtherUserID, sessionCallerTenant, refused},
		{"another tenant expired", expired, mcpEndUserID, "tenant-2", refused},
	} {
		for tool, call := range tools {
			t.Run(tool+"/"+tc.name, func(t *testing.T) {
				storage := iam.NewMemorySessionExtStorage()
				mgr, err := iam.NewSessionManager(iam.WithSessionStorage(storage))
				require.NoError(t, err)
				record := tc.record
				record.ID, record.UserID, record.TenantID = "sess-1", tc.userID, tc.tenantID
				record.TokenHash = "hash-1"
				require.NoError(t, storage.Create(context.Background(), &record))

				_, err = call(newSessionRegistry(t, mgr))

				tc.check(t, err)
				_, err = storage.Get(context.Background(), "sess-1")
				assert.NoError(t, err, "a read must leave the record as it was")
			})
		}
	}
}
