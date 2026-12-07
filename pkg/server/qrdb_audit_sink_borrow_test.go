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

package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// closeTrackingSink wraps a ring buffer and refuses events once closed, as
// a real file sink does.
type closeTrackingSink struct {
	qrdbsdk.NodeAuditLogger
	closed atomic.Bool
}

func (c *closeTrackingSink) Emit(ctx context.Context, ev qrdbsdk.NodeAuditEvent) error {
	if c.closed.Load() {
		return errors.New("audit sink closed")
	}
	return c.NodeAuditLogger.Emit(ctx, ev)
}

func (c *closeTrackingSink) Close() error {
	c.closed.Store(true)
	return c.NodeAuditLogger.Close()
}

// TestGetQRDBAuditSink_ReturnsBorrowedHandle: the server owns its audit
// sink. A caller that closes the handle GetQRDBAuditSink gave it must not
// stop auditing for the whole server.
func TestGetQRDBAuditSink_ReturnsBorrowedHandle(t *testing.T) {
	srv := withTempServer(t)
	require.Nil(t, srv.GetQRDBAuditSink(), "no handle before the node sink exists")

	live := &closeTrackingSink{NodeAuditLogger: qrdbsdk.NewAuditRingBuffer(16)}
	srv.qrdbAuditSink = live

	h := srv.GetQRDBAuditSink()
	require.NotNil(t, h)
	ctx := context.Background()
	ev := qrdbsdk.NodeAuditEvent{
		Timestamp: time.Now().UTC(), Actor: "alice", TenantID: "tenant-a",
		Resource: "kv", Action: "put", Outcome: "success",
	}
	require.NoError(t, h.Emit(ctx, ev), "the borrowed handle forwards to the live sink")

	require.NoError(t, h.Close())
	require.False(t, live.closed.Load(), "closing the borrowed handle must not close the server's sink")
	require.NoError(t, srv.qrdbAuditSink.Emit(ctx, ev), "the server's sink still accepts events")

	page, err := srv.qrdbAuditSink.Query(ctx, qrdbsdk.NodeAuditFilter{})
	require.NoError(t, err)
	require.Len(t, page.Events, 2, "both events reached the server's sink")
}
