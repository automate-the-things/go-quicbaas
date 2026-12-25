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

package orchestration

import (
	"context"
	"errors"
	"testing"
)

// TestKVSessionEventLog_DelayedMetaRollCannotReopenAClosedSession puts a
// second node's close exactly inside the first node's metadata roll: node A
// has stored an ordinary event and read OPEN metadata; node B, a second log
// over the same KV store, finds that event, appends the ending and closes the
// record; only then does A write. A's stale OPEN snapshot must not land, so
// the terminal gate stays shut to ordinary events.
func TestKVSessionEventLog_DelayedMetaRollCannotReopenAClosedSession(t *testing.T) {
	const tenantID, sessionID = "tenant-race", "s1"
	ctx := context.Background()
	shared := NewMemoryTaskKV()

	nodeB, err := NewKVSessionEventLog(KVSessionEventLogConfig{KVStore: shared})
	if err != nil {
		t.Fatalf("node B: %v", err)
	}
	if err := nodeB.PutMeta(ctx, &SessionMeta{SessionID: sessionID, TenantID: tenantID, Status: SessionStateActive}); err != nil {
		t.Fatalf("PutMeta: %v", err)
	}

	var closeErr error
	window := newSwapWindowKV(shared, func() {
		// Node B: the ordinary event A stored is already visible (tailFrom),
		// so the ending lands after it.
		if closeErr = AppendNextSessionEvent(ctx, nodeB, &SessionEvent{
			SessionID: sessionID, TenantID: tenantID,
			Kind: KindSessionClosed, Closed: &SessionClosedPayload{Reason: "operator"},
		}); closeErr != nil {
			return
		}
		meta, err := nodeB.GetMeta(ctx, tenantID, sessionID)
		if err != nil {
			closeErr = err
			return
		}
		meta.Status = SessionStateClosed
		closeErr = nodeB.PutMeta(ctx, meta)
	})
	nodeA, err := NewKVSessionEventLog(KVSessionEventLogConfig{KVStore: window})
	if err != nil {
		t.Fatalf("node A: %v", err)
	}

	if err := AppendNextSessionEvent(ctx, nodeA, &SessionEvent{
		SessionID: sessionID, TenantID: tenantID,
		Kind: KindPromptSubmitted, Prompt: &PromptSubmittedPayload{Prompt: "work"},
	}); err != nil {
		t.Fatalf("node A append: %v", err)
	}
	if window.armed.Load() {
		t.Fatal("node A never reached its guarded metadata write")
	}
	if closeErr != nil {
		t.Fatalf("node B close: %v", closeErr)
	}

	meta, err := nodeB.GetMeta(ctx, tenantID, sessionID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if meta.Status != SessionStateClosed {
		t.Fatalf("status = %q after the delayed roll, want %q: the stale snapshot reopened the session",
			meta.Status, SessionStateClosed)
	}
	if meta.LatestSequence != 2 {
		t.Fatalf("latest sequence hint = %d, want 2 (the ending)", meta.LatestSequence)
	}

	err = AppendNextSessionEvent(ctx, nodeB, &SessionEvent{
		SessionID: sessionID, TenantID: tenantID,
		Kind: KindPromptSubmitted, Prompt: &PromptSubmittedPayload{Prompt: "after the end"},
	})
	if !errors.Is(err, ErrSessionLogConcluded) {
		t.Fatalf("append after session_closed = %v, want ErrSessionLogConcluded", err)
	}
}
