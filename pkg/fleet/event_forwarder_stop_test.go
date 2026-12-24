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
	"errors"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestEventForwarder_StopSendsQueuedEvents stops a forwarder whose queue still
// holds events and asserts that the server has every one of them when Stop
// returns.
func TestEventForwarder_StopSendsQueuedEvents(t *testing.T) {
	const events = 1000

	srv := newFakeOrchestrator()
	dialFn, cleanup := startFakeOrchestrator(t, srv)
	defer cleanup()

	f := newTestForwarder(t, EventForwarderConfig{})
	f.DialFn = dialFn
	for range events {
		f.ObserveEvent(&orchestration.SessionEvent{
			SessionID: "s1",
			TenantID:  "t1",
			Kind:      orchestration.KindAssistantChunk,
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.Start(ctx)

	select {
	case <-srv.gotEvent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the first event")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer stopCancel()
	if err := f.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := srv.count(); got != events {
		t.Fatalf("server received %d events, want %d", got, events)
	}
}

// holdingOrchestrator reads pushed events and, once the client has closed its
// side, holds the stream open until the stream's context ends.
type holdingOrchestrator struct {
	pb.UnimplementedOrchestratorServiceServer

	gotEvent chan struct{}
}

func (s *holdingOrchestrator) PushEvents(stream pb.OrchestratorService_PushEventsServer) error {
	for {
		if _, err := stream.Recv(); err != nil {
			<-stream.Context().Done()
			return stream.Context().Err()
		}
		select {
		case s.gotEvent <- struct{}{}:
		default:
		}
	}
}

// TestEventForwarder_StopGivesUpWhenTheServerDoesNotFinish asserts that Stop
// is bounded by its context when the server never ends the stream, and that
// the background goroutine exits all the same.
func TestEventForwarder_StopGivesUpWhenTheServerDoesNotFinish(t *testing.T) {
	srv := &holdingOrchestrator{gotEvent: make(chan struct{}, 1)}
	lis := bufconn.Listen(1 << 20)
	grpcSrv := grpc.NewServer()
	pb.RegisterOrchestratorServiceServer(grpcSrv, srv)
	go func() { _ = grpcSrv.Serve(lis) }()
	defer grpcSrv.Stop()

	f := newTestForwarder(t, EventForwarderConfig{})
	f.DialFn = func(context.Context, string) (*grpc.ClientConn, error) {
		return grpc.NewClient(
			"passthrough:///bufnet",
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
				return lis.Dial()
			}),
		)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.Start(ctx)
	f.ObserveEvent(&orchestration.SessionEvent{SessionID: "s1", TenantID: "t1"})

	select {
	case <-srv.gotEvent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the first event")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stopCancel()
	if err := f.Stop(stopCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop: error = %v, want context.DeadlineExceeded", err)
	}
	select {
	case <-f.doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("the forwarder goroutine did not exit after Stop gave up")
	}
}
