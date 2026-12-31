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
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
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

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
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
	return ca.issueWith(t, cn, nil, usages...)
}

// controlPlaneCredential mints the node-link client credential a cluster
// member's CA issues itself: clientAuth and the control-plane marker.
func (ca *linkCA) controlPlaneCredential(t *testing.T, cn string) tls.Certificate {
	t.Helper()
	return ca.issueWith(t, cn, []pkix.Extension{NodeLinkControlPlaneExtension()}, x509.ExtKeyUsageClientAuth)
}

// issueWith mints a leaf named cn (also its DNS name) for loopback, carrying
// the given extra extensions.
func (ca *linkCA) issueWith(t *testing.T, cn string, exts []pkix.Extension, usages ...x509.ExtKeyUsage) tls.Certificate {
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
		SerialNumber:    serial,
		Subject:         pkix.Name{CommonName: cn},
		DNSNames:        []string{cn},
		IPAddresses:     []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:       time.Now().Add(-time.Hour),
		NotAfter:        time.Now().Add(time.Hour),
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtKeyUsage:     usages,
		ExtraExtensions: exts,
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

// acceptedCalls records the full method name of every call the node link
// accepted and handed to its handler.
type acceptedCalls struct {
	mu    sync.Mutex
	count map[string]int
}

func (a *acceptedCalls) record(fullMethod string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.count == nil {
		a.count = map[string]int{}
	}
	a.count[fullMethod]++
}

func (a *acceptedCalls) of(fullMethod string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count[fullMethod]
}

// nodeLink is a fleet node serving its runtime link over loopback TCP, and
// the certificates of the parties that may or may not call it.
type nodeLink struct {
	srv      *GRPCSpawnServer
	addr     string
	ca       *linkCA
	accepted *acceptedCalls
	// controlPlane is the control plane's node-link client credential.
	controlPlane tls.Certificate
	// otherNode is another enrolled node's certificate.
	otherNode tls.Certificate
	// namedLikeControlPlane is an agent certificate from the cluster CA that
	// carries the control plane's name, without the control-plane marker.
	namedLikeControlPlane tls.Certificate
}

// startNodeLink starts a node the way the fleet node daemon does: its
// enrollment certificate and the cluster CA. configure may set further
// dependencies of its server.
func startNodeLink(t *testing.T, configure ...func(*GRPCSpawnServerDeps)) *nodeLink {
	t.Helper()
	ca := newLinkCA(t, "cluster CA")
	nodeCert := ca.issue(t, linkNodeName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)

	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	deps := GRPCSpawnServerDeps{
		Runtime:         rt,
		BindAddr:        "127.0.0.1:0",
		Logger:          newTestLogger(t),
		ServerTLSConfig: NodeLinkServerTLSConfig(nodeCert, ca.pool),
	}
	for _, set := range configure {
		set(&deps)
	}
	srv, err := NewGRPCSpawnServer(deps)
	if err != nil {
		t.Fatalf("NewGRPCSpawnServer: %v", err)
	}
	accepted := &acceptedCalls{}
	srv.onCallAccepted = accepted.record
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
		srv:                   srv,
		addr:                  srv.Addr(),
		ca:                    ca,
		accepted:              accepted,
		controlPlane:          ca.controlPlaneCredential(t, linkControlPlaneName),
		otherNode:             ca.issue(t, linkOtherNodeName, x509.ExtKeyUsageClientAuth),
		namedLikeControlPlane: ca.issue(t, linkControlPlaneName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth),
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

// presentingTLS is a caller that hands cert to the node link whatever CAs the
// node link names as acceptable.
func (l *nodeLink) presentingTLS(cert tls.Certificate) credentials.TransportCredentials {
	return credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    l.ca.pool,
		ServerName: linkNodeName,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &cert, nil
		},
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

// assertEveryMethodRefused calls every method of the service's descriptor
// as the given caller, which must be refused on the link with no handler
// entered, and then as the control plane, whose call must reach the handler.
func assertEveryMethodRefused(t *testing.T, l *nodeLink, caller credentials.TransportCredentials) {
	t.Helper()
	refused := l.dial(t, caller)
	served := l.dial(t, l.callerTLS(l.controlPlane))
	for _, md := range fleetRuntimeMethods(t) {
		full := "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
		if err := invokeMethod(refused, md); !refusedOnLink(err) {
			t.Errorf("%s: caller got err=%v, want refused on the link", md.Name(), err)
		}
		if got := l.accepted.of(full); got != 0 {
			t.Errorf("%s: the handler was entered %d times for a refused caller", md.Name(), got)
		}
		_ = invokeMethod(served, md)
		if got := l.accepted.of(full); got != 1 {
			t.Errorf("%s: the handler was entered %d times for the control plane, want 1", md.Name(), got)
		}
	}
}

func TestSpawnServer_NoTLSConfigRefusesToStart(t *testing.T) {
	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:  rt,
		BindAddr: "127.0.0.1:0",
		Logger:   newTestLogger(t),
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

// The foreign CA's certificate reaches the node link and the node link
// refuses it for its issuer: the caller hands it over whatever CAs the node
// link names, and the node link answers with an unknown-authority or
// bad-certificate alert, never the alert for a missing certificate.
func TestSpawnServer_ForeignCARefused(t *testing.T) {
	l := startNodeLink(t)
	foreign := newLinkCA(t, "foreign CA")
	impostor := foreign.controlPlaneCredential(t, linkControlPlaneName)
	assertEveryMethodRefused(t, l, l.presentingTLS(impostor))

	var handed atomic.Int32
	conn, err := tls.Dial("tcp", l.addr, &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    l.ca.pool,
		ServerName: linkNodeName,
		NextProtos: []string{"h2"},
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			handed.Add(1)
			return &impostor, nil
		},
	})
	if err != nil {
		t.Fatalf("dial the node link: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = conn.Read(make([]byte, 1))
	if handed.Load() != 1 {
		t.Fatalf("the node link asked for a client certificate %d times, want 1", handed.Load())
	}
	if err == nil {
		t.Fatal("the node link accepted the foreign certificate")
	}
	msg := err.Error()
	if !strings.Contains(msg, "unknown certificate authority") && !strings.Contains(msg, "bad certificate") {
		t.Fatalf("the node link refused with %q, want the refusal of the certificate it received", msg)
	}
}

// An agent or session certificate the cluster CA issued that carries the
// control plane's name is not the control plane's credential.
func TestSpawnServer_CertificateNamedLikeTheControlPlaneRefused(t *testing.T) {
	l := startNodeLink(t)
	assertEveryMethodRefused(t, l, l.callerTLS(l.namedLikeControlPlane))
}

// A second cluster member's credential, from that member's own CA, is
// accepted once the node trusts that CA, whatever name it carries.
func TestSpawnServer_SecondMemberCredentialServed(t *testing.T) {
	second := newLinkCA(t, "second member CA")
	nodeCA := newLinkCA(t, "cluster CA")
	pool := x509.NewCertPool()
	pool.AddCert(nodeCA.cert)
	pool.AddCert(second.cert)
	nodeCert := nodeCA.issue(t, linkNodeName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:         rt,
		BindAddr:        "127.0.0.1:0",
		Logger:          newTestLogger(t),
		ServerTLSConfig: NodeLinkServerTLSConfig(nodeCert, pool),
	})
	if err != nil {
		t.Fatalf("NewGRPCSpawnServer: %v", err)
	}
	accepted := &acceptedCalls{}
	srv.onCallAccepted = accepted.record
	srv.SetIdentity(newTestIdentity())
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	})
	l := &nodeLink{
		addr:         srv.Addr(),
		ca:           nodeCA,
		accepted:     accepted,
		controlPlane: second.controlPlaneCredential(t, "member-2"),
	}
	assertEveryMethodRefused(t, l, l.callerTLS(second.issue(t, linkControlPlaneName, x509.ExtKeyUsageClientAuth)))
}

// A server TLS configuration that chooses its own per-connection settings
// could drop client verification, so the server refuses it.
func TestSpawnServer_GetConfigForClientRefused(t *testing.T) {
	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	base := testNodeLinkTLS(t)
	base.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return &tls.Config{Certificates: base.Certificates, ClientAuth: tls.NoClientCert}, nil
	}
	_, err = NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:         rt,
		BindAddr:        "127.0.0.1:0",
		Logger:          newTestLogger(t),
		ServerTLSConfig: base,
	})
	var tlsErr *SpawnServerTLSRequiredError
	if !errors.As(err, &tlsErr) {
		t.Fatalf("err = %T %v, want *SpawnServerTLSRequiredError", err, err)
	}
}

func TestIsNodeLinkControlPlaneCertificate(t *testing.T) {
	ca := newLinkCA(t, "cluster CA")
	marker := []pkix.Extension{NodeLinkControlPlaneExtension()}
	cases := []struct {
		name string
		leaf *x509.Certificate
		want bool
	}{
		{"nil", nil, false},
		{"credential", ca.controlPlaneCredential(t, "cp").Leaf, true},
		{"no marker", ca.issue(t, "cp", x509.ExtKeyUsageClientAuth).Leaf, false},
		{"marker without clientAuth", ca.issueWith(t, "cp", marker, x509.ExtKeyUsageServerAuth).Leaf, false},
	}
	for _, tc := range cases {
		if got := IsNodeLinkControlPlaneCertificate(tc.leaf); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The served signing path signs a certificate request on an ordinary profile
// without the control plane's node-link marker, also when the request asks
// for it: no node, session or agent certificate becomes the control plane's
// node-link credential through a request.
func TestServedSigning_NeverMarksACertificateForTheControlPlane(t *testing.T) {
	svc := xkmsca.NewCAService(t, "cluster CA")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:         pkix.Name{CommonName: linkControlPlaneName},
		DNSNames:        []string{linkControlPlaneName},
		ExtraExtensions: []pkix.Extension{NodeLinkControlPlaneExtension()},
	}, key)
	if err != nil {
		t.Fatalf("certificate request: %v", err)
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		t.Fatalf("parse certificate request: %v", err)
	}
	asked := false
	for _, ext := range csr.Extensions {
		if ext.Id.Equal(NodeLinkControlPlaneExtension().Id) {
			asked = true
		}
	}
	if !asked {
		t.Fatal("the certificate request does not ask for the marker")
	}
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})

	for _, profile := range []string{"client", xkmsca.FleetNodeProfile} {
		t.Run(profile, func(t *testing.T) {
			resp, err := svc.SignCSR(context.Background(), &xkmssdk.SignCSRRequest{
				CSRPEM:       csrPEM,
				Profile:      profile,
				ValidityDays: 7,
				TenantID:     linkTenant,
			})
			if err != nil {
				t.Fatalf("SignCSR: %v", err)
			}
			block, _ := pem.Decode(resp.CertificatePEM)
			if block == nil {
				t.Fatal("no certificate in the signing response")
			}
			leaf, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				t.Fatalf("parse certificate: %v", err)
			}
			if err := svc.VerifyAsClientCert(leaf); err != nil {
				t.Fatalf("signed certificate does not verify as a client certificate: %v", err)
			}
			for _, ext := range leaf.Extensions {
				if ext.Id.Equal(NodeLinkControlPlaneExtension().Id) {
					t.Fatalf("the %s profile signed the control plane's node-link marker into the certificate", profile)
				}
			}
			if IsNodeLinkControlPlaneCertificate(leaf) {
				t.Fatalf("a certificate signed on the %s profile is the control plane's node-link credential", profile)
			}
		})
	}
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
