// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package apimodule

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// fakeServerStream is a grpc.ServerStream whose Context returns ctx.
type fakeServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *fakeServerStream) Context() context.Context { return s.ctx }

func TestUnixPeerOnly_RefusesNonUnixPeer(t *testing.T) {
	var unaryRan, streamRan bool
	desc := &grpc.ServiceDesc{
		ServiceName: "test.v1.Probe",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{{
			MethodName: "Call",
			Handler: func(_ any, _ context.Context, _ func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				unaryRan = true
				return "ok", nil
			},
		}},
		Streams: []grpc.StreamDesc{{
			StreamName: "Watch",
			Handler: func(_ any, _ grpc.ServerStream) error {
				streamRan = true
				return nil
			},
			ServerStreams: true,
		}},
	}
	wrapped := unixPeerOnly(desc)
	require.Len(t, wrapped.Methods, 1)
	require.Len(t, wrapped.Streams, 1)
	assert.Equal(t, desc.ServiceName, wrapped.ServiceName)

	cases := []struct {
		name string
		ctx  context.Context
		runs bool
	}{
		{"tcp peer", peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4433}}), false},
		{"no peer", context.Background(), false},
		{"unix peer", peer.NewContext(context.Background(), &peer.Peer{Addr: &net.UnixAddr{Name: "s", Net: "unix"}}), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			unaryRan, streamRan = false, false

			_, err := wrapped.Methods[0].Handler(nil, tc.ctx, func(any) error { return nil }, nil)
			assert.Equal(t, tc.runs, unaryRan, "unary handler ran")
			if tc.runs {
				assert.NoError(t, err)
			} else {
				assert.Equal(t, codes.Unimplemented, status.Code(err), "unary: %v", err)
			}

			err = wrapped.Streams[0].Handler(nil, &fakeServerStream{ctx: tc.ctx})
			assert.Equal(t, tc.runs, streamRan, "stream handler ran")
			if tc.runs {
				assert.NoError(t, err)
			} else {
				assert.Equal(t, codes.Unimplemented, status.Code(err), "stream: %v", err)
			}
		})
	}
}

// captureRegistrar records the service descriptors registered with it.
type captureRegistrar map[string]*grpc.ServiceDesc

func (c captureRegistrar) RegisterService(desc *grpc.ServiceDesc, _ any) { c[desc.ServiceName] = desc }

// TestModule_TrustedCAServiceServedToUnixAndTCPPeers: the node owns the Unix
// socket when network serving is on, and serves only what the module
// registers, so TrustedCAService is registered there, for Unix and TCP peers (gRPC only, never QUIC).
func TestModule_TrustedCAServiceServedToUnixAndTCPPeers(t *testing.T) {
	m, err := NewModule(func() service.QuicBaaS { return nil }, testLogger(t))
	require.NoError(t, err)
	reg := captureRegistrar{}
	m.RegisterGRPC(reg)
	desc := reg[pb.TrustedCAService_ServiceDesc.ServiceName]
	require.NotNil(t, desc, "TrustedCAService must be registered by the module")

	var handler grpc.MethodHandler
	for _, md := range desc.Methods {
		if md.MethodName == "GetCABundle" {
			handler = md.Handler
		}
	}
	require.NotNil(t, handler, "GetCABundle must be served")

	unixCtx := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.UnixAddr{Name: "s", Net: "unix"}})
	_, err = handler(nil, unixCtx, func(any) error { return nil }, nil)
	assert.NotEqual(t, codes.Unimplemented, status.Code(err), "a Unix peer reaches the service: %v", err)

	tcpCtx := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4433}})
	_, err = handler(nil, tcpCtx, func(any) error { return nil }, nil)
	assert.NotEqual(t, codes.Unimplemented, status.Code(err), "a TCP peer reaches the service: %v", err)

	// QUIC still never projects it.
	quic := captureRegistrar{}
	m.RegisterQUIC(quic)
	assert.Nil(t, quic[pb.TrustedCAService_ServiceDesc.ServiceName], "TrustedCAService is gRPC-only")
}
