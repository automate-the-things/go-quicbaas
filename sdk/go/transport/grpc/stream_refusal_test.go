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
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// wireRecorder records the full method name of every RPC a transport opens and
// fails the RPC before it leaves the process.
type wireRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *wireRecorder) record(path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = append(r.paths, path)
	return status.Error(codes.FailedPrecondition, "recorded, not sent")
}

// take returns the names recorded since the last take.
func (r *wireRecorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	paths := r.paths
	r.paths = nil
	return paths
}

// newRecordedTransport returns a transport whose RPCs end in the recorder.
func newRecordedTransport(t *testing.T) (*Transport, *wireRecorder) {
	t.Helper()
	rec := &wireRecorder{}
	conn, err := grpc.NewClient("passthrough:///unused",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(func(_ context.Context, method string, _, _ any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
			return rec.record(method)
		}),
		grpc.WithStreamInterceptor(func(_ context.Context, _ *grpc.StreamDesc, _ *grpc.ClientConn, method string, _ grpc.Streamer, _ ...grpc.CallOption) (grpc.ClientStream, error) {
			return nil, rec.record(method)
		}))
	require.NoError(t, err)
	tr := &Transport{cfg: &transport.Config{}, conn: conn}
	t.Cleanup(func() { assert.NoError(t, tr.Close()) })
	return tr, rec
}

// TestRequestStream_UnknownServiceIsRefused proves a service without a stream
// of its own is refused with a typed error and no RPC is opened for it.
func TestRequestStream_UnknownServiceIsRefused(t *testing.T) {
	tr, rec := newRecordedTransport(t)
	ctx := context.Background()

	for _, svc := range []string{"test.Service", "quicbaas.KVStore", "quicbaas.ObjectStorage", "quicbaas.v1.QuicBaaS", ""} {
		for name, req := range map[string]interface{}{"no request": nil, "proto request": &emptypb.Empty{}} {
			s, err := tr.RequestStream(ctx, svc, "Watch", req)
			assert.Nil(t, s, "%q, %s", svc, name)
			assert.True(t, sdkerrors.IsUnimplemented(err), "%q, %s: got %v", svc, name, err)
			assert.Empty(t, rec.take(), "%q, %s", svc, name)
		}
	}
}

// TestObjectStorageStreams_RefusedBeforeAnRPC drives the public client whose
// streams this transport does not carry: the caller gets an error at once.
func TestObjectStorageStreams_RefusedBeforeAnRPC(t *testing.T) {
	tr, rec := newRecordedTransport(t)
	client := objectstorage.NewClient(tr)

	_, err := client.StreamPutObject(context.Background(), objectstorage.StreamPutOptions{Key: "ns:k"})
	assert.ErrorContains(t, err, "StreamPutObject")
	_, err = client.StreamGetObject(context.Background(), &objectstorage.GetObjectRequest{Key: "ns:k"})
	assert.ErrorContains(t, err, "StreamGetObject")
	assert.Empty(t, rec.take())
}
