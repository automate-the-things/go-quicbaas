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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

func TestNodeAuditLogger_LogKeyUse_RoundTrip(t *testing.T) {
	l := newTestNodeAuditLogger()
	require.NoError(t, l.LogKeyUse(context.Background(), KeyUse{
		Actor:      &AuditActor{UserID: "user-1"},
		TenantID:   "tenant-a",
		KeyID:      "data-key",
		KeyVersion: 3,
		Operation:  "encrypt",
		Outcome:    AuditOutcomeDenied,
	}))

	events, _, err := l.Query(context.Background(), &AuditFilter{TenantID: "tenant-a", Limit: 10})
	require.NoError(t, err)
	require.Len(t, events, 1)
	got := events[0]
	assert.Equal(t, "tenant-a", got.TenantID)
	assert.Equal(t, AuditEventKeyUse, got.EventType)
	assert.Equal(t, "user-1", got.Actor.UserID)
	assert.Equal(t, KeyUseResourceType, got.Resource.Type)
	assert.Equal(t, "data-key", got.Resource.ID)
	assert.Equal(t, "3", got.Details[KeyUseDetailKeyVersion])
	assert.Equal(t, "encrypt", got.Action)
	assert.Equal(t, AuditOutcomeDenied, got.Outcome)
	assert.False(t, got.Timestamp.IsZero())
}

func TestNodeAuditLogger_LogKeyUse_ReturnsTheWriteError(t *testing.T) {
	err := newFailingNodeAuditLogger().LogKeyUse(context.Background(), KeyUse{TenantID: "t1", KeyID: "k", Operation: "sign"})
	var writeErr *qrdbsdk.NodeAuditWriteError
	require.ErrorAs(t, err, &writeErr)
}
