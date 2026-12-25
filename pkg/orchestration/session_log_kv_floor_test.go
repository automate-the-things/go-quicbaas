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
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// createWindowKV runs between once, just before the first create-if-absent of
// an event key, so a test can put another node's writes inside that window.
type createWindowKV struct {
	interfaces.KVStore
	between func()
	armed   atomic.Bool
}

func (k *createWindowKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if strings.Contains(key, "/events/") && k.armed.CompareAndSwap(true, false) {
		k.between()
	}
	return forwardPutIfAbsent(ctx, k.KVStore, key, value)
}

func (k *createWindowKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return forwardCompareAndSwap(ctx, k.KVStore, key, expected, next)
}

func (k *createWindowKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return forwardCompareAndDelete(ctx, k.KVStore, key, expected)
}

// Node A validates sequence 2 and pauses before storing it. Node B, a second
// log over the same store, appends 2 and then a prompt whose retention prunes
// it, freeing the key. A's write must not land in the pruned history: the
// append is refused as a gap, the key stays free, and the log's tail is B's.
func TestKVSessionEventLog_PrunedSequenceIsNotReusedByAPausedWriter(t *testing.T) {
	const tenantID, sessionID = "tenant-floor", "s1"
	ctx := context.Background()
	shared := NewMemoryTaskKV()
	cfg := func(kv interfaces.KVStore) KVSessionEventLogConfig {
		return KVSessionEventLogConfig{KVStore: kv, Retention: SessionRetention{MaxTurns: 1}}
	}

	nodeB, err := NewKVSessionEventLog(cfg(shared))
	if err != nil {
		t.Fatalf("node B: %v", err)
	}
	if err := nodeB.PutMeta(ctx, &SessionMeta{SessionID: sessionID, TenantID: tenantID, Status: SessionStateActive}); err != nil {
		t.Fatalf("PutMeta: %v", err)
	}
	if err := nodeB.Append(ctx, &SessionEvent{SessionID: sessionID, TenantID: tenantID, Sequence: 1, Kind: KindPromptSubmitted}); err != nil {
		t.Fatalf("B append 1: %v", err)
	}

	var windowErr error
	window := &createWindowKV{KVStore: shared, between: func() {
		if windowErr = nodeB.Append(ctx, &SessionEvent{
			SessionID: sessionID, TenantID: tenantID, Sequence: 2, Kind: KindAssistantChunk,
		}); windowErr != nil {
			return
		}
		windowErr = nodeB.Append(ctx, &SessionEvent{
			SessionID: sessionID, TenantID: tenantID, Sequence: 3, Kind: KindPromptSubmitted,
		})
	}}
	window.armed.Store(true)
	nodeA, err := NewKVSessionEventLog(cfg(window))
	if err != nil {
		t.Fatalf("node A: %v", err)
	}

	appendErr := nodeA.Append(ctx, &SessionEvent{
		SessionID: sessionID, TenantID: tenantID, Sequence: 2, Kind: KindToolResult,
	})
	if windowErr != nil {
		t.Fatalf("node B inside the window: %v", windowErr)
	}
	if !errors.Is(appendErr, ErrSessionLogGap) {
		t.Fatalf("A's append of a pruned sequence = %v, want ErrSessionLogGap", appendErr)
	}

	events, _, err := nodeB.Range(ctx, tenantID, sessionID, 1, 0)
	if err != nil {
		t.Fatalf("Range: %v", err)
	}
	if len(events) != 1 || events[0].Sequence != 3 || events[0].Kind != KindPromptSubmitted {
		t.Fatalf("retained history = %+v, want only B's prompt at 3", events)
	}
	if latest, err := nodeA.LatestSequence(ctx, tenantID, sessionID); err != nil || latest != 3 {
		t.Fatalf("LatestSequence = %d, %v; want 3", latest, err)
	}
	// A retries at the true tail.
	if err := AppendNextSessionEvent(ctx, nodeA, &SessionEvent{SessionID: sessionID, TenantID: tenantID, Kind: KindToolResult}); err != nil {
		t.Fatalf("A's retry: %v", err)
	}
	if latest, _ := nodeA.LatestSequence(ctx, tenantID, sessionID); latest != 4 {
		t.Fatalf("after A's retry the tail is %d, want 4", latest)
	}
}

// DeleteSession removes the retention floor with the transcript, so a session
// id reused later starts clean.
func TestKVSessionEventLog_DeleteSessionRemovesTheFloor(t *testing.T) {
	const tenantID, sessionID = "tenant-floor", "s2"
	ctx := context.Background()
	log, err := NewKVSessionEventLog(KVSessionEventLogConfig{KVStore: NewMemoryTaskKV(), Retention: SessionRetention{MaxTurns: 1}})
	if err != nil {
		t.Fatalf("NewKVSessionEventLog: %v", err)
	}
	if err := log.PutMeta(ctx, &SessionMeta{SessionID: sessionID, TenantID: tenantID, Status: SessionStateActive}); err != nil {
		t.Fatalf("PutMeta: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := AppendNextSessionEvent(ctx, log, &SessionEvent{SessionID: sessionID, TenantID: tenantID, Kind: KindPromptSubmitted}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	if _, floor, err := log.readFloor(ctx, tenantID, sessionID); err != nil || floor != 3 {
		t.Fatalf("floor after pruning = %d, %v; want 3", floor, err)
	}
	if err := log.DeleteSession(ctx, tenantID, sessionID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if raw, floor, err := log.readFloor(ctx, tenantID, sessionID); err != nil || raw != nil || floor != 0 {
		t.Fatalf("floor after delete = %d (%q), %v; want none", floor, raw, err)
	}
}
