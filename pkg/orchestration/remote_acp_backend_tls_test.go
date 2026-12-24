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

package orchestration

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// bufTLSServerName is the name the test daemon certificate carries; test
// clients verify the daemon against it.
const bufTLSServerName = "bufnet"

var (
	bufTLSOnce   sync.Once
	bufTLSServer *tls.Config
	bufTLSClient *tls.Config
)

// bufTLS returns a server TLS config with a self-signed certificate for
// bufTLSServerName and a client config that verifies it, built once.
func bufTLS(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	bufTLSOnce.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			panic(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: bufTLSServerName},
			DNSNames:              []string{bufTLSServerName},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(24 * time.Hour),
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			panic(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			panic(err)
		}
		roots := x509.NewCertPool()
		roots.AddCert(cert)
		bufTLSServer = &tls.Config{
			Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}},
			MinVersion:   tls.VersionTLS12,
		}
		// The client presents the same certificate: the node link is mutual TLS,
		// so a backend that dials itself needs the control plane's certificate.
		bufTLSClient = &tls.Config{
			Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}},
			RootCAs:      roots, ServerName: bufTLSServerName, MinVersion: tls.VersionTLS12,
		}
	})
	return bufTLSServer, bufTLSClient.Clone()
}

// startTLSBufconnDaemon is startBufconnDaemon serving TLS: a token-carrying
// backend sends its RPCs only over a secure transport, so a test backend with
// its own ConnDialer dials this daemon through dialer().
func startTLSBufconnDaemon(t *testing.T, svc proto.FleetRuntimeServer) *bufconnDaemon {
	t.Helper()
	if svc == nil {
		svc = &fakeDaemonServer{}
	}
	serverTLS, clientTLS := bufTLS(t)
	lis := bufconn.Listen(remoteBackendBufSize)
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	proto.RegisterFleetRuntimeServer(server, svc)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	d := &bufconnDaemon{lis: lis, server: server, clientTLS: clientTLS}
	if fake, ok := svc.(*fakeDaemonServer); ok {
		d.svc = fake
	}
	return d
}

// bearerRecorder records the authorization header of every ListModels call.
type bearerRecorder struct {
	proto.UnimplementedFleetRuntimeServer
	calls atomic.Int32
	seen  atomic.Value // string
}

func (r *bearerRecorder) ListModels(ctx context.Context, _ *proto.ListModelsRequest) (*proto.ListModelsResponse, error) {
	r.calls.Add(1)
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get("authorization"); len(v) > 0 {
			r.seen.Store(v[0])
		}
	}
	return &proto.ListModelsResponse{}, nil
}

// A token-carrying backend never writes its bearer to a plaintext
// connection: one a ConnDialer built without TLS is refused by gRPC before
// the request leaves, so the plaintext daemon never sees the call, while the
// same backend over a verified TLS connection reaches the daemon with its
// bearer. One that would dial the daemon itself is refused at construction
// unless its ClientTLSConfig verifies the daemon.
func TestRemoteACPBackend_BearerTokenNeverCrossesPlaintext(t *testing.T) {
	t.Parallel()

	plain := &bearerRecorder{}
	lis := bufconn.Listen(remoteBackendBufSize)
	server := grpc.NewServer()
	proto.RegisterFleetRuntimeServer(server, plain)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)

	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: newDaemonRegistration(),
		Backend:      "acp",
		Logger:       &agentTestLogger{},
		TokenSource:  &stubTokenSource{token: &oauth2.Token{AccessToken: "secret-bearer"}},
		ConnDialer: func(_ context.Context, target string) (*grpc.ClientConn, error) {
			return grpc.NewClient("passthrough:///"+target,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })
	if _, err := backend.ListModels(context.Background()); err == nil {
		t.Fatal("a token-carrying backend sent an RPC over plaintext")
	}
	if n := plain.calls.Load(); n != 0 {
		t.Fatalf("the plaintext daemon received %d call(s), want 0", n)
	}
	if v := plain.seen.Load(); v != nil {
		t.Fatalf("the plaintext daemon received the bearer %q", v)
	}

	secure := &bearerRecorder{}
	daemon := startTLSBufconnDaemon(t, secure)
	tlsBackend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: newDaemonRegistration(),
		Backend:      "acp",
		Logger:       &agentTestLogger{},
		TokenSource:  &stubTokenSource{token: &oauth2.Token{AccessToken: "secret-bearer"}},
		ConnDialer:   daemon.dialer(),
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend over TLS: %v", err)
	}
	t.Cleanup(func() { _ = tlsBackend.CloseAll() })
	if _, err := tlsBackend.ListModels(context.Background()); err != nil {
		t.Fatalf("ListModels over TLS: %v", err)
	}
	if v, _ := secure.seen.Load().(string); v != "Bearer secret-bearer" {
		t.Fatalf("the TLS daemon saw authorization %q, want the bearer", v)
	}

	for name, cfg := range map[string]*tls.Config{
		"no TLS":         nil,
		"unverified TLS": unverifiedTLS(),
	} {
		b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
			Registration:    newDaemonRegistration(),
			Backend:         "acp",
			Logger:          &agentTestLogger{},
			TokenSource:     testBearerTokenSource(),
			ClientTLSConfig: cfg,
		})
		if !errors.Is(err, ErrRemoteBackendInsecureTransport) || b != nil {
			t.Fatalf("%s: backend %v, error %v; want nil, ErrRemoteBackendInsecureTransport", name, b, err)
		}
	}
	_, clientTLS := bufTLS(t)
	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:    newDaemonRegistration(),
		Backend:         "acp",
		Logger:          &agentTestLogger{},
		TokenSource:     testBearerTokenSource(),
		ClientTLSConfig: clientTLS,
	})
	if err != nil {
		t.Fatalf("verified TLS: %v", err)
	}
	_ = b.CloseAll()
}

// unverifiedTLS is a client TLS config that skips verification of the
// daemon's certificate: the shape a token-carrying backend must refuse.
func unverifiedTLS() *tls.Config {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	c.InsecureSkipVerify = true
	return c
}

// A custom ConnDialer that builds TLS with verification switched off still
// reports a secure transport, so the bearer would reach a peer nobody
// verified. The backend refuses every RPC on such a connection before the
// token is written.
func TestRemoteACPBackend_CustomDialerUnverifiedTLSNeverCarriesTheBearer(t *testing.T) {
	t.Parallel()

	rec := &bearerRecorder{}
	daemon := startTLSBufconnDaemon(t, rec)
	daemon.clientTLS = unverifiedTLS()
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: newDaemonRegistration(),
		Backend:      "acp",
		Logger:       &agentTestLogger{},
		TokenSource:  &stubTokenSource{token: &oauth2.Token{AccessToken: "secret-bearer"}},
		ConnDialer:   daemon.dialer(),
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })
	if _, err := backend.ListModels(context.Background()); err == nil {
		t.Fatal("a token-carrying backend sent an RPC to an unverified TLS peer")
	}
	if n := rec.calls.Load(); n != 0 {
		t.Fatalf("the unverified peer received %d call(s), want 0", n)
	}
	if v := rec.seen.Load(); v != nil {
		t.Fatalf("the unverified peer received the bearer %q", v)
	}
}

// testDaemonTLS is the ClientTLSConfig of a test backend that dials the
// daemon itself.
func testDaemonTLS(t *testing.T) *tls.Config {
	_, client := bufTLS(t)
	return client
}
