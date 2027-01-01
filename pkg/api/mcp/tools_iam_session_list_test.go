//go:build mcp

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

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

func (s *mcpEndTokenStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*iam.Token, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
}

// list returns the IDs of the sessions the caller is shown.
func (f *mcpEndFixture) list() []string {
	f.t.Helper()
	result, err := f.reg.executeIAMSessionList(sessionCallerCtx(), map[string]interface{}{})
	require.NoError(f.t, err)
	raw, err := json.Marshal(result)
	require.NoError(f.t, err)
	var body struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	require.NoError(f.t, json.Unmarshal(raw, &body))
	ids := make([]string, 0, len(body.Sessions))
	for _, session := range body.Sessions {
		ids = append(ids, session.ID)
	}
	return ids
}

func (f *mcpEndFixture) get(sid string) (interface{}, error) {
	return f.reg.executeIAMSessionGet(sessionCallerCtx(), map[string]interface{}{"session_id": sid})
}

// A session that only a login created is listed, read by the ID from the list
// and ended by it; an ended one and another account's are not listed.
func TestMCPSessionList_LoginWithoutRecord(t *testing.T) {
	f := newMCPEndFixture(t)
	access, refresh := f.login(mcpEndSubject, mcpEndUserID, "sid-a")
	f.login(mcpEndOtherSubject, mcpEndOtherUserID, "sid-o")

	ids := f.list()
	require.Len(t, ids, 1)
	got, err := f.get(ids[0])
	require.NoError(t, err)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"id":"`+ids[0]+`"`)
	refresh = f.requireLive("listed session", access, refresh)

	ids = f.list()
	require.Len(t, ids, 1, "a renewed login is one session")
	result, err := f.revoke(ids[0])
	requireRevoked(t, result, err)
	f.requireEnded("session ended by its listed ID", access, refresh)
	assert.Empty(t, f.list())
}

// Another account's login is not found by the single read.
func TestMCPSessionList_AnotherAccountsLoginNotFound(t *testing.T) {
	f := newMCPEndFixture(t)
	f.login(mcpEndOtherSubject, mcpEndOtherUserID, "sid-o")
	_, err := f.get("sid-o")
	requireErrorCode(t, err, qberrors.ErrNotFound)
}

// A token store that fails is an error with no cause in it, not a short list.
func TestMCPSessionList_StoreErrorFails(t *testing.T) {
	f := newMCPEndFixture(t)
	f.record(sessionCallerTenant+".sid-r", sessionCallerTenant, mcpEndUserID)
	f.tokens.listErr = errors.New("shard-9 down")
	result, err := f.reg.executeIAMSessionList(sessionCallerCtx(), map[string]interface{}{})
	assert.Nil(t, result)
	requireErrorCode(t, err, qberrors.ErrInternal)
	assert.NotContains(t, err.Error(), "shard-9")
}
