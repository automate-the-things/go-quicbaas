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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The names the node link's certificates carry in these tests.
const (
	linkControlPlaneName = "control-plane.quicbaas.test"
	linkNodeName         = "node-a"
	linkOtherNodeName    = "node-b"
	linkTenant           = "tenant-a"
)

// linkCA is a certificate authority minted for one test.
type linkCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newLinkCA(t *testing.T, name string) *linkCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CA certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &linkCA{cert: cert, key: key, pool: pool}
}

// issue mints a leaf named cn (also its DNS name) for loopback.
func (ca *linkCA) issue(t *testing.T, cn string, usages ...x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  usages,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("leaf certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// nodeLink is a fleet node serving its runtime link over loopback TCP, and
// the certificates of the parties that may or may not call it.
type nodeLink struct {
	addr         string
	ca           *linkCA
	controlPlane tls.Certificate
	otherNode    tls.Certificate
}

// startNodeLink starts a node the way the fleet node daemon does: its
// enrollment certificate, the cluster CA and the control plane's name.
func startNodeLink(t *testing.T) *nodeLink {
	t.Helper()
	ca := newLinkCA(t, "cluster CA")
	nodeCert := ca.issue(t, linkNodeName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)

	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        &testLogger{t: t},
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:              rt,
		BindAddr:             "127.0.0.1:0",
		Logger:               &testLogger{t: t},
		ServerTLSConfig:      NodeLinkServerTLSConfig(nodeCert, ca.pool),
		ControlPlaneIdentity: linkControlPlaneName,
	})
	if err != nil {
		t.Fatalf("NewGRPCSpawnServer: %v", err)
	}
	srv.SetIdentity(newTestIdentity())
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	})
	return &nodeLink{
		addr:         srv.Addr(),
		ca:           ca,
		controlPlane: ca.issue(t, linkControlPlaneName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth),
		otherNode:    ca.issue(t, linkOtherNodeName, x509.ExtKeyUsageClientAuth),
	}
}

// testNodeLinkTLS is a node link TLS configuration from a CA minted for the
// test, for tests of the server that make no call over it.
func testNodeLinkTLS(t *testing.T) *tls.Config {
	t.Helper()
	ca := newLinkCA(t, "cluster CA")
	return NodeLinkServerTLSConfig(ca.issue(t, linkNodeName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth), ca.pool)
}

// callerTLS is the TLS a caller dials the node with: it trusts the cluster
// CA, expects the node's name, and presents the given certificates.
func (l *nodeLink) callerTLS(certs ...tls.Certificate) credentials.TransportCredentials {
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      l.ca.pool,
		ServerName:   linkNodeName,
		Certificates: certs,
	})
}

func (l *nodeLink) dial(t *testing.T, creds credentials.TransportCredentials) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient("passthrough:///"+l.addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// fleetRuntimeMethods lists every method of the fleet runtime service from
// its descriptor, so a method added to the service is covered here too.
func fleetRuntimeMethods(t *testing.T) []protoreflect.MethodDescriptor {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(proto.FleetRuntime_ServiceDesc.ServiceName))
	if err != nil {
		t.Fatalf("fleet runtime service descriptor: %v", err)
	}
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if !ok {
		t.Fatalf("%s is a %T, not a service", proto.FleetRuntime_ServiceDesc.ServiceName, d)
	}
	methods := make([]protoreflect.MethodDescriptor, 0, sd.Methods().Len())
	for i := 0; i < sd.Methods().Len(); i++ {
		methods = append(methods, sd.Methods().Get(i))
	}
	if len(methods) == 0 {
		t.Fatal("fleet runtime service has no methods")
	}
	return methods
}

// invokeMethod calls one method with a request naming the node's tenant,
// whether the method is unary or streaming, and returns the call's error.
func invokeMethod(conn *grpc.ClientConn, md protoreflect.MethodDescriptor) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	full := "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
	in := dynamicpb.NewMessage(md.Input())
	if f := md.Input().Fields().ByName("tenant_id"); f != nil {
		in.Set(f, protoreflect.ValueOfString(linkTenant))
	}
	out := dynamicpb.NewMessage(md.Output())
	if !md.IsStreamingClient() && !md.IsStreamingServer() {
		return conn.Invoke(ctx, full, in, out)
	}
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{
		StreamName:    string(md.Name()),
		ServerStreams: md.IsStreamingServer(),
		ClientStreams: md.IsStreamingClient(),
	}, full)
	if err != nil {
		return err
	}
	if err := stream.SendMsg(in); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	if err := stream.RecvMsg(out); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// refusedOnLink reports whether a call was refused by the link itself (the
// handshake or the caller's identity) rather than served by a handler.
func refusedOnLink(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.Unauthenticated:
		return true
	default:
		return false
	}
}

// assertEveryMethodRefused calls every method as the control plane (served)
// and then as the given caller (refused on the link).
func assertEveryMethodRefused(t *testing.T, l *nodeLink, caller credentials.TransportCredentials) {
	t.Helper()
	served := l.dial(t, l.callerTLS(l.controlPlane))
	refused := l.dial(t, caller)
	for _, md := range fleetRuntimeMethods(t) {
		if err := invokeMethod(served, md); refusedOnLink(err) {
			t.Errorf("%s: the control plane was refused: %v", md.Name(), err)
		}
		if err := invokeMethod(refused, md); !refusedOnLink(err) {
			t.Errorf("%s: caller was served (err=%v), want refused on the link", md.Name(), err)
		}
	}
}

func TestSpawnServer_NoTLSConfigRefusesToStart(t *testing.T) {
	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        &testLogger{t: t},
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:  rt,
		BindAddr: "127.0.0.1:0",
		Logger:   &testLogger{t: t},
	})
	if err == nil {
		err = srv.Start(context.Background())
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Stop(ctx)
		})
	}
	if err == nil {
		t.Fatal("a node server without a TLS configuration started; want it refused")
	}
	var tlsErr *SpawnServerTLSRequiredError
	if !errors.As(err, &tlsErr) {
		t.Fatalf("err = %T %v, want *SpawnServerTLSRequiredError", err, err)
	}
}

func TestSpawnServer_PlaintextClientRefused(t *testing.T) {
	l := startNodeLink(t)
	assertEveryMethodRefused(t, l, insecure.NewCredentials())
}

func TestSpawnServer_NoClientCertificateRefused(t *testing.T) {
	l := startNodeLink(t)
	assertEveryMethodRefused(t, l, l.callerTLS())
}

func TestSpawnServer_AnotherNodesCertificateRefused(t *testing.T) {
	l := startNodeLink(t)
	assertEveryMethodRefused(t, l, l.callerTLS(l.otherNode))
}

func TestSpawnServer_ForeignCARefused(t *testing.T) {
	l := startNodeLink(t)
	foreign := newLinkCA(t, "foreign CA")
	impostor := foreign.issue(t, linkControlPlaneName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	assertEveryMethodRefused(t, l, l.callerTLS(impostor))
}

func TestSpawnServer_EmptyTenantRefused(t *testing.T) {
	backend := &spawnBackend{}
	_, client, cleanup := buildSpawnServer(t, backend, newTestIdentity())
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := client.Spawn(ctx, &proto.SpawnSessionRequest{Backend: "acp"})
	if status.Code(err) != codes.PermissionDenied {
		t.Errorf("Spawn with no tenant: code = %v (err=%v), want PermissionDenied", status.Code(err), err)
	}
	if got := backend.spawnCalls.Load(); got != 0 {
		t.Errorf("backend Spawn calls = %d, want 0", got)
	}
}
