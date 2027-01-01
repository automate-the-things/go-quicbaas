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
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// eventSender is the sender of the event translator. fail may refuse a body
// before it is sent, and sent is called after it was.
type eventSender struct {
	*fakeSignalIO
	fail func(body string) error
	sent func(body string)
}

func (s *eventSender) Send(ctx context.Context, msg OutboundMessage) error {
	if s.fail != nil {
		if err := s.fail(msg.Body); err != nil {
			return err
		}
	}
	err := s.fakeSignalIO.Send(ctx, msg)
	if s.sent != nil {
		s.sent(msg.Body)
	}
	return err
}

func startWatermarkBot(t *testing.T) *watermarkBot {
	t.Helper()
	return startWatermarkBotWith(t, &eventSender{})
}

// startWatermarkBotWith sends the session events through sender.
func startWatermarkBotWith(t *testing.T, sender *eventSender) *watermarkBot {
	t.Helper()
	bot, signal, mock, mgr := newTestBot(t)
	sender.fakeSignalIO = signal
	bot.translator.sender = sender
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

// TestBot_ReattachWaitsForUnfinishedDelivery goes A, B, A while the first
// forwarder of A has sent an event and not recorded it.
func TestBot_ReattachWaitsForUnfinishedDelivery(t *testing.T) {
	isSent, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	w := startWatermarkBotWith(t, &eventSender{sent: func(body string) {
		if body == "a-5" {
			once.Do(func() {
				close(isSent)
				<-release
			})
		}
	}})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	w.orch.addEvents(t, "sess-A", "a", 5)
	w.orch.addEvents(t, "sess-B", "b", 3)

	w.command(t, "attach sess-A", "sess-A")
	<-isSent
	w.command(t, "detach", "")
	w.command(t, "attach sess-B", "sess-B")
	w.command(t, "detach", "")
	w.orch.addEvents(t, "sess-A", "a", 1)
	w.command(t, "attach sess-A", "sess-A")
	waitFor(t, func() bool { return w.count("🔗 attached to session sess-A") == 2 })
	unblock()
	w.waitWatermark(t, 6)

	w.stop()
	w.requireOnce(t, "a", 6)
}

// TestBot_FailedDeliveryIsSentAgain attaches a session again after one of its
// events failed and a later one arrived: only the failed one is sent.
func TestBot_FailedDeliveryIsSentAgain(t *testing.T) {
	var failed atomic.Bool
	w := startWatermarkBotWith(t, &eventSender{fail: func(body string) error {
		if body == "a-5" && failed.CompareAndSwap(false, true) {
			return errors.New("service unavailable")
		}
		return nil
	}})
	w.orch.addEvents(t, "sess-A", "a", 6)
	w.orch.addEvents(t, "sess-B", "b", 3)

	w.command(t, "attach sess-A", "sess-A")
	w.waitWatermark(t, 6)
	if got := w.count("a-5"); got != 0 {
		t.Fatalf("a-5 sent %d times before the failure was retried", got)
	}
	w.command(t, "detach", "")
	w.command(t, "attach sess-B", "sess-B")
	w.waitWatermark(t, 3)
	w.command(t, "detach", "")
	w.command(t, "attach sess-A", "sess-A")
	waitFor(t, func() bool {
		return len(w.mgr.Get("c", ConversationDM).UndeliveredEvents) == 0
	})

	w.stop()
	w.requireOnce(t, "a", 6)
	w.requireOnce(t, "b", 3)
}

// TestBot_UndecodableEventIsNotOwed passes an event that no retry can send.
func TestBot_UndecodableEventIsNotOwed(t *testing.T) {
	w := startWatermarkBot(t)
	w.orch.addEvents(t, "sess-A", "a", 3)
	w.orch.events["sess-A"][1].PayloadJSON = []byte("{")

	w.command(t, "attach sess-A", "sess-A")
	w.waitWatermark(t, 3)
	w.stop()
	if got := w.mgr.Get("c", ConversationDM).UndeliveredEvents; len(got) != 0 {
		t.Fatalf("undelivered events: %v, want none", got)
	}
}

// TestBot_RestartServesEachConversationFromItsPosition starts a bot with two
// conversations in one session at different positions, and a third joins.
func TestBot_RestartServesEachConversationFromItsPosition(t *testing.T) {
	bot, signal, mock, mgr := newTestBot(t)
	orch := &sessionEventsOrchestrator{
		mockOrchestrator: mock,
		events:           make(map[string][]*orchestratorSDK.SessionEventEnvelope),
	}
	bot.orchestrator = orch
	orch.addEvents(t, "sess-A", "a", 12)
	start := map[string]uint64{"ahead": 10, "behind": 3, "new": 0}
	for conv, seq := range start {
		if conv == "new" {
			continue
		}
		if err := mgr.Attach(conv, "sess-A", ConversationDM, OperatorIdentity{}); err != nil {
			t.Fatalf("attach %s: %v", conv, err)
		}
		if err := mgr.AdvanceWatermark(conv, seq); err != nil {
			t.Fatalf("advance %s: %v", conv, err)
		}
	}

	runDone := make(chan error, 1)
	go func() { runDone <- bot.Run(t.Context()) }()
	atEnd := func(conv string) func() bool {
		return func() bool { return mgr.Get(conv, ConversationDM).LastDeliveredSeq == 12 }
	}
	waitFor(t, atEnd("ahead"))
	waitFor(t, atEnd("behind"))
	signal.in <- InboundMessage{ConversationID: "new", Kind: ConversationDM, SenderACI: "a", Body: "attach sess-A"}
	waitFor(t, atEnd("new"))
	if err := bot.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := <-runDone; err != nil {
		t.Fatalf("run: %v", err)
	}

	got := make(map[string][]string)
	for _, msg := range signal.sends {
		if strings.HasPrefix(msg.Body, "a-") {
			got[msg.ConversationID] = append(got[msg.ConversationID], msg.Body)
		}
	}
	for conv, seq := range start {
		var want []string
		for i := seq + 1; i <= 12; i++ {
			want = append(want, fmt.Sprintf("a-%d", i))
		}
		if !slices.Equal(got[conv], want) {
			t.Errorf("conversation %s got %v, want %v", conv, got[conv], want)
		}
	}
}

// TestConversationSnapshotsShareNothing changes every snapshot that the
// manager and the memory store give out, and the record given to the store.
func TestConversationSnapshotsShareNothing(t *testing.T) {
	newState := func() *ConversationState {
		return &ConversationState{
			ConversationID:         "c",
			Kind:                   ConversationDM,
			AttachedSessionID:      "sess-B",
			LastDeliveredSessionID: "sess-B",
			InvocationTimestamps:   map[string]int64{"inv": 1},
			EarlierDeliveredSeqs:   map[string]uint64{"sess-A": 5},
			UndeliveredEvents:      map[string][]SequenceRange{"sess-A": {{First: 2, Last: 3}}},
		}
	}
	spoil := func(rec *ConversationState) {
		rec.InvocationTimestamps["inv"] = 9
		rec.EarlierDeliveredSeqs["sess-A"] = 9
		rec.UndeliveredEvents["sess-A"][0].First = 9
	}
	store := NewMemoryStateStore()
	saved := newState()
	if err := store.SaveConversation(saved); err != nil {
		t.Fatalf("save: %v", err)
	}
	m, err := NewSessionManager(store, DefaultVerbosityPrefs())
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	load := func() *ConversationState {
		rec, err := store.LoadConversation("c")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		return rec
	}
	list := func() *ConversationState {
		recs, err := store.ListConversations()
		if err != nil || len(recs) != 1 {
			t.Fatalf("list: %v, %v", recs, err)
		}
		return recs[0]
	}
	get := func() *ConversationState { return m.Get("c", ConversationDM) }
	forSession := func() *ConversationState { return m.ConversationsForSession("sess-B")[0] }

	for name, source := range map[string]struct{ snapshot, live func() *ConversationState }{
		"saved record":            {func() *ConversationState { return saved }, load},
		"LoadConversation":        {load, load},
		"ListConversations":       {list, load},
		"Get":                     {get, get},
		"ConversationsForSession": {forSession, get},
	} {
		t.Run(name, func(t *testing.T) {
			spoil(source.snapshot())
			got, want := source.live(), newState()
			if !maps.Equal(got.InvocationTimestamps, want.InvocationTimestamps) ||
				!maps.Equal(got.EarlierDeliveredSeqs, want.EarlierDeliveredSeqs) ||
				!slices.Equal(got.UndeliveredEvents["sess-A"], want.UndeliveredEvents["sess-A"]) {
				t.Fatalf("the live record changed: %+v", got)
			}
		})
	}
}

// TestSessionManager_UndeliveredEvents covers the record of failed events.
func TestSessionManager_UndeliveredEvents(t *testing.T) {
	store := newFlakyStore()
	m, err := NewSessionManager(store, DefaultVerbosityPrefs())
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	if err := m.recordUndelivered("unknown", "sess-A", 1); err != nil {
		t.Fatalf("unknown conversation: %v", err)
	}
	if err := m.Attach("c", "sess-A", ConversationDM, OperatorIdentity{}); err != nil {
		t.Fatalf("attach: %v", err)
	}
	step := func(record func(string, string, uint64) error, seqs ...uint64) {
		t.Helper()
		for _, seq := range seqs {
			if err := record("c", "sess-A", seq); err != nil {
				t.Fatalf("record %d: %v", seq, err)
			}
		}
	}
	want := func(first uint64, ranges ...SequenceRange) {
		t.Helper()
		stored, err := store.LoadConversation("c")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if got := stored.UndeliveredEvents["sess-A"]; !slices.Equal(got, ranges) {
			t.Fatalf("undelivered: got %v, want %v", got, ranges)
		}
		if got := m.firstOwed("c", "sess-A"); got != first {
			t.Fatalf("first owed: got %d, want %d", got, first)
		}
		for seq := uint64(1); seq <= 9; seq++ {
			owed := seq > deliveredSeq(stored, "sess-A")
			for _, r := range ranges {
				owed = owed || (r.First <= seq && seq <= r.Last)
			}
			if got := m.owes("c", "sess-A", seq); got != owed {
				t.Fatalf("owes(%d): got %v, want %v", seq, got, owed)
			}
		}
	}

	step(m.advanceSessionWatermark, 1)
	step(m.recordUndelivered, 2, 3, 4, 5)
	step(m.advanceSessionWatermark, 6)
	step(m.recordUndelivered, 7)
	step(m.advanceSessionWatermark, 8)
	want(2, SequenceRange{2, 5}, SequenceRange{7, 7})
	// A retry that fails again changes nothing.
	step(m.recordUndelivered, 3)
	want(2, SequenceRange{2, 5}, SequenceRange{7, 7})
	step(m.advanceSessionWatermark, 3)
	want(2, SequenceRange{2, 2}, SequenceRange{4, 5}, SequenceRange{7, 7})
	step(m.advanceSessionWatermark, 2, 5)
	want(4, SequenceRange{4, 4}, SequenceRange{7, 7})
	step(m.advanceSessionWatermark, 4, 7)
	want(9)

	store.failSave = true
	if err := m.recordUndelivered("c", "sess-A", 9); err == nil {
		t.Fatal("a failed save must be reported")
	}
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
		store := newFlakyStore()
		store.failSave = true
		m.store = store
		if err := m.advanceSessionWatermark("c", "sess-A", 6); err == nil {
			t.Fatal("late advance: want the save error")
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
