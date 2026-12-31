// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// sessionEventsOrchestrator keeps the events of each session apart, so a
// cancelled forwarder cannot take an event of the next session.
type sessionEventsOrchestrator struct {
	*mockOrchestrator

	eventsMu sync.Mutex
	events   map[string][]*orchestratorSDK.SessionEventEnvelope
}

// SubscribeSessionEvents returns a new channel that holds every event of the
// session from req.FromSequence on and stays open.
func (o *sessionEventsOrchestrator) SubscribeSessionEvents(_ context.Context, req *orchestratorSDK.SubscribeSessionEventsRequest) (<-chan *orchestratorSDK.SessionEventEnvelope, error) {
	o.eventsMu.Lock()
	defer o.eventsMu.Unlock()
	events := o.events[req.SessionID]
	ch := make(chan *orchestratorSDK.SessionEventEnvelope, len(events)+1)
	for _, env := range events {
		if env.Sequence >= req.FromSequence {
			ch <- env
		}
	}
	return ch, nil
}

// addEvents appends n events to sessionID, numbered on from the last one. The
// text of each event is prefix, a dash and its sequence.
func (o *sessionEventsOrchestrator) addEvents(t *testing.T, sessionID, prefix string, n int) {
	t.Helper()
	o.eventsMu.Lock()
	defer o.eventsMu.Unlock()
	for range n {
		seq := uint64(len(o.events[sessionID]) + 1)
		raw, err := json.Marshal(&orchestration.SessionEvent{
			Kind: orchestration.KindAssistantChunk,
			AssistantChunk: &orchestration.AssistantChunkPayload{
				Text:       fmt.Sprintf("%s-%d", prefix, seq),
				StopReason: "end_turn",
			},
		})
		if err != nil {
			t.Fatalf("marshal event: %v", err)
		}
		o.events[sessionID] = append(o.events[sessionID], &orchestratorSDK.SessionEventEnvelope{
			SessionID:   sessionID,
			Sequence:    seq,
			PayloadJSON: raw,
		})
	}
}

// watermarkBot is a running bot with one conversation, "c".
type watermarkBot struct {
	signal *fakeSignalIO
	orch   *sessionEventsOrchestrator
	mgr    *SessionManager
	stop   func()
}

func startWatermarkBot(t *testing.T) *watermarkBot {
	t.Helper()
	bot, signal, mock, mgr := newTestBot(t)
	orch := &sessionEventsOrchestrator{
		mockOrchestrator: mock,
		events:           make(map[string][]*orchestratorSDK.SessionEventEnvelope),
	}
	bot.orchestrator = orch

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		if err := bot.Run(ctx); err != nil {
			t.Errorf("bot run: %v", err)
		}
	}()
	stop := func() {
		cancel()
		<-runDone
	}
	w := &watermarkBot{signal: signal, orch: orch, mgr: mgr, stop: stop}
	t.Cleanup(func() {
		stop()
		if t.Failed() {
			t.Logf("sent %q, state %+v", w.bodies(), mgr.Get("c", ConversationDM))
		}
	})
	return w
}

// command sends body to the bot and waits until sessionID is attached; an
// empty sessionID waits for the detach.
func (w *watermarkBot) command(t *testing.T, body, sessionID string) {
	t.Helper()
	w.signal.in <- InboundMessage{ConversationID: "c", Kind: ConversationDM, SenderACI: "a", Body: body}
	waitFor(t, func() bool {
		return w.mgr.Get("c", ConversationDM).AttachedSessionID == sessionID
	})
}

func (w *watermarkBot) waitWatermark(t *testing.T, seq uint64) {
	t.Helper()
	waitFor(t, func() bool {
		return w.mgr.Get("c", ConversationDM).LastDeliveredSeq == seq
	})
}

func (w *watermarkBot) bodies() []string {
	w.signal.mu.Lock()
	defer w.signal.mu.Unlock()
	out := make([]string, 0, len(w.signal.sends))
	for _, s := range w.signal.sends {
		out = append(out, s.Body)
	}
	return out
}

// count returns how often text was sent.
func (w *watermarkBot) count(text string) int {
	n := 0
	for _, body := range w.bodies() {
		if body == text {
			n++
		}
	}
	return n
}

// requireOnce fails unless the events prefix-1 to prefix-n were each sent once.
func (w *watermarkBot) requireOnce(t *testing.T, prefix string, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		text := fmt.Sprintf("%s-%d", prefix, i)
		if got := w.count(text); got != 1 {
			t.Errorf("event %s sent %d times, want 1", text, got)
		}
	}
}

// TestBot_NewSessionDeliversFromFirstEvent attaches a second session whose
// sequences start again below the watermark of the first.
func TestBot_NewSessionDeliversFromFirstEvent(t *testing.T) {
	w := startWatermarkBot(t)
	w.orch.addEvents(t, "sess-A", "a", 5)
	w.orch.addEvents(t, "sess-B", "b", 3)

	w.command(t, "attach sess-A", "sess-A")
	w.waitWatermark(t, 5)
	w.command(t, "detach", "")

	w.command(t, "attach sess-B", "sess-B")
	waitFor(t, func() bool { return w.count("b-3") > 0 })
	w.waitWatermark(t, 3)

	w.stop()
	w.requireOnce(t, "a", 5)
	w.requireOnce(t, "b", 3)
}

// TestBot_FirstSessionAfterAnotherRepeatsNothing goes back to a session after
// another one was attached: only its new event is delivered.
func TestBot_FirstSessionAfterAnotherRepeatsNothing(t *testing.T) {
	w := startWatermarkBot(t)
	w.orch.addEvents(t, "sess-A", "a", 5)
	w.orch.addEvents(t, "sess-B", "b", 3)

	w.command(t, "attach sess-A", "sess-A")
	w.waitWatermark(t, 5)
	w.command(t, "detach", "")
	w.command(t, "attach sess-B", "sess-B")
	w.waitWatermark(t, 3)
	w.command(t, "detach", "")

	w.orch.addEvents(t, "sess-A", "a", 1)
	w.command(t, "attach sess-A", "sess-A")
	w.waitWatermark(t, 6)

	w.stop()
	w.requireOnce(t, "a", 6)
	w.requireOnce(t, "b", 3)
}

// TestBot_ReattachedSessionRepeatsNothing attaches the same session again: it
// goes on after the last delivered event.
func TestBot_ReattachedSessionRepeatsNothing(t *testing.T) {
	w := startWatermarkBot(t)
	w.orch.addEvents(t, "sess-A", "a", 5)

	w.command(t, "attach sess-A", "sess-A")
	w.waitWatermark(t, 5)
	w.command(t, "detach", "")

	w.orch.addEvents(t, "sess-A", "a", 1)
	w.command(t, "attach sess-A", "sess-A")
	w.waitWatermark(t, 6)

	w.stop()
	w.requireOnce(t, "a", 6)
}

// failingSaveStore is a StateStore whose conversation saves fail with err.
type failingSaveStore struct {
	StateStore
	err error
}

func (s *failingSaveStore) SaveConversation(*ConversationState) error { return s.err }

// TestSessionManager_WatermarkBelongsToSession covers the pair of session id
// and sequence on the manager alone.
func TestSessionManager_WatermarkBelongsToSession(t *testing.T) {
	attach := func(t *testing.T, m *SessionManager, sessionID string) {
		t.Helper()
		if err := m.Attach("c", sessionID, ConversationDM, OperatorIdentity{}); err != nil {
			t.Fatalf("attach %s: %v", sessionID, err)
		}
	}
	detach := func(t *testing.T, m *SessionManager) {
		t.Helper()
		if err := m.Detach("c"); err != nil {
			t.Fatalf("detach: %v", err)
		}
	}
	advance := func(t *testing.T, m *SessionManager, seq uint64) {
		t.Helper()
		if err := m.AdvanceWatermark("c", seq); err != nil {
			t.Fatalf("advance: %v", err)
		}
	}
	// want checks the cached and the stored sequence.
	want := func(t *testing.T, m *SessionManager, seq uint64) {
		t.Helper()
		if got := m.Get("c", ConversationDM).LastDeliveredSeq; got != seq {
			t.Fatalf("LastDeliveredSeq: got %d, want %d", got, seq)
		}
		list, err := m.store.ListConversations()
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 || list[0].LastDeliveredSeq != seq {
			t.Fatalf("stored records: %+v, want one with sequence %d", list, seq)
		}
	}
	newManager := func(t *testing.T, stored ...*ConversationState) *SessionManager {
		t.Helper()
		store := NewMemoryStateStore()
		for _, rec := range stored {
			if err := store.SaveConversation(rec); err != nil {
				t.Fatalf("save: %v", err)
			}
		}
		m, err := NewSessionManager(store, DefaultVerbosityPrefs())
		if err != nil {
			t.Fatalf("manager: %v", err)
		}
		return m
	}

	t.Run("another session starts at zero", func(t *testing.T) {
		m := newManager(t)
		attach(t, m, "sess-A")
		advance(t, m, 5)
		detach(t, m)
		attach(t, m, "sess-B")
		want(t, m, 0)
		advance(t, m, 1)
		want(t, m, 1)
	})

	t.Run("the same session goes on", func(t *testing.T) {
		m := newManager(t)
		attach(t, m, "sess-A")
		advance(t, m, 5)
		detach(t, m)
		attach(t, m, "sess-A")
		want(t, m, 5)
	})

	t.Run("late advance of the previous session", func(t *testing.T) {
		m := newManager(t)
		attach(t, m, "sess-A")
		advance(t, m, 5)
		detach(t, m)
		attach(t, m, "sess-B")
		if err := m.advanceSessionWatermark("c", "sess-A", 6); err != nil {
			t.Fatalf("late advance: %v", err)
		}
		want(t, m, 0)
		if err := m.advanceSessionWatermark("c", "sess-B", 1); err != nil {
			t.Fatalf("advance: %v", err)
		}
		want(t, m, 1)
		detach(t, m)
		attach(t, m, "sess-A")
		want(t, m, 6)
	})

	t.Run("late advance reports a failed save", func(t *testing.T) {
		m := newManager(t)
		attach(t, m, "sess-A")
		advance(t, m, 5)
		detach(t, m)
		attach(t, m, "sess-B")
		errSave := errors.New("disk full")
		m.store = &failingSaveStore{StateStore: m.store, err: errSave}
		if err := m.advanceSessionWatermark("c", "sess-A", 6); !errors.Is(err, errSave) {
			t.Fatalf("late advance: got %v, want %v", err, errSave)
		}
		// A sequence at or below the kept one has nothing to save.
		if err := m.advanceSessionWatermark("c", "sess-A", 5); err != nil {
			t.Fatalf("old sequence: %v", err)
		}
	})

	t.Run("a restart keeps the sequence of each session", func(t *testing.T) {
		m := newManager(t)
		attach(t, m, "sess-A")
		advance(t, m, 5)
		detach(t, m)
		attach(t, m, "sess-B")
		advance(t, m, 3)
		detach(t, m)

		list, err := m.store.ListConversations()
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		raw, err := json.Marshal(list[0])
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rec := &ConversationState{}
		if err := json.Unmarshal(raw, rec); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		m = newManager(t, rec)
		attach(t, m, "sess-A")
		want(t, m, 5)
		detach(t, m)
		attach(t, m, "sess-B")
		want(t, m, 3)
	})

	// Records written before the session id was stored with the sequence.
	old := func() *ConversationState {
		return &ConversationState{
			ConversationID:    "c",
			Kind:              ConversationDM,
			AttachedSessionID: "sess-A",
			LastDeliveredSeq:  5,
		}
	}

	t.Run("old record attached again", func(t *testing.T) {
		m := newManager(t, old())
		attach(t, m, "sess-A")
		want(t, m, 5)
	})

	t.Run("old record detached and attached again", func(t *testing.T) {
		m := newManager(t, old())
		detach(t, m)
		attach(t, m, "sess-A")
		want(t, m, 5)
	})

	t.Run("old record switched to another session", func(t *testing.T) {
		m := newManager(t, old())
		detach(t, m)
		attach(t, m, "sess-B")
		want(t, m, 0)
	})
}
