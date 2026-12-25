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
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// metaWriteFailsOnceKV refuses the first metadata write after it is armed,
// the way a store briefly unavailable to one roll does.
type metaWriteFailsOnceKV struct {
	interfaces.KVStore
	armed atomic.Bool
}

var errMetaWriteRefused = errors.New("meta write refused")

func (k *metaWriteFailsOnceKV) refuse(key string) bool {
	return strings.HasSuffix(key, "/meta") && k.armed.CompareAndSwap(true, false)
}

func (k *metaWriteFailsOnceKV) Put(ctx context.Context, key string, value []byte) error {
	if k.refuse(key) {
		return errMetaWriteRefused
	}
	return k.KVStore.Put(ctx, key, value)
}

func (k *metaWriteFailsOnceKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return forwardPutIfAbsent(ctx, k.KVStore, key, value)
}

func (k *metaWriteFailsOnceKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if k.refuse(key) {
		return false, errMetaWriteRefused
	}
	return forwardCompareAndSwap(ctx, k.KVStore, key, expected, next)
}

// The first prompt is stored but its metadata roll fails. The next roll must
// recover that prompt's turn boundary, so retention later prunes it: without
// the recovery a later prompt became the first recorded turn and the first
// one stayed readable past the tenant's retention bound.
func TestKVSessionEventLog_MetaRollRecoversAMissedTurnBoundary(t *testing.T) {
	const tenantID, sessionID = "tenant-turns", "s1"
	ctx := context.Background()
	kv := &metaWriteFailsOnceKV{KVStore: NewMemoryTaskKV()}
	log, err := NewKVSessionEventLog(KVSessionEventLogConfig{KVStore: kv, Retention: SessionRetention{MaxTurns: 1}})
	if err != nil {
		t.Fatalf("NewKVSessionEventLog: %v", err)
	}
	if err := log.PutMeta(ctx, &SessionMeta{SessionID: sessionID, TenantID: tenantID, Status: SessionStateActive}); err != nil {
		t.Fatalf("PutMeta: %v", err)
	}

	kv.armed.Store(true)
	for _, kind := range []SessionEventKind{KindPromptSubmitted, KindAssistantChunk} {
		if err := AppendNextSessionEvent(ctx, log, &SessionEvent{SessionID: sessionID, TenantID: tenantID, Kind: kind}); err != nil {
			t.Fatalf("append %s: %v", kind, err)
		}
	}
	if kv.armed.Load() {
		t.Fatal("the first metadata roll was never refused; the test did not exercise recovery")
	}
	meta, err := log.GetMeta(ctx, tenantID, sessionID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if !reflect.DeepEqual(meta.TurnStarts, []uint64{1}) || meta.OldestSequence != 1 {
		t.Fatalf("after recovery TurnStarts=%v OldestSequence=%d, want [1] and 1", meta.TurnStarts, meta.OldestSequence)
	}

	// The second prompt exceeds the one-turn bound: the recovered first turn
	// is pruned whole.
	if err := AppendNextSessionEvent(ctx, log, &SessionEvent{SessionID: sessionID, TenantID: tenantID, Kind: KindPromptSubmitted}); err != nil {
		t.Fatalf("append second prompt: %v", err)
	}
	events, _, err := log.Range(ctx, tenantID, sessionID, 1, 0)
	if err != nil {
		t.Fatalf("Range: %v", err)
	}
	if len(events) != 1 || events[0].Sequence != 3 {
		t.Fatalf("retained %d event(s) starting at %v, want only the second prompt at 3", len(events), events)
	}
	if meta, err = log.GetMeta(ctx, tenantID, sessionID); err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if !reflect.DeepEqual(meta.TurnStarts, []uint64{3}) || meta.OldestSequence != 3 {
		t.Fatalf("after pruning TurnStarts=%v OldestSequence=%d, want [3] and 3", meta.TurnStarts, meta.OldestSequence)
	}
}
