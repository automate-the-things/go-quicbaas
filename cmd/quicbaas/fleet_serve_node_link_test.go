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

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
)

func TestBuildNodeLinkServerTLS_MissingFilesAreErrors(t *testing.T) {
	dir := t.TempDir()
	_, err := buildNodeLinkServerTLS(&fleet.Config{
		ServerAddr:   "https://control.example.test:8443",
		NodeCertFile: filepath.Join(dir, "node.crt"),
		NodeKeyFile:  filepath.Join(dir, "node.key"),
		ServerCAFile: filepath.Join(dir, "ca.pem"),
		MemberCAFile: filepath.Join(dir, "member-ca.pem"),
	})
	if err == nil {
		t.Fatal("buildNodeLinkServerTLS with no certificate files returned no error")
	}
}

// nodeLinkTestCA is a self-signed CA that signs leaf certificates for the
// node-link tests.
type nodeLinkTestCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

var nodeLinkTestSerial int64 = 100

func nextNodeLinkTestSerial() *big.Int {
	nodeLinkTestSerial++
	return big.NewInt(nodeLinkTestSerial)
}

func newNodeLinkTestCA(t *testing.T, name string) *nodeLinkTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          nextNodeLinkTestSerial(),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	return &nodeLinkTestCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue signs a leaf for name with the given usages and returns it as a
// tls.Certificate together with its PEM certificate and key.
func (ca *nodeLinkTestCA) issue(t *testing.T, name string, usages ...x509.ExtKeyUsage) (tls.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: nextNodeLinkTestSerial(),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  usages,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("leaf key pair: %v", err)
	}
	return pair, certPEM, keyPEM
}

// nodeLinkTestFiles writes a node certificate signed by serverCA, the
// server-ca bundle holding serverCA and, when memberPEM is not nil, the
// member-ca bundle holding memberPEM. It returns the config naming them.
func nodeLinkTestFiles(t *testing.T, serverCA *nodeLinkTestCA, memberPEM []byte) *fleet.Config {
	t.Helper()
	dir := t.TempDir()
	_, certPEM, keyPEM := serverCA.issue(t, "node.example.test", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	cfg := &fleet.Config{
		NodeCertFile: filepath.Join(dir, "node.crt"),
		NodeKeyFile:  filepath.Join(dir, "node.key"),
		ServerCAFile: filepath.Join(dir, "server-ca.crt"),
	}
	writes := map[string][]byte{cfg.NodeCertFile: certPEM, cfg.NodeKeyFile: keyPEM, cfg.ServerCAFile: serverCA.pem}
	if memberPEM != nil {
		cfg.MemberCAFile = filepath.Join(dir, "member-ca.crt")
		writes[cfg.MemberCAFile] = memberPEM
	}
	for path, data := range writes {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return cfg
}

// nodeLinkHandshake runs a TLS handshake against serverTLS with the caller's
// certificate and returns the server side's error.
func nodeLinkHandshake(t *testing.T, serverTLS *tls.Config, serverCA *nodeLinkTestCA, caller tls.Certificate) error {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	defer func() { _ = serverConn.Close() }()
	defer func() { _ = clientConn.Close() }()
	roots := x509.NewCertPool()
	roots.AddCert(serverCA.cert)
	clientErr := make(chan error, 1)
	go func() {
		client := tls.Client(clientConn, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			RootCAs:      roots,
			ServerName:   "node.example.test",
			Certificates: []tls.Certificate{caller},
		})
		err := client.Handshake()
		if err == nil {
			// TLS 1.3 reports a refused client certificate on the first read.
			_, err = client.Read(make([]byte, 1))
		}
		clientErr <- err
		_ = clientConn.Close()
	}()
	server := tls.Server(serverConn, serverTLS)
	err := server.Handshake()
	_ = serverConn.Close()
	<-clientErr
	return err
}

// A runtime caller whose certificate chains only to the --server-ca roots is
// refused; one that chains to the --member-ca bundle is accepted.
func TestBuildNodeLinkServerTLS_VerifiesCallersAgainstMemberCAOnly(t *testing.T) {
	serverCA := newNodeLinkTestCA(t, "server-ca")
	memberCA := newNodeLinkTestCA(t, "member-ca")
	cfg := nodeLinkTestFiles(t, serverCA, memberCA.pem)

	linkTLS, err := buildNodeLinkServerTLS(cfg)
	if err != nil {
		t.Fatalf("buildNodeLinkServerTLS: %v", err)
	}

	foreign, _, _ := serverCA.issue(t, "caller.example.test", x509.ExtKeyUsageClientAuth)
	if err := nodeLinkHandshake(t, linkTLS, serverCA, foreign); err == nil {
		t.Fatal("a caller chaining only to the --server-ca roots completed the node-link handshake")
	}

	member, _, _ := memberCA.issue(t, "member.example.test", x509.ExtKeyUsageClientAuth)
	if err := nodeLinkHandshake(t, linkTLS, serverCA, member); err != nil {
		t.Fatalf("a caller chaining to the --member-ca bundle was refused: %v", err)
	}
}

// Without a member-CA bundle the node link does not start, and the error
// names --member-ca.
func TestBuildNodeLinkServerTLS_RequiresMemberCA(t *testing.T) {
	serverCA := newNodeLinkTestCA(t, "server-ca")

	cases := map[string]func(cfg *fleet.Config){
		"unset":   func(cfg *fleet.Config) {},
		"missing": func(cfg *fleet.Config) { cfg.MemberCAFile = filepath.Join(t.TempDir(), "absent.crt") },
		"empty": func(cfg *fleet.Config) {
			cfg.MemberCAFile = filepath.Join(t.TempDir(), "empty.crt")
			if err := os.WriteFile(cfg.MemberCAFile, nil, 0o600); err != nil {
				t.Fatalf("write empty bundle: %v", err)
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := nodeLinkTestFiles(t, serverCA, nil)
			mutate(cfg)
			linkTLS, err := buildNodeLinkServerTLS(cfg)
			if err == nil {
				t.Fatalf("buildNodeLinkServerTLS without a member-CA bundle returned %v and no error", linkTLS)
			}
			if !strings.Contains(err.Error(), "--member-ca") {
				t.Fatalf("error %q does not name --member-ca", err)
			}
		})
	}
}
