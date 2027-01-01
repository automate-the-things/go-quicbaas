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

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const eventIDTenant, eventIDSession = "tenant-event-id", "s1"

func nodeEvent(eventID string) *SessionEvent {
	return &SessionEvent{SessionID: eventIDSession, TenantID: eventIDTenant, Kind: KindToolResult, EventID: eventID}
}

func newEventIDLog(t *testing.T, kv interfaces.KVStore, maxTurns int) *KVSessionEventLog {
	t.Helper()
	log, err := NewKVSessionEventLog(KVSessionEventLogConfig{KVStore: kv, Retention: SessionRetention{MaxTurns: maxTurns}})
	if err != nil {
		t.Fatalf("NewKVSessionEventLog: %v", err)
	}
	return log
}

func mustAppend(t *testing.T, log SessionEventLog, event *SessionEvent) uint64 {
	t.Helper()
	if err := AppendNextSessionEvent(context.Background(), log, event); err != nil {
		t.Fatalf("append %s %q: %v", event.Kind, event.EventID, err)
	}
	return event.Sequence
}

func eventIDsOf(t *testing.T, log SessionEventLog) []string {
	t.Helper()
	events, _, err := log.Range(context.Background(), eventIDTenant, eventIDSession, 1, 0)
	if err != nil {
		t.Fatalf("Range: %v", err)
	}
	ids := make([]string, 0, len(events))
	for _, event := range events {
		ids = append(ids, event.EventID)
	}
	return ids
}

// An event sent again is stored once and answered with its first sequence,
// also after other events, and also after the session ended.
func TestAppendNextSessionEvent_StoresAnEventIDOnce(t *testing.T) {
	logs := map[string]SessionEventLog{
		"memory": NewMemorySessionEventLog(),
		"kv":     newEventIDLog(t, NewMemoryTaskKV(), 0),
	}
	for name, log := range logs {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if err := log.PutMeta(ctx, &SessionMeta{SessionID: eventIDSession, TenantID: eventIDTenant, Status: SessionStateActive}); err != nil {
				t.Fatalf("PutMeta: %v", err)
			}
			first := mustAppend(t, log, nodeEvent("a"))
			mustAppend(t, log, nodeEvent("b"))
			if again := mustAppend(t, log, nodeEvent("a")); again != first {
				t.Fatalf("the event sent again has sequence %d, want %d", again, first)
			}
			meta, err := log.GetMeta(ctx, eventIDTenant, eventIDSession)
			if err != nil {
				t.Fatalf("GetMeta: %v", err)
			}
			meta.Status = SessionStateClosed
			if err := log.PutMeta(ctx, meta); err != nil {
				t.Fatalf("PutMeta closed: %v", err)
			}
			if again := mustAppend(t, log, nodeEvent("a")); again != first {
				t.Fatalf("after the end the event sent again has sequence %d, want %d", again, first)
			}
			if err := AppendNextSessionEvent(ctx, log, nodeEvent("c")); !errors.Is(err, ErrSessionLogConcluded) {
				t.Fatalf("a new event after the end = %v, want ErrSessionLogConcluded", err)
			}
			if ids := eventIDsOf(t, log); len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
				t.Fatalf("stored events = %q, want a and b once each", ids)
			}
		})
	}
}

// Two nodes append the same event. A pauses before it stores it, B stores it
// and another event after it. A finds B's copy and stores nothing.
func TestAppendNextSessionEvent_RacingCopiesOfOneEvent(t *testing.T) {
	shared := NewMemoryTaskKV()
	nodeB := newEventIDLog(t, shared, 0)
	window := &createWindowKV{KVStore: shared, between: func() {
		mustAppend(t, nodeB, nodeEvent("a"))
		mustAppend(t, nodeB, nodeEvent("b"))
	}}
	window.armed.Store(true)
	nodeA := newEventIDLog(t, window, 0)

	if seq := mustAppend(t, nodeA, nodeEvent("a")); seq != 1 {
		t.Fatalf("A's copy has sequence %d, want B's 1", seq)
	}
	if ids := eventIDsOf(t, nodeB); len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Fatalf("stored events = %q, want a and b once each", ids)
	}
}

// Another event takes the sequence A's index entry already names. The entry is
// not confirmed by the event there, so A's event is stored at the next one.
func TestAppendNextSessionEvent_ReplacesAnUnconfirmedIndexEntry(t *testing.T) {
	shared := NewMemoryTaskKV()
	nodeB := newEventIDLog(t, shared, 0)
	window := &createWindowKV{KVStore: shared, between: func() { mustAppend(t, nodeB, nodeEvent("b")) }}
	window.armed.Store(true)
	nodeA := newEventIDLog(t, window, 0)

	if seq := mustAppend(t, nodeA, nodeEvent("a")); seq != 2 {
		t.Fatalf("A's event has sequence %d, want 2", seq)
	}
	if again := mustAppend(t, nodeB, nodeEvent("a")); again != 2 {
		t.Fatalf("the event sent again has sequence %d, want 2", again)
	}
	if ids := eventIDsOf(t, nodeB); len(ids) != 2 || ids[0] != "b" || ids[1] != "a" {
		t.Fatalf("stored events = %q, want b and a", ids)
	}
}

func indexEntries(t *testing.T, log *KVSessionEventLog) int {
	t.Helper()
	entries := 0
	err := log.kv.Scan(context.Background(), log.eventIDsPrefix(eventIDTenant, eventIDSession), func(string, []byte) error {
		entries++
		return nil
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return entries
}

// The index loses an entry with its event: by retention, and by DeleteSession.
func TestKVSessionEventLog_IndexEntriesGoWithTheirEvents(t *testing.T) {
	ctx := context.Background()
	log := newEventIDLog(t, NewMemoryTaskKV(), 1)
	if err := log.PutMeta(ctx, &SessionMeta{SessionID: eventIDSession, TenantID: eventIDTenant, Status: SessionStateActive}); err != nil {
		t.Fatalf("PutMeta: %v", err)
	}
	prompt := func() *SessionEvent {
		return &SessionEvent{SessionID: eventIDSession, TenantID: eventIDTenant, Kind: KindPromptSubmitted}
	}
	mustAppend(t, log, prompt())
	mustAppend(t, log, nodeEvent("a"))
	mustAppend(t, log, prompt())
	mustAppend(t, log, nodeEvent("b"))
	if seq, err := log.SequenceOf(ctx, eventIDTenant, eventIDSession, "a"); err != nil || seq != 0 {
		t.Fatalf("SequenceOf a pruned event = %d, %v; want 0", seq, err)
	}
	if entries := indexEntries(t, log); entries != 1 {
		t.Fatalf("index entries after the prune = %d, want 1", entries)
	}
	if err := log.DeleteSession(ctx, eventIDTenant, eventIDSession); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if entries := indexEntries(t, log); entries != 0 {
		t.Fatalf("index entries after DeleteSession = %d, want none", entries)
	}
}
