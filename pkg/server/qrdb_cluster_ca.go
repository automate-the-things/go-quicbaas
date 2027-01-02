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

	"github.com/jeremyhahn/go-qrdb/pkg/clienttrust"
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
// was built with one, and makes it the cluster CA of the node's client trust
// (trustQRDBClusterCA).
func (s *Server) bindQRDBClusterCA(ca xkmssdk.TrustedCA) {
	p := s.qrdbClusterCA.Load()
	if p == nil {
		return
	}
	p.bind(ca)
	s.trustQRDBClusterCA()
}

// CACertificate returns the CA's certificate, so the provider is also the
// clienttrust.ClusterCA of the node's client trust.
func (p *qrdbClusterCAKeyProvider) CACertificate(ctx context.Context) (*x509.Certificate, error) {
	return p.Certificate(ctx)
}

// qrdbClusterCATrust is the part of the node's client trust pool
// (*clienttrust.Pool, behind qrdbnode.Node.IssuerVerifier) that sets its
// cluster CA. SetClusterCA is safe while the pool serves: it publishes the
// resolver atomically and rebuilds the pool's trust snapshot.
type qrdbClusterCATrust interface {
	SetClusterCA(clienttrust.ClusterCA)
}

// trustQRDBClusterCA makes the bound xkms CA the cluster CA of the node's
// client trust, the one exemption go-qrdb's issuer-tenant binding makes for
// any tenant. go-qrdb wires the provider given by WithClusterCAKeyProvider
// into that trust only on a seal-enabled boot; on any other boot the trust
// has no cluster CA and refuses every certificate quicbaas issues. Nothing is
// set while the provider is unbound (a resolver that fails withdraws the
// tenants' registered CAs as well), nor when go-qrdb wired the provider
// itself. It is called on every bind, so a rotated CA replaces the former
// one, and when a node is built, so a node built after adoptCA has it too.
func (s *Server) trustQRDBClusterCA() {
	p := s.qrdbClusterCA.Load()
	if p == nil {
		return
	}
	if _, err := p.boundCA(); err != nil {
		return
	}
	node := s.getQRDBNode()
	if node == nil {
		return
	}
	if svcs := node.Services(); svcs != nil && svcs.ClusterCAProv != nil {
		return
	}
	v, err := node.IssuerVerifier()
	if err != nil {
		s.logger.Warnf("qrdb client trust: the node's client trust is not wired, so it has no cluster CA: %v", err)
		return
	}
	trust, ok := v.(qrdbClusterCATrust)
	if !ok {
		s.logger.Warnf("qrdb client trust: the node's client trust (%T) cannot take a cluster CA", v)
		return
	}
	trust.SetClusterCA(p)
}
