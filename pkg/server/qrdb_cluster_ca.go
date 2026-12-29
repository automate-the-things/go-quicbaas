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
	"crypto/x509"
	"fmt"
	"sync/atomic"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// qrdbClusterCAKeyProvider is this server's xkms CA as go-qrdb's cluster CA
// (Key A). Its method set is qrdbsdk.CAKeyProvider, so it reaches the node
// through qrdbnode.WithClusterCAKeyProvider, the seam go-xkms's own server
// uses for the same purpose: every Key A signature goes through the CA's
// crypto.Signer and no CA key bytes reach the node.
//
// go-qrdb authenticates a client certificate only when its direct issuer is
// the cluster CA or the claimed tenant's registered CA (the issuer-tenant
// binding, pkg/clienttrust). quicbaas issues the admin and user certificates
// from its xkms CA, so without this provider the node refuses every one of
// them ("issuer is not tenant ...'s registered CA").
//
// The node is built before the CA, whose stores live in that node, so the CA
// is bound when it is adopted (adoptCA). Until then Signer and Certificate
// return *qrdbsdk.CAKeyNotInitializedError, and go-qrdb resolves Key A on
// every use, so the node picks the CA up on the first call after the bind.
type qrdbClusterCAKeyProvider struct {
	bound atomic.Pointer[qrdbClusterCABox]
}

// qrdbClusterCABox boxes the bound CA for atomic publication.
type qrdbClusterCABox struct {
	ca xkmssdk.TrustedCA
}

// bind makes ca the cluster CA; a nil ca unbinds it.
func (p *qrdbClusterCAKeyProvider) bind(ca xkmssdk.TrustedCA) {
	if ca == nil {
		p.bound.Store(nil)
		return
	}
	p.bound.Store(&qrdbClusterCABox{ca: ca})
}

// boundCA returns the bound CA, or *qrdbsdk.CAKeyNotInitializedError.
func (p *qrdbClusterCAKeyProvider) boundCA() (xkmssdk.TrustedCA, error) {
	b := p.bound.Load()
	if b == nil || b.ca == nil {
		return nil, &qrdbsdk.CAKeyNotInitializedError{}
	}
	return b.ca, nil
}

// Signer returns the CA's crypto.Signer, after checking it holds the key the
// CA certificate certifies.
func (p *qrdbClusterCAKeyProvider) Signer(ctx context.Context) (crypto.Signer, error) {
	ca, err := p.boundCA()
	if err != nil {
		return nil, err
	}
	signer, err := ca.Signer(ctx)
	if err != nil {
		return nil, fmt.Errorf("qrdb cluster CA: resolve the xkms CA signer: %w", err)
	}
	if signer == nil {
		return nil, &QRDBClusterCAKeyMismatchError{Reason: "the xkms CA returned no signer"}
	}
	cert, err := ca.CACertificate()
	if err != nil {
		return nil, fmt.Errorf("qrdb cluster CA: read the xkms CA certificate: %w", err)
	}
	if cert == nil {
		return nil, &QRDBClusterCAKeyMismatchError{Reason: "the xkms CA returned no certificate"}
	}
	pub, ok := signer.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(cert.PublicKey) {
		return nil, &QRDBClusterCAKeyMismatchError{Subject: cert.Subject.CommonName}
	}
	return signer, nil
}

// Certificate returns the CA's certificate.
func (p *qrdbClusterCAKeyProvider) Certificate(_ context.Context) (*x509.Certificate, error) {
	ca, err := p.boundCA()
	if err != nil {
		return nil, err
	}
	cert, err := ca.CACertificate()
	if err != nil {
		return nil, fmt.Errorf("qrdb cluster CA: read the xkms CA certificate: %w", err)
	}
	if cert == nil {
		return nil, &QRDBClusterCAKeyMismatchError{Reason: "the xkms CA returned no certificate"}
	}
	return cert, nil
}

// QRDBClusterCAKeyMismatchError reports that the xkms CA's signer does not
// hold the key its certificate certifies, or that it returned no signer or
// certificate; the cluster CA then signs nothing.
type QRDBClusterCAKeyMismatchError struct {
	// Subject is the CA certificate's common name, when one was read.
	Subject string
	// Reason says what was missing, when no certificate was compared.
	Reason string
}

// Error implements error.
func (e *QRDBClusterCAKeyMismatchError) Error() string {
	if e.Reason != "" {
		return "qrdb cluster CA: " + e.Reason
	}
	return "qrdb cluster CA: the xkms CA signer does not hold the key of CA certificate " + e.Subject
}

// qrdbClusterCAOptions returns the node option that makes this server's xkms
// CA go-qrdb's cluster CA, and records the provider adoptCA binds. A CA
// already adopted is bound at once.
func (s *Server) qrdbClusterCAOptions() []qrdbnode.NodeOption {
	p := &qrdbClusterCAKeyProvider{}
	p.bind(s.xkmsCA)
	s.qrdbClusterCA.Store(p)
	return []qrdbnode.NodeOption{qrdbnode.WithClusterCAKeyProvider(p)}
}

// bindQRDBClusterCA binds ca to the qrdb cluster CA provider, when the node
// was built with one.
func (s *Server) bindQRDBClusterCA(ca xkmssdk.TrustedCA) {
	if p := s.qrdbClusterCA.Load(); p != nil {
		p.bind(ca)
	}
	if ca == nil {
		return
	}
	cert, err := ca.CACertificate()
	if err != nil || cert == nil {
		// The provider refuses the same read, so nothing is trusted.
		s.logger.Warnf("qrdb client trust: the xkms CA certificate is unreadable, so the node accepts no client certificate it issued: %v", err)
		return
	}
	s.qrdbStaticClientCAs().AddCert(cert)
}

// qrdbStaticClientCAs returns the ClientCAs pool of the qrdb node's unified
// transports. go-qrdb accepts a client certificate whose direct issuer is in
// this static pool (clienttrust.Pool.IsStaticallyTrusted, captured when the
// node wires its listeners) for any tenant the certificate names; any other
// issuer must be the claimed tenant's registered CA. quicbaas issues the
// admin and user certificates from its xkms CA, which is adopted after the
// node is built, so the pool is created empty with the node and the CA is
// added to it when adoptCA binds it (bindQRDBClusterCA); it is never removed.
// The operator's security.tls_ca_file anchors are added when they are loaded
// (loadOperatorClientTrustAnchors).
func (s *Server) qrdbStaticClientCAs() *x509.CertPool {
	s.qrdbClientCAsOnce.Do(func() {
		s.qrdbClientCAs = x509.NewCertPool()
	})
	return s.qrdbClientCAs
}
