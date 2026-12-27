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
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// prefixScanKV counts prefix scans, the cost a point read must not pay.
type prefixScanKV struct {
	interfaces.KVStore
	scans atomic.Int64
}

func (k *prefixScanKV) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	k.scans.Add(1)
	return k.KVStore.Scan(ctx, prefix, fn)
}

// The boot pass checks every closed session's ending inside the live-session
// restoration deadline, so reading that ending must cost a point read, not a
// scan of the whole transcript.
func TestSessionLogEnding_ReadsTheTerminalEventWithoutAScan(t *testing.T) {
	const tenantID, sessionID = "tenant-boot", "s1"
	ctx := context.Background()
	kv := &prefixScanKV{KVStore: NewMemoryTaskKV()}
	log, err := NewKVSessionEventLog(KVSessionEventLogConfig{KVStore: kv})
	if err != nil {
		t.Fatalf("NewKVSessionEventLog: %v", err)
	}
	if err := log.PutMeta(ctx, &SessionMeta{SessionID: sessionID, TenantID: tenantID, Status: SessionStateActive}); err != nil {
		t.Fatalf("PutMeta: %v", err)
	}
	for i := 0; i < 50; i++ {
		if err := AppendNextSessionEvent(ctx, log, &SessionEvent{
			SessionID: sessionID, TenantID: tenantID, Kind: KindPromptSubmitted,
		}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	kv.scans.Store(0)
	if _, ended, err := sessionLogEnding(ctx, log, tenantID, sessionID); err != nil || ended {
		t.Fatalf("open log: ended=%v err=%v, want not ended", ended, err)
	}
	if n := kv.scans.Load(); n != 0 {
		t.Fatalf("reading an open log's tail scanned the transcript %d time(s)", n)
	}

	if err := AppendNextSessionEvent(ctx, log, &SessionEvent{
		SessionID: sessionID, TenantID: tenantID,
		Kind: KindSessionClosed, Closed: &SessionClosedPayload{Reason: ConcludedByReconcile.String()},
	}); err != nil {
		t.Fatalf("append ending: %v", err)
	}
	kv.scans.Store(0)
	reason, ended, err := sessionLogEnding(ctx, log, tenantID, sessionID)
	if err != nil || !ended || reason != ConcludedByReconcile {
		t.Fatalf("closed log: reason=%q ended=%v err=%v, want %q", reason, ended, err, ConcludedByReconcile)
	}
	if n := kv.scans.Load(); n != 0 {
		t.Fatalf("reading the ending scanned the transcript %d time(s)", n)
	}
}

// A log without a point read still finds its ending, paging one event.
func TestSessionEventAt_FallsBackToARangeOfOne(t *testing.T) {
	const tenantID, sessionID = "tenant-boot", "s2"
	ctx := context.Background()
	kv, err := NewKVSessionEventLog(KVSessionEventLogConfig{KVStore: NewMemoryTaskKV()})
	if err != nil {
		t.Fatalf("NewKVSessionEventLog: %v", err)
	}
	var log SessionEventLog = struct{ SessionEventLog }{kv}
	for _, kind := range []SessionEventKind{KindPromptSubmitted, KindSessionClosed} {
		if err := AppendNextSessionEvent(ctx, log, &SessionEvent{SessionID: sessionID, TenantID: tenantID, Kind: kind}); err != nil {
			t.Fatalf("append %s: %v", kind, err)
		}
	}
	if _, ended, err := sessionLogEnding(ctx, log, tenantID, sessionID); err != nil || !ended {
		t.Fatalf("ended=%v err=%v, want ended", ended, err)
	}
	if ev, err := sessionEventAt(ctx, log, tenantID, sessionID, 9); err != nil || ev != nil {
		t.Fatalf("absent sequence: ev=%v err=%v, want nil", ev, err)
	}
}
