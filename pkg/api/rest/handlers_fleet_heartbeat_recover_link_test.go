//go:build rest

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

package rest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// recoverLinkCA is a cluster CA for the recovery node-link test: a real
// go-xkms CA behind the control plane's own fleet node certificate issuer.
type recoverLinkCA struct {
	issuer *service.XKMSFleetNodeCertIssuer
	pool   *x509.CertPool
}

func newRecoverLinkCA(t *testing.T) *recoverLinkCA {
	t.Helper()
	trusted := testca.NewCAService(t, "cluster CA").TrustedCA()
	issuer, err := service.NewXKMSFleetNodeCertIssuer(trusted)
	if err != nil {
		t.Fatalf("fleet node issuer: %v", err)
	}
	bundle, err := issuer.FleetCABundle(context.Background(), "")
	if err != nil {
		t.Fatalf("CA bundle: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(bundle) {
		t.Fatal("CA bundle holds no certificate")
	}
	return &recoverLinkCA{issuer: issuer, pool: pool}
}

// leaf issues the fleet node certificate of tenantID named cn, with a fresh
// key, serving both TLS roles, through the issuer.
func (ca *recoverLinkCA) leaf(t *testing.T, tenantID, cn string) tls.Certificate {
	t.Helper()
	issued, err := ca.issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
		TenantID:          tenantID,
		Hostname:          cn,
		Subject:           service.FleetNodeCertificateSubject{CommonName: cn},
		SPIFFETrustDomain: fleetTestClusterTrustDomain,
	})
	if err != nil {
		t.Fatalf("leaf certificate: %v", err)
	}
	defer issued.PrivateKey.Destroy()
	var pair tls.Certificate
	if err := issued.PrivateKey.WithBytes(func(keyPEM []byte) error {
		var pairErr error
		pair, pairErr = tls.X509KeyPair(issued.CertPEM, keyPEM)
		return pairErr
	}); err != nil {
		t.Fatalf("leaf key pair: %v", err)
	}
	pair.Leaf = issued.ParsedCert
	// The control plane's CA records every fleet node certificate it signs.
	recordTestFleetNodeCert(tenantID, issued.ParsedCert)
	return pair
}

// recoverLinkNode is a fleet runtime that answers Status and counts the
// calls that reach it.
type recoverLinkNode struct {
	proto.UnimplementedFleetRuntimeServer
	calls atomic.Int32
}

func (n *recoverLinkNode) Status(_ context.Context, req *proto.SessionStatusRequest) (*proto.SessionStatusResponse, error) {
	return &proto.SessionStatusResponse{SessionId: req.GetSessionId()}, nil
}

func serveRecoverLinkNode(t *testing.T, cert tls.Certificate, clientCAs *x509.CertPool) (*recoverLinkNode, string) {
	t.Helper()
	node := &recoverLinkNode{}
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
		grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			node.calls.Add(1)
			return h(ctx, req)
		}),
	)
	proto.RegisterFleetRuntimeServer(srv, node)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return node, lis.Addr().String()
}

type recoverLinkToken struct{}

func (recoverLinkToken) Token(context.Context) (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: "node-link-bearer"}, nil
}

// statusThroughRecoveredRecord dials the node at addr as the recovered
// registration describes it and asks it for a session's status.
func statusThroughRecoveredRecord(t *testing.T, got *iam.FleetRegistrarRequest, addr string, ca *recoverLinkCA) error {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	controlPlane := ca.leaf(t, "control-plane", "control-plane.quicbaas.test")
	b, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration: &orchestration.FleetNode{
			ID:       got.NodeID,
			TenantID: got.TenantID,
			Name:     got.NodeID,
			Host:     addr,
			Backend:  "acp",
			Kind:     orchestration.FleetNodeKindDaemon,
			Metadata: got.Metadata,
		},
		Backend:     "acp",
		Logger:      logger.NewAdapter(log),
		TokenSource: recoverLinkToken{},
		ClientTLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{controlPlane},
			RootCAs:      ca.pool,
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.CloseAll() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = b.Status(ctx, "session-1")
	return err
}

// TestHeartbeat_RecoveredRecordReachesTheNodesOwnKey recovers a node through
// its heartbeat and dials it as the recovered record describes: the node's
// own certificate answers, and a certificate for the same name with another
// key is refused before any call reaches it.
func TestHeartbeat_RecoveredRecordReachesTheNodesOwnKey(t *testing.T) {
	const tenantID = "acme"
	const cn = "node-a.fleet.test"
	agentID := iam.FleetNodeAppName(tenantID, cn)
	ca := newRecoverLinkCA(t)
	nodeCert := ca.leaf(t, tenantID, cn)

	srv, _, registrar := newRecoveryTestServer(t, 1)
	rec := makeHeartbeatRequest(t, srv, tenantID, agentID, nodeCert.Leaf)
	// 3433 open question 7
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat: expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	calls := registrar.snapshot()
	if len(calls) != 1 {
		t.Fatalf("expected exactly 1 registrar call, got %d", len(calls))
	}
	got := calls[0]
	if want := qrdbsdk.ComputeSPKIThumbprint(nodeCert.Leaf); got.Metadata[orchestration.FleetNodePrincipalKeyMetadataKey] != want {
		t.Fatalf("recovered key = %q, want the presented certificate's %q",
			got.Metadata[orchestration.FleetNodePrincipalKeyMetadataKey], want)
	}

	t.Run("node's own certificate", func(t *testing.T) {
		node, addr := serveRecoverLinkNode(t, nodeCert, ca.pool)
		if err := statusThroughRecoveredRecord(t, got, addr, ca); err != nil {
			t.Fatalf("Status against the recovered node: %v", err)
		}
		if node.calls.Load() == 0 {
			t.Fatal("no call reached the recovered node")
		}
	})

	t.Run("same name, another key", func(t *testing.T) {
		other := ca.leaf(t, tenantID, cn)
		node, addr := serveRecoverLinkNode(t, other, ca.pool)
		if err := statusThroughRecoveredRecord(t, got, addr, ca); err == nil {
			t.Fatal("Status against a certificate with another key succeeded; want it refused")
		}
		if n := node.calls.Load(); n != 0 {
			t.Fatalf("%d calls reached a node presenting another key", n)
		}
	})
}
