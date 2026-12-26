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

package iam

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const abandonRevokeFailure = "revoke refused at shard-3"

// abandonRevokeFailingStorage is token storage whose RevokeToken always fails.
type abandonRevokeFailingStorage struct {
	*MemoryStorage
}

func (s *abandonRevokeFailingStorage) RevokeToken(context.Context, string) error {
	return errors.New(abandonRevokeFailure)
}

// captureDefaultLog routes the default slog logger to a buffer for the test.
func captureDefaultLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// A token an abandoned refresh minted and could not revoke is logged with the
// operation, tenant, token ID and cause, so the orphan can be found; a revoke
// that succeeds logs nothing and leaves the token revoked.
func TestRevokeAbandoned_LogsAFailedRevoke(t *testing.T) {
	buf := captureDefaultLog(t)
	ctx := withTokenTenant(context.Background(), "acme")

	revokeAbandoned(ctx, &abandonRevokeFailingStorage{MemoryStorage: NewMemoryStorage()}, "acme", "jti-orphan", "session_refresh")
	out := buf.String()
	for _, want := range []string{"jti-orphan", "acme", "session_refresh", abandonRevokeFailure} {
		assert.Contains(t, out, want)
	}

	buf.Reset()
	storage := NewMemoryStorage()
	now := time.Now()
	require.NoError(t, storage.StoreToken(ctx, &Token{
		JTI: "jti-minted", Subject: "user-1", TenantID: "acme", UserID: 1,
		TokenType: TokenTypeAccess, Issued: now, Expires: now.Add(time.Hour),
	}))
	revokeAbandoned(ctx, storage, "acme", "jti-minted", "refresh_token_grant")
	assert.Empty(t, buf.String(), "a revoke that succeeds must not log")
	tok, err := storage.GetToken(ctx, "jti-minted")
	require.NoError(t, err)
	assert.True(t, tok.Revoked)
}
