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
	"sync/atomic"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const kvWatchOp = "grpc.kv.Watch"

// kvWatchTypesToProto maps SDK watch event types to their wire values.
var kvWatchTypesToProto = map[service.WatchEventType]pb.WatchEventType{
	service.WatchEventTypePut:    pb.WatchEventType_WATCH_EVENT_TYPE_PUT,
	service.WatchEventTypeDelete: pb.WatchEventType_WATCH_EVENT_TYPE_DELETE,
}

// kvWatchTypesFromProto maps wire event types to SDK watch event types. A type
// missing from the map stays unspecified, which the KV client does not deliver.
var kvWatchTypesFromProto = map[pb.WatchEventType]service.WatchEventType{
	pb.WatchEventType_WATCH_EVENT_TYPE_PUT:    service.WatchEventTypePut,
	pb.WatchEventType_WATCH_EVENT_TYPE_DELETE: service.WatchEventTypeDelete,
}

// isKVStreamService reports whether a streaming request targets the KV
// service. The server serves it as quicbaas.v1.QuicBaaS.
func isKVStreamService(svc string) bool {
	return svc == kvServicePrefix
}

// openKVWatch opens the QuicBaaS.Watch server stream. The pooled connection is
// held by the returned stream and given back when it ends.
func openKVWatch(ctx context.Context, t *Transport, conn *grpc.ClientConn, method string, req interface{}) (transport.Stream, error) {
	if method != "Watch" {
		return nil, errors.NewUnimplemented("grpc.kv."+method, "not a KV streaming method on the gRPC transport")
	}
	r, ok := req.(*service.WatchRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(kvWatchOp, "invalid request type, expected *service.WatchRequest")
	}
	filters := make([]pb.WatchEventType, 0, len(r.Filters))
	for _, f := range r.Filters {
		wire, ok := kvWatchTypesToProto[f]
		if !ok {
			return nil, errors.NewInvalidInput(kvWatchOp, "filters must be PUT or DELETE")
		}
		filters = append(filters, wire)
	}
	// The stream owns a cancellable context so Close can end the RPC even
	// when the caller's context never ends.
	streamCtx, cancel := context.WithCancel(ctx)
	ws, err := pb.NewQuicBaaSClient(conn).Watch(streamCtx, &pb.WatchRequest{
		Key:            r.Key,
		IsPrefix:       r.IsPrefix,
		StartRevision:  r.StartRevision,
		PrevKv:         r.PrevKV,
		ProgressNotify: r.ProgressNotify,
		Filters:        filters,
		WatchId:        r.WatchID,
	})
	if err != nil {
		cancel()
		return nil, kvWatchError(err)
	}
	return &kvWatchStream{stream: ws, cancel: cancel, transport: t, conn: conn}, nil
}

// kvWatchStream adapts the generated watch client to transport.Stream,
// converting each proto response to the SDK response.
type kvWatchStream struct {
	stream    pb.QuicBaaS_WatchClient
	cancel    context.CancelFunc
	transport *Transport
	conn      *grpc.ClientConn
	released  atomic.Bool
}

// Send is not supported: the watch is server-to-client only.
func (s *kvWatchStream) Send(interface{}) error {
	return errors.NewUnimplemented(kvWatchOp, "send not supported on a server-streaming RPC")
}

// CloseSend is a no-op: the generated client already half-closed the stream.
func (s *kvWatchStream) CloseSend() error { return nil }

// Close cancels the RPC, which ends any blocked Recv, and then returns the
// pooled connection. A second Close is a no-op.
func (s *kvWatchStream) Close() error {
	s.release()
	return nil
}

// Recv reads the next batch of changes. The end of the stream is io.EOF.
func (s *kvWatchStream) Recv() (interface{}, error) {
	resp, err := s.stream.Recv()
	if err != nil {
		s.release()
		return nil, kvWatchError(err)
	}
	return kvWatchResponseFromProto(resp), nil
}

// release cancels the RPC and gives the pooled connection back, exactly once.
func (s *kvWatchStream) release() {
	if s.released.CompareAndSwap(false, true) {
		s.cancel()
		s.transport.returnConn(s.conn)
	}
}

// kvWatchError keeps a graceful end of the stream as io.EOF and maps every
// other failure to its typed SDK error.
func kvWatchError(err error) error {
	if stderrors.Is(err, io.EOF) {
		return io.EOF
	}
	return convertGRPCError(err, kvWatchOp)
}

func kvWatchResponseFromProto(resp *pb.WatchResponse) *service.WatchResponse {
	events := make([]*service.WatchEvent, 0, len(resp.GetEvents()))
	for _, e := range resp.GetEvents() {
		eventType := kvWatchTypesFromProto[e.GetType()]
		// proto3 reads an empty value back as nil: a put always has a value.
		value := e.GetValue()
		if eventType == service.WatchEventTypePut && value == nil {
			value = []byte{}
		}
		events = append(events, &service.WatchEvent{
			Type:      eventType,
			Key:       e.GetKey(),
			Value:     value,
			PrevValue: e.GetPrevValue(),
			Version:   e.GetVersion(),
			Revision:  e.GetRevision(),
			Timestamp: e.GetTimestamp(),
		})
	}
	return &service.WatchResponse{
		WatchID:         resp.GetWatchId(),
		Created:         resp.GetCreated(),
		Canceled:        resp.GetCanceled(),
		CancelReason:    resp.GetCancelReason(),
		CompactRevision: resp.GetCompactRevision(),
		Events:          events,
		Revision:        resp.GetRevision(),
	}
}
