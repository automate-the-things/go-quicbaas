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
	"math/big"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"golang.org/x/oauth2"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// mintNameOnlyLeaf mints a node certificate that names cn as its subject and
// only DNS name, with no address, as the platform issuer does.
func mintNameOnlyLeaf(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, cn string) tls.Certificate {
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
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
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

// A node registered by its IP address is verified by the identity its
// registration records; its certificate need not name the address.
func TestRemoteBackend_NodeRegisteredByAddressVerifiesByIdentity(t *testing.T) {
	ca, caKey, pool := mintLinkCA(t)
	controlPlane := mintLinkLeaf(t, ca, caKey, "control-plane.quicbaas.test", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	served := mintNameOnlyLeaf(t, ca, caKey, "agent-node-b")
	node, addr := serveRecordingNode(t, served, pool)

	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: &fleetregistry.FleetNode{
			ID:       "agent-node-b",
			TenantID: "tenant-a",
			Name:     "agent-node-b",
			Host:     addr,
			Backend:  "acp",
			Kind:     fleetregistry.FleetNodeKindDaemon,
			Metadata: map[string]string{
				fleetregistry.FleetNodePrincipalMetadataKey:    "agent-node-b",
				fleetregistry.FleetNodePrincipalKeyMetadataKey: qrdbsdk.ComputeSPKIThumbprint(served.Leaf),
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
	_, _ = b.Spawn(ctx, &SpawnRequest{ProjectID: "project-1"})
	calls, auth, _ := node.snapshot()
	if len(calls) == 0 {
		t.Fatal("no call reached the node registered by its address")
	}
	if len(auth) == 0 || auth[0] != "Bearer node-link-bearer" {
		t.Errorf("authorization sent = %v, want the bearer token", auth)
	}
}

// The dial verifies the registered identity as the server name, so it is the
// name the TLS configuration carries.
func TestNodeLinkClientTLS_ServerNameIsTheRegisteredIdentity(t *testing.T) {
	_, _, pool := mintLinkCA(t)
	base := &tls.Config{GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &tls.Certificate{}, nil }, RootCAs: pool}
	reg := &fleetregistry.FleetNode{Host: "192.0.2.10:7443", Metadata: map[string]string{fleetregistry.FleetNodePrincipalMetadataKey: "agent-node-c"}}
	cfg, err := nodeLinkClientTLS(reg, base, nil)
	if err != nil {
		t.Fatalf("nodeLinkClientTLS: %v", err)
	}
	if cfg.ServerName != "agent-node-c" {
		t.Errorf("ServerName = %q, want the registered identity", cfg.ServerName)
	}
}
