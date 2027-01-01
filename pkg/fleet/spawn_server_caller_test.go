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

package fleet

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// callerBearer sends a bearer token with every call of a connection.
type callerBearer struct{}

func (callerBearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer a-token-the-node-never-reads"}, nil
}

func (callerBearer) RequireTransportSecurity() bool { return true }

// A bearer token is no substitute for the control plane's client certificate:
// every method the service's descriptor lists, unary or stream, refuses a
// caller that sends one without that certificate. The methods come from the
// descriptor, so one added later is covered too.
func TestSpawnServer_EveryMethodRefusesABearerWithoutTheControlPlaneCertificate(t *testing.T) {
	l := startNodeLink(t)
	for _, tc := range []struct {
		name  string
		creds credentials.TransportCredentials
		// want is the refusal's code: the handshake's without a certificate,
		// the caller check's with one that is not the control plane's.
		want codes.Code
	}{
		{name: "no certificate", creds: l.callerTLS(), want: codes.Unavailable},
		{name: "another node's certificate", creds: l.callerTLS(l.otherNode), want: codes.Unauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := grpc.NewClient("passthrough:///"+l.addr,
				grpc.WithTransportCredentials(tc.creds), grpc.WithPerRPCCredentials(callerBearer{}))
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			for _, md := range fleetRuntimeMethods(t) {
				full := "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
				if err := invokeMethod(conn, md); status.Code(err) != tc.want {
					t.Errorf("%s: err = %v, want code %s", md.Name(), err, tc.want)
				}
				if got := l.accepted.of(full); got != 0 {
					t.Errorf("%s: the handler was entered %d times for a refused caller", md.Name(), got)
				}
			}
		})
	}
}

// callerStream is a server stream of a call arriving with ctx.
type callerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s callerStream) Context() context.Context { return s.ctx }

// The caller check does not lean on the handshake: a TLS caller that presented
// no certificate is refused by the interceptors themselves, for every method
// and stream the service registers.
func TestSpawnServer_InterceptorsRefuseEveryMethodWithoutACertificate(t *testing.T) {
	srv := &GRPCSpawnServer{}
	ctx := peer.NewContext(context.Background(), &peer.Peer{AuthInfo: credentials.TLSInfo{}})
	desc := proto.FleetRuntime_ServiceDesc
	if got, want := len(desc.Methods)+len(desc.Streams), len(fleetRuntimeMethods(t)); got != want || got == 0 {
		t.Fatalf("the service registers %d methods and streams, its descriptor lists %d", got, want)
	}
	for _, m := range desc.Methods {
		_, err := srv.unaryCallerInterceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/" + desc.ServiceName + "/" + m.MethodName},
			func(context.Context, any) (any, error) {
				t.Errorf("%s: the handler was entered", m.MethodName)
				return nil, nil
			})
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: err = %v, want Unauthenticated", m.MethodName, err)
		}
	}
	for _, m := range desc.Streams {
		err := srv.streamCallerInterceptor(nil, callerStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: "/" + desc.ServiceName + "/" + m.StreamName},
			func(any, grpc.ServerStream) error {
				t.Errorf("%s: the handler was entered", m.StreamName)
				return nil
			})
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: err = %v, want Unauthenticated", m.StreamName, err)
		}
	}
}
