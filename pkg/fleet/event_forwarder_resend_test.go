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
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// scriptedControlPlane answers each event stream with its own handler and
// records what every stream received.
type scriptedControlPlane struct {
	pb.UnimplementedOrchestratorServiceServer

	mu       sync.Mutex
	streams  [][]*pb.PushEventRequest
	handlers []func(stream int, srv pb.OrchestratorService_PushEventsServer) error
}

func (c *scriptedControlPlane) PushEvents(srv pb.OrchestratorService_PushEventsServer) error {
	c.mu.Lock()
	stream := len(c.streams)
	c.streams = append(c.streams, nil)
	handler := c.handlers[min(stream, len(c.handlers)-1)]
	c.mu.Unlock()
	return handler(stream, srv)
}

// receive reads one event and records it.
func (c *scriptedControlPlane) receive(stream int, srv pb.OrchestratorService_PushEventsServer) (*pb.PushEventRequest, error) {
	req, err := srv.Recv()
	if err == nil {
		c.mu.Lock()
		c.streams[stream] = append(c.streams[stream], req)
		c.mu.Unlock()
	}
	return req, err
}

// answerAll acknowledges every event of the stream.
func (c *scriptedControlPlane) answerAll(stream int, srv pb.OrchestratorService_PushEventsServer) error {
	for {
		req, err := c.receive(stream, srv)
		if err != nil {
			return nil
		}
		if err := srv.Send(okAck(req)); err != nil {
			return err
		}
	}
}

func okAck(req *pb.PushEventRequest) *pb.PushEventAck {
	return &pb.PushEventAck{SessionId: req.GetSessionId(), Sequence: req.GetSequence(), Status: "ok"}
}

// received returns the payloads of one stream, each of which names the event
// and holds its event ID.
func (c *scriptedControlPlane) received(stream int) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stream >= len(c.streams) {
		return nil
	}
	var payloads []string
	for _, req := range c.streams[stream] {
		payloads = append(payloads, string(req.GetPayloadJson()))
	}
	return payloads
}

// startScriptedForwarder starts a forwarder whose control plane answers with
// handlers, one per stream; the last one answers the later streams too.
func startScriptedForwarder(t *testing.T, queueSize int, control *scriptedControlPlane) *EventForwarder {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.MaxRecvMsgSize(maxPushRequestBytes))
	pb.RegisterOrchestratorServiceServer(server, control)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)

	forwarder := newTestForwarder(t, EventForwarderConfig{QueueSize: queueSize})
	forwarder.DialFn = func(context.Context, string) (*grpc.ClientConn, error) {
		return grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	forwarder.Start(ctx)
	return forwarder
}

func observeTools(forwarder *EventForwarder, names ...string) {
	for _, name := range names {
		forwarder.ObserveEvent(&orchestration.SessionEvent{SessionID: "ses-1", TenantID: "tenant-a",
			Kind: orchestration.KindToolInvocation, ToolInvocation: &orchestration.ToolInvocationPayload{Name: name}})
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestEventForwarder_SendsUnacknowledgedEventsAgainInOrder: a stream that ends
// after one acknowledgment leaves the other events with the forwarder, which
// sends the same messages again on the next stream, before a newer event.
func TestEventForwarder_SendsUnacknowledgedEventsAgainInOrder(t *testing.T) {
	t.Parallel()
	control := &scriptedControlPlane{}
	ended := make(chan struct{})
	control.handlers = []func(int, pb.OrchestratorService_PushEventsServer) error{
		func(stream int, srv pb.OrchestratorService_PushEventsServer) error {
			defer close(ended)
			var first *pb.PushEventRequest
			for i := range 3 {
				req, err := control.receive(stream, srv)
				if err != nil {
					return err
				}
				if i == 0 {
					first = req
				}
			}
			if err := srv.Send(okAck(first)); err != nil {
				return err
			}
			return status.Error(codes.Unavailable, "the event is not stored; send it again")
		},
		control.answerAll,
	}
	forwarder := startScriptedForwarder(t, 8, control)
	observeTools(forwarder, "one", "two", "three")
	<-ended
	observeTools(forwarder, "four")

	waitFor(t, "the events of the second stream", func() bool { return len(control.received(1)) >= 3 })
	first, second := control.received(0), control.received(1)
	if !slices.Equal(second[:2], first[1:]) {
		t.Fatalf("the second stream starts with %q, want the messages %q again", second[:2], first[1:])
	}
	if len(second) != 3 || !strings.Contains(second[2], `"four"`) {
		t.Fatalf("the second stream has %q, want the new event last", second)
	}
	forwarder.Flush(context.Background(), "ses-1")
	if left := unsettledEvents(forwarder, "ses-1"); left != 0 {
		t.Fatalf("%d events are not settled", left)
	}
}

// TestEventForwarder_StartAfterAcknowledgesNothing: a number the log already
// holds says nothing about an event of the node that is still on its way, so
// Flush waits for the control plane's own answer.
func TestEventForwarder_StartAfterAcknowledgesNothing(t *testing.T) {
	t.Parallel()
	control := &scriptedControlPlane{}
	arrived, answer := make(chan struct{}), make(chan struct{})
	control.handlers = []func(int, pb.OrchestratorService_PushEventsServer) error{
		func(stream int, srv pb.OrchestratorService_PushEventsServer) error {
			req, err := control.receive(stream, srv)
			if err != nil {
				return err
			}
			close(arrived)
			<-answer
			if err := srv.Send(okAck(req)); err != nil {
				return err
			}
			return control.answerAll(stream, srv)
		},
	}
	forwarder := startScriptedForwarder(t, 8, control)
	observeTools(forwarder, "one")
	<-arrived
	forwarder.StartAfter("ses-1", 7)

	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		forwarder.Flush(context.Background(), "ses-1")
	}()
	select {
	case <-flushed:
		t.Fatal("Flush returned before the event was acknowledged")
	case <-time.After(100 * time.Millisecond):
	}
	close(answer)
	select {
	case <-flushed:
	case <-time.After(flushTimeout / 2):
		t.Fatal("Flush did not return once the event was acknowledged")
	}
}

// TestEventForwarder_HoldsAtMostAQueueOfUnacknowledgedEvents: the forwarder
// sends no more events than its queue holds before one is acknowledged, and
// goes on when it is.
func TestEventForwarder_HoldsAtMostAQueueOfUnacknowledgedEvents(t *testing.T) {
	t.Parallel()
	control := &scriptedControlPlane{}
	arrived, answer := make(chan struct{}), make(chan struct{})
	control.handlers = []func(int, pb.OrchestratorService_PushEventsServer) error{
		func(stream int, srv pb.OrchestratorService_PushEventsServer) error {
			var held []*pb.PushEventRequest
			for range 2 {
				req, err := control.receive(stream, srv)
				if err != nil {
					return err
				}
				held = append(held, req)
			}
			close(arrived)
			<-answer
			for _, req := range held {
				if err := srv.Send(okAck(req)); err != nil {
					return err
				}
			}
			return control.answerAll(stream, srv)
		},
	}
	forwarder := startScriptedForwarder(t, 2, control)
	observeTools(forwarder, "one", "two")
	<-arrived
	observeTools(forwarder, "three", "four")
	time.Sleep(50 * time.Millisecond)
	// An observed event that is neither queued nor settled is on the stream.
	queued := len(forwarder.queue)
	if sent := unsettledEvents(forwarder, "ses-1") - queued; sent != 2 || queued != 2 {
		t.Fatalf("%d events are sent and %d queued, want 2 and 2", sent, queued)
	}
	close(answer)
	waitFor(t, "the other events", func() bool { return len(control.received(0)) == 4 })
	if drops := forwarder.Drops(); drops != 0 {
		t.Fatalf("%d events are dropped", drops)
	}
}

// TestEventForwarder_GivesUpAnEventTheControlPlaneCannotRead: a message over
// the control plane's limit would end every stream, so it is dropped and the
// event behind it arrives.
func TestEventForwarder_GivesUpAnEventTheControlPlaneCannotRead(t *testing.T) {
	t.Parallel()
	control := &scriptedControlPlane{}
	control.handlers = []func(int, pb.OrchestratorService_PushEventsServer) error{control.answerAll}
	forwarder := startScriptedForwarder(t, 8, control)
	observeTools(forwarder, strings.Repeat("x", maxPushRequestBytes), "small")
	waitFor(t, "the small event", func() bool { return len(control.received(0)) == 1 })
	if drops := forwarder.Drops(); drops != 1 {
		t.Fatalf("%d events are dropped, want 1", drops)
	}
}

// unsettledEvents returns how many observed events of a session the forwarder
// is not done with.
func unsettledEvents(forwarder *EventForwarder, sessionID string) int {
	forwarder.flushMu.Lock()
	defer forwarder.flushMu.Unlock()
	return len(forwarder.unsettled[sessionID])
}

// TestEventForwarder_FlushReturnsForAnAbandonedEvent: an event the control
// plane refuses on every attempt is abandoned after its last one, and that
// releases Flush; a dropped event holds no Flush either.
func TestEventForwarder_FlushReturnsForAnAbandonedEvent(t *testing.T) {
	t.Parallel()
	x := newRefusedFixture(t, EventForwarderConfig{})
	x.retryPause = 2 * time.Millisecond
	x.log.setRefuse(refuseTimes("bad", -1))
	observe(x.EventForwarder, "s1", "bad")
	x.start(t)

	began := time.Now()
	x.Flush(context.Background(), "s1")
	if waited := time.Since(began); waited >= flushTimeout {
		t.Fatalf("Flush waited %s, its whole timeout", waited)
	}
	x.assertPushed(t, "s1", "bad", forwarderRetries+1)
	x.assertDrops(t, 1)
	if left := unsettledEvents(x.EventForwarder, "s1"); left != 0 {
		t.Fatalf("%d events are not settled", left)
	}

	dropping := newTestForwarder(t, EventForwarderConfig{QueueSize: 1})
	observeTools(dropping, "dropped", "kept")
	if left, drops := unsettledEvents(dropping, "ses-1"), dropping.Drops(); left != 1 || drops != 1 {
		t.Fatalf("%d events are not settled and %d dropped, want 1 and 1", left, drops)
	}
}

// TestEventForwarder_RepeatedEventAfterStartAfter: an event whose stream ended
// before its answer is sent again with the same event ID, by which the control
// plane finds it. When StartAfter has moved the session's numbering on in
// between, it goes under the number after the log's end, and its answer
// settles it.
func TestEventForwarder_RepeatedEventAfterStartAfter(t *testing.T) {
	t.Parallel()
	control := &scriptedControlPlane{}
	arrived, restart := make(chan struct{}), make(chan struct{})
	control.handlers = []func(int, pb.OrchestratorService_PushEventsServer) error{
		func(stream int, srv pb.OrchestratorService_PushEventsServer) error {
			if _, err := control.receive(stream, srv); err != nil {
				return err
			}
			close(arrived)
			<-restart
			return status.Error(codes.Unavailable, "the event is not stored; send it again")
		},
		control.answerAll,
	}
	forwarder := startScriptedForwarder(t, 8, control)
	observeTools(forwarder, "one")
	<-arrived
	forwarder.StartAfter("ses-1", 7)
	close(restart)

	waitFor(t, "the event on the second stream", func() bool { return len(control.received(1)) == 1 })
	forwarder.Flush(context.Background(), "ses-1")
	if left := unsettledEvents(forwarder, "ses-1"); left != 0 {
		t.Fatalf("%d events are not settled", left)
	}
	if drops := forwarder.Drops(); drops != 0 {
		t.Fatalf("%d events are dropped", drops)
	}
	control.mu.Lock()
	first, again := control.streams[0][0], control.streams[1][0]
	control.mu.Unlock()
	var sent, resent orchestration.SessionEvent
	if err := json.Unmarshal(first.GetPayloadJson(), &sent); err != nil {
		t.Fatalf("first payload: %v", err)
	}
	if err := json.Unmarshal(again.GetPayloadJson(), &resent); err != nil {
		t.Fatalf("second payload: %v", err)
	}
	if sent.EventID == "" || resent.EventID != sent.EventID {
		t.Fatalf("event IDs %q and %q, want the same one twice", sent.EventID, resent.EventID)
	}
	if first.GetSequence() != 1 || again.GetSequence() != 8 || resent.Sequence != 8 {
		t.Fatalf("sent under %d, then under %d (payload %d), want 1, then 8", first.GetSequence(), again.GetSequence(), resent.Sequence)
	}
}
