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

package grpc

import (
	"context"
	stderrors "errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/kv"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const kvWatchTestWait = 10 * time.Second

// watchServer serves QuicBaaS.Watch: it reports the request it received, sends
// its responses, then either returns end or, with hold set, stays open until
// the client leaves.
type watchServer struct {
	pb.UnimplementedQuicBaaSServer
	got       chan *pb.WatchRequest
	left      chan struct{}
	responses []*pb.WatchResponse
	hold      bool
	end       error
}

func newWatchServer() *watchServer {
	return &watchServer{got: make(chan *pb.WatchRequest, 1), left: make(chan struct{})}
}

func (s *watchServer) Watch(req *pb.WatchRequest, stream pb.QuicBaaS_WatchServer) error {
	s.got <- req
	for _, resp := range s.responses {
		if err := stream.Send(resp); err != nil {
			return err
		}
	}
	if s.hold {
		<-stream.Context().Done()
		close(s.left)
	}
	return s.end
}

// startStreamServer serves register's services in memory and returns a
// transport connected to them.
func startStreamServer(t *testing.T, register func(*grpc.Server), opts ...grpc.ServerOption) *Transport {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer(opts...)
	register(server)
	served := make(chan error, 1)
	go func() { served <- server.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	tr := &Transport{cfg: &transport.Config{}, conn: conn}
	t.Cleanup(func() {
		assert.NoError(t, tr.Close())
		server.Stop()
		if err := <-served; err != nil && !stderrors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("serve: %v", err)
		}
	})
	return tr
}

func startWatchServer(t *testing.T, srv *watchServer) *Transport {
	t.Helper()
	return startStreamServer(t, func(s *grpc.Server) { pb.RegisterQuicBaaSServer(s, srv) })
}

func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(kvWatchTestWait):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// TestKVWatch_DeliversServerEvents drives the public KV client: a prefix watch
// reaches the served QuicBaaS.Watch and its events arrive converted.
func TestKVWatch_DeliversServerEvents(t *testing.T) {
	srv := newWatchServer()
	srv.hold = true
	srv.responses = []*pb.WatchResponse{
		{WatchId: 4, Created: true},
		{WatchId: 4, Events: []*pb.WatchEvent{
			{Type: pb.WatchEventType_WATCH_EVENT_TYPE_PUT, Key: []byte("app/a"), Value: []byte("new"), PrevValue: []byte("old"), Revision: 8, Timestamp: 99},
			{Type: pb.WatchEventType_WATCH_EVENT_TYPE_PUT, Key: []byte("app/empty"), Revision: 9},
		}},
	}
	tr := startWatchServer(t, srv)

	w, err := kv.NewClient(tr).WatchPrefix(context.Background(), "app/",
		kv.WithStartRevision(7), kv.WithPrevKV(), kv.WithFilterDelete())
	require.NoError(t, err)

	first := waitFor(t, w.Events(), "the first event")
	require.NotNil(t, first, "watch ended: %v", w.Err())
	assert.Equal(t, kv.EventPut, first.Type)
	assert.Equal(t, "app/a", first.Key)
	assert.Equal(t, []byte("new"), first.Value)
	assert.Equal(t, []byte("old"), first.PrevValue)
	assert.Equal(t, uint64(8), first.Revision)
	assert.Equal(t, time.Unix(0, 99), first.Timestamp)

	second := waitFor(t, w.Events(), "the second event")
	require.NotNil(t, second, "watch ended: %v", w.Err())
	assert.Equal(t, []byte{}, second.Value, "a put of an empty value keeps an empty value")

	got := waitFor(t, srv.got, "the server's request")
	assert.Equal(t, []byte("app/"), got.Key)
	assert.True(t, got.IsPrefix)
	assert.True(t, got.PrevKv)
	assert.Equal(t, int64(7), got.StartRevision)
	assert.Equal(t, []pb.WatchEventType{pb.WatchEventType_WATCH_EVENT_TYPE_DELETE}, got.Filters)

	// Closing the watcher ends the RPC although the caller's context lives on.
	require.NoError(t, w.Close())
	waitFor(t, srv.left, "the server to see the watcher leave")
}

// TestKVWatch_ResponseFields proves every response field and both event types
// survive the conversion.
func TestKVWatch_ResponseFields(t *testing.T) {
	srv := newWatchServer()
	srv.responses = []*pb.WatchResponse{{
		WatchId: 3, Canceled: true, CancelReason: "compacted", CompactRevision: 5, Revision: 12,
		Events: []*pb.WatchEvent{
			{Type: pb.WatchEventType_WATCH_EVENT_TYPE_DELETE, Key: []byte("k"), Version: 2, Revision: 11, Timestamp: 1},
			{Type: pb.WatchEventType(99), Key: []byte("later")},
		},
	}}
	tr := startWatchServer(t, srv)

	s, err := tr.RequestStream(context.Background(), "quicbaas.KV", "Watch",
		&service.WatchRequest{Key: []byte("k"), WatchID: 3, ProgressNotify: true})
	require.NoError(t, err)
	msg, err := s.Recv()
	require.NoError(t, err)
	assert.Equal(t, &service.WatchResponse{
		WatchID: 3, Canceled: true, CancelReason: "compacted", CompactRevision: 5, Revision: 12,
		Events: []*service.WatchEvent{
			{Type: service.WatchEventTypeDelete, Key: []byte("k"), Version: 2, Revision: 11, Timestamp: 1},
			{Type: service.WatchEventTypeUnspecified, Key: []byte("later")},
		},
	}, msg)

	got := waitFor(t, srv.got, "the server's request")
	assert.Equal(t, int64(3), got.WatchId)
	assert.True(t, got.ProgressNotify)

	assert.True(t, sdkerrors.IsUnimplemented(s.Send("x")))
	assert.NoError(t, s.CloseSend())
	_, err = s.Recv()
	assert.Equal(t, io.EOF, err, "a graceful end is io.EOF")
	assert.NoError(t, s.Close())
}

func TestKVWatch_ServerRefusalIsTyped(t *testing.T) {
	srv := newWatchServer()
	srv.end = status.Error(codes.PermissionDenied, "no")
	tr := startWatchServer(t, srv)

	s, err := tr.RequestStream(context.Background(), "quicbaas.KV", "Watch", &service.WatchRequest{Key: []byte("k")})
	require.NoError(t, err)
	_, err = s.Recv()
	assert.True(t, sdkerrors.IsForbidden(err), "got %v", err)
}

// TestKVWatch_EndClosesTheEvents proves no watcher is left behind: whichever
// side ends the watch, the event channel closes, which the watcher's receive
// goroutine does as it returns, and Err reports a refusal or a cancellation.
func TestKVWatch_EndClosesTheEvents(t *testing.T) {
	t.Run("the caller's context is canceled", func(t *testing.T) {
		srv := newWatchServer()
		srv.hold = true
		tr := startWatchServer(t, srv)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w, err := kv.NewClient(tr).Watch(ctx, "k")
		require.NoError(t, err)
		waitFor(t, srv.got, "the server's request")

		cancel()
		assert.Nil(t, waitFor(t, w.Events(), "the end of the watch"))
		assert.Equal(t, sdkerrors.CodeCanceled, sdkerrors.Code(w.Err()), "got %v", w.Err())
		waitFor(t, srv.left, "the server to see the watcher leave")
		assert.NoError(t, w.Close())
	})

	t.Run("the watcher is closed", func(t *testing.T) {
		srv := newWatchServer()
		srv.hold = true
		tr := startWatchServer(t, srv)
		w, err := kv.NewClient(tr).Watch(context.Background(), "k")
		require.NoError(t, err)
		waitFor(t, srv.got, "the server's request")

		require.NoError(t, w.Close())
		assert.Nil(t, waitFor(t, w.Events(), "the end of the watch"))
		waitFor(t, srv.left, "the server to see the watcher leave")
	})

	t.Run("the server refuses", func(t *testing.T) {
		srv := newWatchServer()
		srv.end = status.Error(codes.PermissionDenied, "no")
		tr := startWatchServer(t, srv)
		w, err := kv.NewClient(tr).Watch(context.Background(), "k")
		require.NoError(t, err)

		assert.Nil(t, waitFor(t, w.Events(), "the end of the watch"))
		assert.True(t, sdkerrors.IsForbidden(w.Err()), "got %v", w.Err())
		assert.NoError(t, w.Close())
	})
}

func TestKVWatch_RefusedBeforeAStream(t *testing.T) {
	srv := newWatchServer()
	tr := startWatchServer(t, srv)
	ctx := context.Background()

	_, err := tr.RequestStream(ctx, "quicbaas.KV", "List", &service.ListRequest{})
	assert.True(t, sdkerrors.IsUnimplemented(err), "got %v", err)

	for name, req := range map[string]interface{}{
		"nil":            nil,
		"nil pointer":    (*service.WatchRequest)(nil),
		"wrong type":     &service.GetRequest{},
		"unknown filter": &service.WatchRequest{Key: []byte("k"), Filters: []service.WatchEventType{service.WatchEventTypeUnspecified}},
	} {
		_, err := tr.RequestStream(ctx, "quicbaas.KV", "Watch", req)
		assert.True(t, sdkerrors.IsInvalidInput(err), "%s: got %v", name, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = tr.RequestStream(canceled, "quicbaas.KV", "Watch", &service.WatchRequest{Key: []byte("k")})
	assert.Error(t, err, "a canceled context opens no stream")
	assert.Empty(t, srv.got)
}
