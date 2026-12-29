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
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// mintLinkCA returns a CA certificate, its key and a pool holding it.
func mintLinkCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "cluster CA"},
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
		t.Fatalf("parse CA: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return cert, key, pool
}

// mintLinkLeaf issues a loopback leaf named cn from the CA.
func mintLinkLeaf(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, cn string, usages ...x509.ExtKeyUsage) tls.Certificate {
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
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("leaf certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// recordingNode is a fleet node endpoint that records every call that
// reaches it and the metadata the call carried.
type recordingNode struct {
	proto.UnimplementedFleetRuntimeServer

	mu    sync.Mutex
	calls []string
	auth  []string
	envs  []map[string]string
}

func (n *recordingNode) record(ctx context.Context, method string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, method)
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		n.auth = append(n.auth, md.Get("authorization")...)
	}
}

func (n *recordingNode) Spawn(_ context.Context, req *proto.SpawnSessionRequest) (*proto.SpawnSessionResponse, error) {
	n.mu.Lock()
	n.envs = append(n.envs, req.GetEnv())
	n.mu.Unlock()
	return &proto.SpawnSessionResponse{}, nil
}

func (n *recordingNode) snapshot() (calls, auth []string, envs []map[string]string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.calls...), append([]string(nil), n.auth...), append([]map[string]string(nil), n.envs...)
}

// serveRecordingNode serves a recording node over mutual TLS on loopback,
// presenting cert and accepting clients from clientCAs.
func serveRecordingNode(t *testing.T, cert tls.Certificate, clientCAs *x509.CertPool) (*recordingNode, string) {
	t.Helper()
	node := &recordingNode{}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(&tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{cert},
			ClientCAs:    clientCAs,
			ClientAuth:   tls.RequireAndVerifyClientCert,
		})),
		grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			node.record(ctx, info.FullMethod)
			return h(ctx, req)
		}),
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			node.record(ss.Context(), info.FullMethod)
			return h(srv, ss)
		}),
	)
	proto.RegisterFleetRuntimeServer(srv, node)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return node, lis.Addr().String()
}

// constructionOnlyDialer is the in-process dialer of a test that builds a
// backend and makes no call through it.
func constructionOnlyDialer(context.Context, string) (*grpc.ClientConn, error) {
	return nil, net.ErrClosed
}

func TestRemoteBackend_NoTLSConfigRefused(t *testing.T) {
	_, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: &fleetregistry.FleetNode{
			ID:       "node-a",
			TenantID: "tenant-a",
			Name:     "node-a",
			Host:     "127.0.0.1:9443",
			Backend:  "acp",
			Kind:     fleetregistry.FleetNodeKindDaemon,
		},
		Backend:     "acp",
		Logger:      &peerTestLogger{},
		TokenSource: &stubTokenSource{token: &oauth2.Token{AccessToken: "node-link-bearer"}},
	})
	var required *RemoteBackendTLSRequiredError
	if !errors.As(err, &required) {
		t.Fatalf("a remote backend with neither TLS nor an in-process dialer: error = %v, want *RemoteBackendTLSRequiredError", err)
	}
}

func TestRemoteBackend_WrongNodeIdentityGetsNoToken(t *testing.T) {
	ca, caKey, pool := mintLinkCA(t)
	controlPlane := mintLinkLeaf(t, ca, caKey, "control-plane.quicbaas.test", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	// Another enrolled node of the same cluster answers at the registered
	// node's address.
	otherNode := mintLinkLeaf(t, ca, caKey, "node-b", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	node, addr := serveRecordingNode(t, otherNode, pool)

	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: &fleetregistry.FleetNode{
			ID:       "node-a",
			TenantID: "tenant-a",
			Name:     "node-a",
			Host:     addr,
			Backend:  "acp",
			Kind:     fleetregistry.FleetNodeKindDaemon,
			Metadata: map[string]string{fleetregistry.FleetNodePrincipalMetadataKey: "node-a"},
		},
		Backend:     "acp",
		Logger:      &peerTestLogger{},
		TokenSource: &stubTokenSource{token: &oauth2.Token{AccessToken: "node-link-bearer"}},
		ClientTLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{controlPlane},
			RootCAs:      pool,
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.CloseAll() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, spawnErr := b.Spawn(ctx, &SpawnRequest{
		ProjectID: "project-1",
		Env:       map[string]string{"SESSION_SECRET": "spawn-environment"},
	})
	if spawnErr == nil {
		t.Error("Spawn against a node presenting another identity succeeded; want it refused")
	} else if !strings.Contains(spawnErr.Error(), "its registration names") {
		t.Errorf("Spawn error = %v, want the node identity refusal", spawnErr)
	}
	calls, auth, envs := node.snapshot()
	if len(calls) != 0 {
		t.Errorf("calls reached the node = %v, want none", calls)
	}
	if len(auth) != 0 {
		t.Errorf("bearer tokens sent to the node = %d, want none", len(auth))
	}
	if len(envs) != 0 {
		t.Errorf("spawn environments sent to the node = %d, want none", len(envs))
	}
}

// spawnAgainstKeyedNode dials a node that presents served under a
// registration naming "node-a" with recordedKey, and reports what reached it.
func spawnAgainstKeyedNode(t *testing.T, served tls.Certificate, ca *x509.Certificate, caKey *ecdsa.PrivateKey, pool *x509.CertPool, recordedKey string) (*recordingNode, error) {
	t.Helper()
	controlPlane := mintLinkLeaf(t, ca, caKey, "control-plane.quicbaas.test", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	node, addr := serveRecordingNode(t, served, pool)
	meta := map[string]string{fleetregistry.FleetNodePrincipalMetadataKey: "node-a"}
	if recordedKey != "" {
		meta[fleetregistry.FleetNodePrincipalKeyMetadataKey] = recordedKey
	}
	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: &fleetregistry.FleetNode{
			ID:       "node-a",
			TenantID: "tenant-a",
			Name:     "node-a",
			Host:     addr,
			Backend:  "acp",
			Kind:     fleetregistry.FleetNodeKindDaemon,
			Metadata: meta,
		},
		Backend:     "acp",
		Logger:      &peerTestLogger{},
		TokenSource: &stubTokenSource{token: &oauth2.Token{AccessToken: "node-link-bearer"}},
		ClientTLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{controlPlane},
			RootCAs:      pool,
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.CloseAll() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, spawnErr := b.Spawn(ctx, &SpawnRequest{
		ProjectID: "project-1",
		Env:       map[string]string{"SESSION_SECRET": "spawn-environment"},
	})
	return node, spawnErr
}

func assertNodeGotNothing(t *testing.T, node *recordingNode) {
	t.Helper()
	calls, auth, envs := node.snapshot()
	if len(calls) != 0 {
		t.Errorf("calls reached the node = %v, want none", calls)
	}
	if len(auth) != 0 {
		t.Errorf("bearer tokens sent to the node = %d, want none", len(auth))
	}
	if len(envs) != 0 {
		t.Errorf("spawn environments sent to the node = %d, want none", len(envs))
	}
}

// A certificate that names the registered identity but carries another key
// than the one recorded at enrolment is refused before any call.
func TestRemoteBackend_SameNameDifferentKeyGetsNothing(t *testing.T) {
	ca, caKey, pool := mintLinkCA(t)
	enrolled := mintLinkLeaf(t, ca, caKey, "node-a", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	impostor := mintLinkLeaf(t, ca, caKey, "node-a", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	node, spawnErr := spawnAgainstKeyedNode(t, impostor, ca, caKey, pool, qrdbsdk.ComputeSPKIThumbprint(enrolled.Leaf))
	if spawnErr == nil {
		t.Fatal("Spawn against a certificate with another key succeeded; want it refused")
	}
	assertNodeGotNothing(t, node)
	keyErr := verifyKeyedLeaf(t, impostor.Leaf, pool, qrdbsdk.ComputeSPKIThumbprint(enrolled.Leaf))
	if keyErr.Got != qrdbsdk.ComputeSPKIThumbprint(impostor.Leaf) {
		t.Errorf("reported key = %q, want the presented certificate's", keyErr.Got)
	}
}

// TestRemoteBackend_UntrustedIssuerGetsNothing is the client side of the
// node link's chain check: a node presenting a certificate from an issuer the
// control plane does not trust is refused in the handshake, even when its
// name and key are the ones the registration records, and receives no call,
// token or spawn environment.
func TestRemoteBackend_UntrustedIssuerGetsNothing(t *testing.T) {
	ca, caKey, pool := mintLinkCA(t)
	foreignCA, foreignKey, _ := mintLinkCA(t)
	foreign := mintLinkLeaf(t, foreignCA, foreignKey, "node-a", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	node, spawnErr := spawnAgainstKeyedNode(t, foreign, ca, caKey, pool, qrdbsdk.ComputeSPKIThumbprint(foreign.Leaf))
	if spawnErr == nil {
		t.Fatal("Spawn against a node certificate from an untrusted issuer succeeded; want it refused")
	}
	assertNodeGotNothing(t, node)
	if !strings.Contains(spawnErr.Error(), "unknown authority") {
		t.Errorf("Spawn error = %v, want the handshake's unknown-authority refusal", spawnErr)
	}
	_, err := verifyNodeLinkChain(&tls.Config{RootCAs: pool}, pool, []*x509.Certificate{foreign.Leaf})
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) {
		t.Fatalf("verifyNodeLinkChain err = %v, want x509.UnknownAuthorityError", err)
	}
}

// TestRemoteBackend_NodeWithoutServerAuthGetsNothing is the usage twin: a
// node certificate the cluster CA issued for client authentication only is
// not a server certificate, and the control plane refuses to dial it.
func TestRemoteBackend_NodeWithoutServerAuthGetsNothing(t *testing.T) {
	ca, caKey, pool := mintLinkCA(t)
	clientOnly := mintLinkLeaf(t, ca, caKey, "node-a", x509.ExtKeyUsageClientAuth)
	node, spawnErr := spawnAgainstKeyedNode(t, clientOnly, ca, caKey, pool, qrdbsdk.ComputeSPKIThumbprint(clientOnly.Leaf))
	if spawnErr == nil {
		t.Fatal("Spawn against a node certificate without server-auth usage succeeded; want it refused")
	}
	assertNodeGotNothing(t, node)
	if !strings.Contains(spawnErr.Error(), "key usage") {
		t.Errorf("Spawn error = %v, want the handshake's key-usage refusal", spawnErr)
	}
	_, err := verifyNodeLinkChain(&tls.Config{RootCAs: pool}, pool, []*x509.Certificate{clientOnly.Leaf})
	var invalid x509.CertificateInvalidError
	if !errors.As(err, &invalid) || invalid.Reason != x509.IncompatibleUsage {
		t.Fatalf("verifyNodeLinkChain err = %v, want x509.CertificateInvalidError{IncompatibleUsage}", err)
	}
}

// A registration that names a principal but records no key is refused: the
// dial does not fall back to the name alone.
func TestRemoteBackend_RegistrationWithoutKeyGetsNothing(t *testing.T) {
	ca, caKey, pool := mintLinkCA(t)
	nodeA := mintLinkLeaf(t, ca, caKey, "node-a", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	node, spawnErr := spawnAgainstKeyedNode(t, nodeA, ca, caKey, pool, "")
	if spawnErr == nil {
		t.Fatal("Spawn under a registration with no key succeeded; want it refused")
	}
	assertNodeGotNothing(t, node)
	keyErr := verifyKeyedLeaf(t, nodeA.Leaf, pool, "")
	if keyErr.Want != "" {
		t.Errorf("reported recorded key = %q, want none", keyErr.Want)
	}
}

// verifyKeyedLeaf runs the dial's connection check on leaf under a
// registration naming "node-a" with recordedKey and returns the key error it
// must report. (A real dial reports it through gRPC as text.)
func verifyKeyedLeaf(t *testing.T, leaf *x509.Certificate, pool *x509.CertPool, recordedKey string) *RemoteBackendNodeKeyError {
	t.Helper()
	meta := map[string]string{fleetregistry.FleetNodePrincipalMetadataKey: "node-a"}
	if recordedKey != "" {
		meta[fleetregistry.FleetNodePrincipalKeyMetadataKey] = recordedKey
	}
	base := &tls.Config{GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &tls.Certificate{}, nil }, RootCAs: pool}
	cfg, err := nodeLinkClientTLS(&fleetregistry.FleetNode{Host: "127.0.0.1:9443", Metadata: meta}, base, nil)
	if err != nil {
		t.Fatalf("nodeLinkClientTLS: %v", err)
	}
	err = cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}})
	var keyErr *RemoteBackendNodeKeyError
	if !errors.As(err, &keyErr) {
		t.Fatalf("connection check = %v, want *RemoteBackendNodeKeyError", err)
	}
	return keyErr
}

func TestRemoteBackend_TLSConfigWithoutControlPlaneCertificateRefused(t *testing.T) {
	_, _, pool := mintLinkCA(t)
	_, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: &fleetregistry.FleetNode{
			ID:       "node-a",
			TenantID: "tenant-a",
			Name:     "node-a",
			Host:     "127.0.0.1:9443",
			Backend:  "acp",
			Kind:     fleetregistry.FleetNodeKindDaemon,
		},
		Backend:         "acp",
		Logger:          &peerTestLogger{},
		TokenSource:     &stubTokenSource{token: &oauth2.Token{AccessToken: "node-link-bearer"}},
		ClientTLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool},
	})
	var required *RemoteBackendTLSRequiredError
	if !errors.As(err, &required) {
		t.Fatalf("error = %v, want *RemoteBackendTLSRequiredError", err)
	}
}

func TestRemoteBackend_RegisteredNodeIdentityReceivesTheCall(t *testing.T) {
	ca, caKey, pool := mintLinkCA(t)
	controlPlane := mintLinkLeaf(t, ca, caKey, "control-plane.quicbaas.test", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	nodeA := mintLinkLeaf(t, ca, caKey, "node-a", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	node, addr := serveRecordingNode(t, nodeA, pool)

	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: &fleetregistry.FleetNode{
			ID:       "node-a",
			TenantID: "tenant-a",
			Name:     "node-a",
			Host:     addr,
			Backend:  "acp",
			Kind:     fleetregistry.FleetNodeKindDaemon,
			Metadata: map[string]string{
				fleetregistry.FleetNodePrincipalMetadataKey:    "node-a",
				fleetregistry.FleetNodePrincipalKeyMetadataKey: qrdbsdk.ComputeSPKIThumbprint(nodeA.Leaf),
			},
		},
		Backend:     "acp",
		Logger:      &peerTestLogger{},
		TokenSource: &stubTokenSource{token: &oauth2.Token{AccessToken: "node-link-bearer"}},
		ClientTLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{controlPlane},
			RootCAs:      pool,
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.CloseAll() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The recording node answers an empty spawn; what matters here is that
	// the call reached the registered node with its bearer token.
	_, _ = b.Spawn(ctx, &SpawnRequest{ProjectID: "project-1"})
	calls, auth, _ := node.snapshot()
	if len(calls) == 0 {
		t.Fatal("no call reached the node its registration names")
	}
	if len(auth) == 0 || auth[0] != "Bearer node-link-bearer" {
		t.Errorf("authorization sent = %v, want the bearer token", auth)
	}
}

// A backend built while only CA A was trusted reaches its registered node
// when that node presents a certificate of CA B, which joined the trust after
// the build: ClientRootCAs is read at the handshake. With the roots captured
// at construction alone, the same node is refused.
func TestRemoteBackend_CAAddedAfterBuildVerifiesAtHandshake(t *testing.T) {
	caA, caAKey, poolA := mintLinkCA(t)
	caB, caBKey, _ := mintLinkCA(t)
	controlPlane := mintLinkLeaf(t, caA, caAKey, "control-plane.quicbaas.test", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	nodeB := mintLinkLeaf(t, caB, caBKey, "node-a", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)

	for _, tc := range []struct {
		name    string
		current func() *x509.CertPool
		reaches bool
	}{
		{name: "roots read at the handshake", reaches: true, current: func() *x509.CertPool {
			both := x509.NewCertPool()
			both.AddCert(caA)
			both.AddCert(caB)
			return both
		}},
		{name: "roots captured at construction", reaches: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, addr := serveRecordingNode(t, nodeB, poolA)
			b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
				Registration: &fleetregistry.FleetNode{
					ID: "node-a", TenantID: "tenant-a", Name: "node-a", Host: addr, Backend: "acp", Kind: fleetregistry.FleetNodeKindDaemon,
					Metadata: map[string]string{
						fleetregistry.FleetNodePrincipalMetadataKey:    "node-a",
						fleetregistry.FleetNodePrincipalKeyMetadataKey: qrdbsdk.ComputeSPKIThumbprint(nodeB.Leaf),
					},
				},
				Backend:     "acp",
				Logger:      &peerTestLogger{},
				TokenSource: &stubTokenSource{token: &oauth2.Token{AccessToken: "node-link-bearer"}},
				ClientTLSConfig: &tls.Config{
					MinVersion:   tls.VersionTLS13,
					Certificates: []tls.Certificate{controlPlane},
					RootCAs:      poolA,
				},
				ClientRootCAs: tc.current,
			})
			if err != nil {
				t.Fatalf("NewRemoteACPBackend: %v", err)
			}
			t.Cleanup(func() { _ = b.CloseAll() })

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = b.Spawn(ctx, &SpawnRequest{ProjectID: "project-1"})
			calls, _, _ := node.snapshot()
			if got := len(calls) > 0; got != tc.reaches {
				t.Fatalf("a call reached the node = %v, want %v", got, tc.reaches)
			}
		})
	}
}
