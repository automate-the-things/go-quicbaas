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

package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// fakeSessionLog answers pushed events the way the control plane's session
// log does: it stores the number after its latest one, takes a lower number
// for a duplicate and answers "gap" to a higher one.
type fakeSessionLog struct {
	mu     sync.Mutex
	latest map[string]uint64
	stored map[string][]string // "number:text" per session, in stored order
	pushed []string            // "session/text" of every request, in order

	// refuse, when set, sees each request first. A result other than nil is
	// the answer. It runs with mu held.
	refuse func(req *pb.PushEventRequest, text string) *pb.PushEventAck
}

func newFakeSessionLog() *fakeSessionLog {
	return &fakeSessionLog{latest: map[string]uint64{}, stored: map[string][]string{}}
}

// ack is the ackFn of a fakeOrchestrator.
func (l *fakeSessionLog) ack(req *pb.PushEventRequest) *pb.PushEventAck {
	l.mu.Lock()
	defer l.mu.Unlock()

	var event orchestration.SessionEvent
	if err := json.Unmarshal(req.PayloadJson, &event); err != nil {
		return rejectedAck(req, "invalid payload_json: "+err.Error())
	}
	text := ""
	if event.AssistantChunk != nil {
		text = event.AssistantChunk.Text
	}
	l.pushed = append(l.pushed, req.SessionId+"/"+text)

	if l.refuse != nil {
		if ack := l.refuse(req, text); ack != nil {
			return ack
		}
	}
	if req.SessionId == "" || req.TenantId == "" {
		return rejectedAck(req, "session_id and tenant_id required")
	}
	if event.Sequence != req.Sequence {
		return rejectedAck(req, "the payload and the request differ in their number")
	}
	latest := l.latest[req.SessionId]
	ack := &pb.PushEventAck{SessionId: req.SessionId, Sequence: req.Sequence, AcceptedSeq: latest}
	switch {
	case req.Sequence <= latest:
		ack.Status, ack.Detail = "ok", "duplicate"
	case req.Sequence > latest+1:
		ack.Status, ack.Detail = "gap", "expected next sequence"
	default:
		l.latest[req.SessionId] = req.Sequence
		l.stored[req.SessionId] = append(l.stored[req.SessionId], fmt.Sprintf("%d:%s", req.Sequence, text))
		ack.Status, ack.AcceptedSeq = "ok", req.Sequence
	}
	return ack
}

// setRefuse replaces the refuse hook.
func (l *fakeSessionLog) setRefuse(refuse func(*pb.PushEventRequest, string) *pb.PushEventAck) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refuse = refuse
}

// truncate sets the session's log back to its first n events.
func (l *fakeSessionLog) truncate(session string, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.latest[session] = uint64(n)
	l.stored[session] = l.stored[session][:n]
}

// events returns the session's stored events as "number:text".
func (l *fakeSessionLog) events(session string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.stored[session])
}

// requests returns every request received so far as "session/text".
func (l *fakeSessionLog) requests() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.pushed)
}

// timesPushed returns how often the session's event with text was received.
func (l *fakeSessionLog) timesPushed(session, text string) int {
	n := 0
	for _, got := range l.requests() {
		if got == session+"/"+text {
			n++
		}
	}
	return n
}

// rejectedAck is the control plane's answer to an event it does not store.
func rejectedAck(req *pb.PushEventRequest, detail string) *pb.PushEventAck {
	return &pb.PushEventAck{SessionId: req.SessionId, Sequence: req.Sequence, Status: "rejected", Detail: detail}
}

// refuseTimes returns a refuse hook that rejects the event with text n times.
func refuseTimes(text string, n int) func(*pb.PushEventRequest, string) *pb.PushEventAck {
	return func(req *pb.PushEventRequest, got string) *pb.PushEventAck {
		if got != text || n == 0 {
			return nil
		}
		n--
		return rejectedAck(req, "store unavailable")
	}
}

// warnRecorder is a test logger that keeps the warnings.
type warnRecorder struct {
	*testLogger

	warnMu sync.Mutex
	warns  []string
}

func (l *warnRecorder) Warnf(format string, args ...interface{}) {
	l.warnMu.Lock()
	l.warns = append(l.warns, fmt.Sprintf(format, args...))
	l.warnMu.Unlock()
	l.testLogger.Warnf(format, args...)
}

// has reports whether one warning contains every part.
func (l *warnRecorder) has(parts ...string) bool {
	l.warnMu.Lock()
	defer l.warnMu.Unlock()
	return slices.ContainsFunc(l.warns, func(warn string) bool {
		for _, part := range parts {
			if !strings.Contains(warn, part) {
				return false
			}
		}
		return true
	})
}

// refusedFixture is a forwarder connected to a fakeSessionLog.
type refusedFixture struct {
	*EventForwarder

	log   *fakeSessionLog
	warns *warnRecorder
	dials atomic.Int32
}

func newRefusedFixture(t *testing.T, cfg EventForwarderConfig) *refusedFixture {
	t.Helper()
	x := &refusedFixture{log: newFakeSessionLog(), warns: &warnRecorder{testLogger: newTestLogger(t)}}
	srv := newFakeOrchestrator()
	srv.ackFn = x.log.ack
	dialFn, cleanup := startFakeOrchestrator(t, srv)
	t.Cleanup(cleanup)

	cfg.Logger = x.warns
	x.EventForwarder = newTestForwarder(t, cfg)
	x.DialFn = func(ctx context.Context, target string) (*grpc.ClientConn, error) {
		x.dials.Add(1)
		return dialFn(ctx, target)
	}
	return x
}

// start runs the forwarder until the test ends.
func (x *refusedFixture) start(t *testing.T) {
	t.Helper()
	runForwarder(t, x.EventForwarder)
}

// runForwarder starts f and ends it with the test.
func runForwarder(t *testing.T, f *EventForwarder) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f.Start(ctx)
	t.Cleanup(func() {
		cancel()
		<-f.doneCh
	})
}

// observe feeds one event for each text to f.
func observe(f *EventForwarder, session string, texts ...string) {
	for _, text := range texts {
		f.ObserveEvent(&orchestration.SessionEvent{
			SessionID:      session,
			TenantID:       "t1",
			Kind:           orchestration.KindAssistantChunk,
			AssistantChunk: &orchestration.AssistantChunkPayload{Text: text},
		})
	}
}

// waitUntil fails the test when cond does not hold in time. state describes
// what was there instead.
func waitUntil(t *testing.T, what string, cond func() bool, state func() any) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for !cond() {
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s; got %v", what, state())
		}
	}
}

// waitStored waits until the session's log holds exactly want.
func (x *refusedFixture) waitStored(t *testing.T, session string, want ...string) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("session %s to hold %v", session, want),
		func() bool { return slices.Equal(x.log.events(session), want) },
		func() any { return x.log.events(session) })
}

// waitDrops waits until the forwarder has counted want drops.
func (x *refusedFixture) waitDrops(t *testing.T, want uint64) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("%d drops", want),
		func() bool { return x.Drops() == want },
		func() any { return x.Drops() })
}

// assertDrops fails the test when the forwarder has not counted want drops.
func (x *refusedFixture) assertDrops(t *testing.T, want uint64) {
	t.Helper()
	if got := x.Drops(); got != want {
		t.Fatalf("Drops() = %d, want %d", got, want)
	}
}

// assertPushed fails the test when the event was not received want times.
func (x *refusedFixture) assertPushed(t *testing.T, session, text string, want int) {
	t.Helper()
	if got := x.log.timesPushed(session, text); got != want {
		t.Fatalf("event %q of session %s was received %d times, want %d", text, session, got, want)
	}
}

// TestEventForwarder_RefusedEventIsResent asserts that an event the control
// plane refuses once is sent again, and that the events behind it follow in
// order.
func TestEventForwarder_RefusedEventIsResent(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = 2 * time.Millisecond
	x.log.setRefuse(refuseTimes("one", 1))

	observe(x.EventForwarder, "s1", "one", "two", "three")
	x.start(t)

	x.waitStored(t, "s1", "1:one", "2:two", "3:three")
	x.assertDrops(t, 0)
}

// TestEventForwarder_DropLeavesNoSequenceHole asserts that events dropped
// from a full queue leave no hole in the numbers of the session's log.
func TestEventForwarder_DropLeavesNoSequenceHole(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{QueueSize: 4})
	x.retryPause = 2 * time.Millisecond

	observe(x.EventForwarder, "s1", "e1", "e2", "e3", "e4", "e5", "e6", "e7", "e8", "e9", "e10")
	x.start(t)

	x.waitStored(t, "s1", "1:e7", "2:e8", "3:e9", "4:e10")
	x.assertDrops(t, 6)
}

// TestEventForwarder_RefusedForGoodIsAbandoned asserts that an event the
// control plane never stores is given up after its retries, with a warning,
// and that the events around it are stored without a hole.
func TestEventForwarder_RefusedForGoodIsAbandoned(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = 2 * time.Millisecond
	x.log.setRefuse(refuseTimes("bad", -1))

	observe(x.EventForwarder, "s1", "one", "bad", "two", "three")
	x.start(t)

	x.waitStored(t, "s1", "1:one", "2:two", "3:three")
	x.assertPushed(t, "s1", "bad", 6)
	x.assertDrops(t, 1)
	if !x.warns.has("s1", "store unavailable") {
		t.Fatal("no warning names the session and the control plane's detail")
	}
}

// TestEventForwarder_RefusedSessionDoesNotHoldOthers asserts that a session
// waiting for its next attempt does not hold up another one.
func TestEventForwarder_RefusedSessionDoesNotHoldOthers(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = time.Minute
	x.log.setRefuse(func(req *pb.PushEventRequest, _ string) *pb.PushEventAck {
		if req.SessionId == "a" {
			return rejectedAck(req, "store unavailable")
		}
		return nil
	})

	observe(x.EventForwarder, "a", "a1", "a2", "a3")
	observe(x.EventForwarder, "b", "b1", "b2", "b3")
	x.start(t)

	x.waitStored(t, "b", "1:b1", "2:b2", "3:b3")
}

// TestEventForwarder_AbandonedSessionGetsOneAttempt asserts that the events
// after an abandoned one get a single attempt each until one is stored, and
// that the retries apply again from then on.
func TestEventForwarder_AbandonedSessionGetsOneAttempt(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = 2 * time.Millisecond
	x.log.setRefuse(func(req *pb.PushEventRequest, _ string) *pb.PushEventAck {
		return rejectedAck(req, "store unavailable")
	})
	x.start(t)

	for i, text := range []string{"one", "two", "three"} {
		observe(x.EventForwarder, "s1", text)
		x.waitDrops(t, uint64(i)+1)
	}
	x.assertPushed(t, "s1", "one", 6)
	x.assertPushed(t, "s1", "two", 1)
	x.assertPushed(t, "s1", "three", 1)

	x.log.setRefuse(refuseTimes("five", 1))
	observe(x.EventForwarder, "s1", "four")
	x.waitStored(t, "s1", "1:four")
	observe(x.EventForwarder, "s1", "five")
	x.waitStored(t, "s1", "1:four", "2:five")
	x.assertPushed(t, "s1", "five", 2)
	x.assertDrops(t, 3)
}

// TestEventForwarder_GapResendsFromAcceptedSequence asserts that the
// forwarder goes on from the number the control plane reports when its log is
// behind what it acknowledged.
func TestEventForwarder_GapResendsFromAcceptedSequence(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = 2 * time.Millisecond
	x.start(t)

	observe(x.EventForwarder, "s1", "one", "two", "three")
	x.waitStored(t, "s1", "1:one", "2:two", "3:three")

	x.log.truncate("s1", 1)
	observe(x.EventForwarder, "s1", "four")
	x.waitStored(t, "s1", "1:one", "2:four")
	x.assertPushed(t, "s1", "four", 2)
	x.assertDrops(t, 0)
	if !x.warns.has("s1", "behind") {
		t.Fatal("no warning says that the control plane's log is behind")
	}
}

// TestEventForwarder_UnansweredEventsAreResentAfterReconnect asserts that
// events without an answer on a broken stream are sent again on the next one,
// before newer events.
func TestEventForwarder_UnansweredEventsAreResentAfterReconnect(t *testing.T) {
	silent := newFakeOrchestrator()
	silent.dropAck = true
	silentDial, stopSilent := startFakeOrchestrator(t, silent)
	t.Cleanup(stopSilent)

	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = 2 * time.Millisecond
	logDial := x.DialFn
	first := true // used by the forwarder's goroutine only
	x.DialFn = func(ctx context.Context, target string) (*grpc.ClientConn, error) {
		if first {
			first = false
			return silentDial(ctx, target)
		}
		return logDial(ctx, target)
	}
	x.start(t)

	observe(x.EventForwarder, "s1", "one", "two", "three")
	waitUntil(t, "three events on the first stream",
		func() bool { return silent.count() == 3 },
		func() any { return silent.count() })
	stopSilent()
	observe(x.EventForwarder, "s1", "four")

	x.waitStored(t, "s1", "1:one", "2:two", "3:three", "4:four")
	want := []string{"s1/one", "s1/two", "s1/three", "s1/four"}
	if got := x.log.requests(); !slices.Equal(got, want) {
		t.Fatalf("second stream received %v, want %v", got, want)
	}
	x.assertDrops(t, 0)
}

// failedSendStream is a stream whose first Send fails with sendErr. Recv
// returns recvErr, but not before that Send.
type failedSendStream struct {
	pb.OrchestratorService_PushEventsClient

	sendErr error
	recvErr error
	failed  chan struct{}
}

func (s *failedSendStream) Send(*pb.PushEventRequest) error {
	close(s.failed)
	return s.sendErr
}

func (s *failedSendStream) Recv() (*pb.PushEventAck, error) {
	<-s.failed
	return nil, s.recvErr
}

// TestEventForwarder_FailedSendReportsWhyTheStreamEnded asserts that the error
// of a stream on which a send failed holds the send error and the error the
// stream ended with. An io.EOF is a regular end and is not reported.
func TestEventForwarder_FailedSendReportsWhyTheStreamEnded(t *testing.T) {
	errSend := errors.New("transport is closing")
	errRecv := errors.New("control plane is going away")

	for _, tc := range []struct {
		name    string
		recvErr error
		want    string
	}{
		{"the stream ended with an error", errRecv, "send: transport is closing\nrecv: control plane is going away"},
		{"the stream ended regularly", io.EOF, "send: transport is closing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestForwarder(t, EventForwarderConfig{})
			observe(f, "s1", "one")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err := f.newStream(ctx, &failedSendStream{
				sendErr: errSend,
				recvErr: tc.recvErr,
				failed:  make(chan struct{}),
			}).pump(ctx)

			if !errors.Is(err, errSend) {
				t.Fatalf("pump() = %v, want the send error in it", err)
			}
			if got, want := errors.Is(err, errRecv), tc.recvErr == errRecv; got != want {
				t.Fatalf("pump() = %v: holds the receive error = %t, want %t", err, got, want)
			}
			if err.Error() != tc.want {
				t.Fatalf("pump() = %q, want %q", err, tc.want)
			}
		})
	}
}

// TestEventForwarder_UnsendableEventIsRefusedOnTheNode asserts that an event
// the control plane can never store is not sent, uses no number and does not
// disturb the stream.
func TestEventForwarder_UnsendableEventIsRefusedOnTheNode(t *testing.T) {
	const kind = orchestration.KindAssistantChunk
	tests := []struct {
		name   string
		event  *orchestration.SessionEvent
		reason string
	}{
		{
			name:   "no session ID",
			event:  &orchestration.SessionEvent{TenantID: "t1", Kind: kind},
			reason: "no session ID",
		},
		{
			name:   "no tenant ID",
			event:  &orchestration.SessionEvent{SessionID: "s", Kind: kind},
			reason: "no tenant ID",
		},
		{
			name: "above the size limit",
			event: &orchestration.SessionEvent{
				SessionID: "s", TenantID: "t1", Kind: kind,
				AssistantChunk: &orchestration.AssistantChunkPayload{Text: strings.Repeat("x", 11<<20)},
			},
			reason: "above the limit",
		},
		{
			name:   "session ID that cannot be marshalled",
			event:  &orchestration.SessionEvent{SessionID: "s\xff", TenantID: "t1", Kind: kind},
			reason: "UTF-8",
		},
		{
			name: "timestamp that cannot be marshalled",
			event: &orchestration.SessionEvent{
				SessionID: "s", TenantID: "t1", Kind: kind,
				Timestamp: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			reason: "year outside of range",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			x := newRefusedFixture(t, EventForwarderConfig{})
			x.retryPause = 2 * time.Millisecond

			observe(x.EventForwarder, "s", "before")
			x.ObserveEvent(tt.event)
			observe(x.EventForwarder, "s", "after")
			x.start(t)

			x.waitStored(t, "s", "1:before", "2:after")
			if got, want := x.log.requests(), []string{"s/before", "s/after"}; !slices.Equal(got, want) {
				t.Fatalf("server received %v, want %v", got, want)
			}
			if got := x.dials.Load(); got != 1 {
				t.Fatalf("forwarder opened %d streams, want 1", got)
			}
			if !x.warns.has(tt.reason, string(kind)) {
				t.Fatalf("no warning gives the reason %q and the kind", tt.reason)
			}
			if x.warns.has("xxxxxxxx") {
				t.Fatal("a warning carries the event's content")
			}
			x.assertDrops(t, 1)
		})
	}
}

// TestEventForwarder_StopDeliversARefusedEvent asserts that Stop waits for
// the retry of a refused event and for the events behind it.
func TestEventForwarder_StopDeliversARefusedEvent(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = 200 * time.Millisecond
	x.log.setRefuse(refuseTimes("one", 1))

	observe(x.EventForwarder, "s1", "one", "two", "three")
	x.start(t)
	waitUntil(t, "the first event to be refused",
		func() bool { return x.log.timesPushed("s1", "one") == 1 },
		func() any { return x.log.requests() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := x.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	want := []string{"1:one", "2:two", "3:three"}
	if got := x.log.events("s1"); !slices.Equal(got, want) {
		t.Fatalf("session s1 holds %v, want %v", got, want)
	}
	x.assertDrops(t, 0)
}

// TestEventForwarder_StopCountsUnansweredEvents asserts that the warning of a
// Stop that gives up counts the events without an answer.
func TestEventForwarder_StopCountsUnansweredEvents(t *testing.T) {
	x := newRefusedFixture(t, EventForwarderConfig{QueueSize: 2})
	x.log.setRefuse(func(req *pb.PushEventRequest, _ string) *pb.PushEventAck {
		return rejectedAck(req, "store unavailable")
	})
	x.retryPause = time.Minute
	x.start(t)
	observe(x.EventForwarder, "s1", "one")
	waitUntil(t, "the event to be refused",
		func() bool { return x.log.timesPushed("s1", "one") == 1 },
		func() any { return x.log.requests() })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := x.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop: error = %v, want context.DeadlineExceeded", err)
	}
	<-x.doneCh
	if !x.warns.has("stopped with 1 events not sent") {
		t.Fatal("no warning counts the unanswered event")
	}
}
