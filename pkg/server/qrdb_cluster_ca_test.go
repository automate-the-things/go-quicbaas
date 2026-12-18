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

package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// clusterCAFake is the TrustedCA surface the cluster CA provider reads.
type clusterCAFake struct {
	xkmssdk.TrustedCA
	signer    crypto.Signer
	cert      *x509.Certificate
	signerErr error
	certErr   error
}

func (f *clusterCAFake) Signer(context.Context) (crypto.Signer, error) {
	return f.signer, f.signerErr
}

func (f *clusterCAFake) CACertificate() (*x509.Certificate, error) {
	return f.cert, f.certErr
}

// newClusterCAFake returns a fake CA whose signer holds its certificate's key.
func newClusterCAFake(t *testing.T) *clusterCAFake {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "quicbaas-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return &clusterCAFake{signer: key, cert: cert}
}

func TestQRDBClusterCAKeyProvider_UnboundIsNotInitialized(t *testing.T) {
	p := &qrdbClusterCAKeyProvider{}
	var notInit *qrdbsdk.CAKeyNotInitializedError
	if _, err := p.Signer(context.Background()); !errors.As(err, &notInit) {
		t.Fatalf("Signer on an unbound provider: got %v, want CAKeyNotInitializedError", err)
	}
	if _, err := p.Certificate(context.Background()); !errors.As(err, &notInit) {
		t.Fatalf("Certificate on an unbound provider: got %v, want CAKeyNotInitializedError", err)
	}
}

func TestQRDBClusterCAKeyProvider_BoundServesTheCA(t *testing.T) {
	ca := newClusterCAFake(t)
	p := &qrdbClusterCAKeyProvider{}
	p.bind(ca)

	cert, err := p.Certificate(context.Background())
	if err != nil {
		t.Fatalf("Certificate: %v", err)
	}
	if !cert.Equal(ca.cert) {
		t.Fatal("Certificate is not the xkms CA's certificate")
	}
	signer, err := p.Signer(context.Background())
	if err != nil {
		t.Fatalf("Signer: %v", err)
	}
	if signer != ca.signer {
		t.Fatal("Signer is not the xkms CA's signer")
	}

	p.bind(nil)
	var notInit *qrdbsdk.CAKeyNotInitializedError
	if _, err := p.Certificate(context.Background()); !errors.As(err, &notInit) {
		t.Fatalf("Certificate after unbind: got %v, want CAKeyNotInitializedError", err)
	}
}

func TestQRDBClusterCAKeyProvider_RefusesAMismatchedSigner(t *testing.T) {
	ca := newClusterCAFake(t)
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	ca.signer = other
	p := &qrdbClusterCAKeyProvider{}
	p.bind(ca)

	var mismatch *QRDBClusterCAKeyMismatchError
	if _, err := p.Signer(context.Background()); !errors.As(err, &mismatch) {
		t.Fatalf("Signer with a foreign key: got %v, want QRDBClusterCAKeyMismatchError", err)
	}
}

func TestQRDBClusterCAKeyProvider_RefusesMissingOrFailingCA(t *testing.T) {
	cause := errors.New("ca offline")
	cases := map[string]func(*clusterCAFake){
		"signer error": func(f *clusterCAFake) { f.signerErr = cause },
		"cert error":   func(f *clusterCAFake) { f.certErr = cause },
		"nil signer":   func(f *clusterCAFake) { f.signer = nil },
		"nil cert":     func(f *clusterCAFake) { f.cert = nil },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			ca := newClusterCAFake(t)
			mutate(ca)
			p := &qrdbClusterCAKeyProvider{}
			p.bind(ca)
			signer, err := p.Signer(context.Background())
			if err == nil || signer != nil {
				t.Fatalf("Signer: got (%v, %v), want a refusal", signer, err)
			}
			if ca.signerErr != nil || ca.certErr != nil {
				if !errors.Is(err, cause) {
					t.Fatalf("Signer error %v does not wrap its cause", err)
				}
			}
		})
	}
}

func TestServer_AdoptCABindsTheQRDBClusterCA(t *testing.T) {
	s := &Server{}
	opts := s.qrdbClusterCAOptions()
	if len(opts) != 1 {
		t.Fatalf("qrdbClusterCAOptions returned %d options, want 1", len(opts))
	}
	p := s.qrdbClusterCA.Load()
	if p == nil {
		t.Fatal("qrdbClusterCAOptions recorded no provider")
	}
	if _, err := p.Certificate(context.Background()); err == nil {
		t.Fatal("provider is bound before any CA was adopted")
	}

	ca := newClusterCAFake(t)
	s.bindQRDBClusterCA(ca)
	cert, err := p.Certificate(context.Background())
	if err != nil {
		t.Fatalf("Certificate after bind: %v", err)
	}
	if !cert.Equal(ca.cert) {
		t.Fatal("bound provider does not serve the adopted CA")
	}
}

// issueClusterCAFakeLeaf returns a client leaf the fake CA signed.
func issueClusterCAFakeLeaf(t *testing.T, ca *clusterCAFake) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "admin", OrganizationalUnit: []string{"system"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, key.Public(), ca.signer)
	if err != nil {
		t.Fatalf("create leaf: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	return leaf
}

// TestServer_AdoptCATrustsTheXKMSCAOnTheQRDBTransports proves the qrdb
// node's unified transports carry a static ClientCAs pool that trusts no
// certificate the xkms CA issued until adoptCA binds that CA, and trusts
// them afterwards through the same pool (go-qrdb captures it once).
func TestServer_AdoptCATrustsTheXKMSCAOnTheQRDBTransports(t *testing.T) {
	s := &Server{logger: buildTestLogger(t)}
	pool := s.unifiedServerTLSConfig().ClientCAs
	if pool == nil {
		t.Fatal("the unified transports have no static ClientCAs pool")
	}
	ca := newClusterCAFake(t)
	leaf := issueClusterCAFakeLeaf(t, ca)
	opts := x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("a leaf of a CA not yet adopted verifies against the static pool")
	}

	s.bindQRDBClusterCA(ca)
	if _, err := leaf.Verify(opts); err != nil {
		t.Fatalf("a leaf of the adopted CA does not verify against the static pool: %v", err)
	}
	if s.unifiedServerTLSConfig().ClientCAs != pool {
		t.Fatal("a rebuilt unified TLS config does not share the static pool")
	}
}

// TestServer_AdoptCAWithUnreadableCertificateTrustsNothing proves a CA whose
// certificate cannot be read adds nothing to the static pool.
func TestServer_AdoptCAWithUnreadableCertificateTrustsNothing(t *testing.T) {
	s := &Server{logger: buildTestLogger(t)}
	ca := newClusterCAFake(t)
	leaf := issueClusterCAFakeLeaf(t, ca)
	unreadable := &clusterCAFake{signer: ca.signer, certErr: errors.New("store unreachable")}

	s.bindQRDBClusterCA(unreadable)
	opts := x509.VerifyOptions{Roots: s.qrdbStaticClientCAs(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("a CA with an unreadable certificate was trusted")
	}
}
