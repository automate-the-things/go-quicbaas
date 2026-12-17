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
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// nodeLinkCredentialValidityDays is the lifetime of the control plane's
// node-link client credential. It is renewed once two thirds of it has
// passed, so a credential in use never comes near expiry.
const nodeLinkCredentialValidityDays = 30

// nodeLinkCredentialIssueTimeout bounds one issuance from the platform CA.
const nodeLinkCredentialIssueTimeout = 10 * time.Second

// NodeLinkCredentialError reports that the control plane's node-link client
// credential could not be issued.
type NodeLinkCredentialError struct {
	// Op names the step that failed.
	Op string
	// Cause is the underlying error.
	Cause error
}

func (e *NodeLinkCredentialError) Error() string {
	return "node link credential: " + e.Op + ": " + e.Cause.Error()
}

func (e *NodeLinkCredentialError) Unwrap() error { return e.Cause }

// nodeLinkCredentialCache holds the credential this server last issued
// itself. It is a field of Server; its zero value is ready to use.
type nodeLinkCredentialCache struct {
	mu   sync.Mutex
	cert *tls.Certificate
	// renewAt is when the credential is replaced by a new one.
	renewAt time.Time
	// issuer is the DER of the CA certificate that issued cert. A platform
	// CA with another certificate replaces the credential at once.
	issuer []byte
}

// adoptCA sets *slot to ca under c's lock and drops the cached credential,
// so an issuance in progress either finishes, and is dropped, before the
// change, or starts after it with ca.
func (c *nodeLinkCredentialCache) adoptCA(slot *xkmssdk.TrustedCA, ca xkmssdk.TrustedCA) {
	c.mu.Lock()
	defer c.mu.Unlock()
	*slot = ca
	c.cert = nil
	c.renewAt = time.Time{}
	c.issuer = nil
}

// nodeLinkCredentialCommonName names this member's credential. The name is
// informational: a fleet node accepts the credential for the control-plane
// marker its CA wrote into it, not for its name.
func (s *Server) nodeLinkCredentialCommonName() string {
	id := uint64(0)
	if s.config != nil {
		id = s.config.Raft.NodeID
	}
	return "quicbaas-control-plane-node-link-" + strconv.FormatUint(id, 10)
}

// nodeLinkClientCredential returns the client certificate this server dials
// a fleet node's runtime link with: a certificate the platform CA issues to
// this server itself, for client authentication only, carrying the
// control-plane marker (fleet.NodeLinkControlPlaneExtension) no certificate
// signing request can carry. It is issued on first use and renewed once two
// thirds of its lifetime has passed, or at once when the platform CA's
// certificate is no longer the one that issued it.
//
// The CA is read, the credential issued and the cache written under one
// lock, the lock adoptCA changes the CA under, so a credential issued by a
// CA that has since been replaced is never stored.
func (s *Server) nodeLinkClientCredential(ctx context.Context) (*tls.Certificate, error) {
	c := &s.nodeLinkCredential
	c.mu.Lock()
	defer c.mu.Unlock()
	ca := s.xkmsCA
	if ca == nil {
		return nil, &NodeLinkCredentialError{Op: "issue", Cause: errors.New("the platform CA is not ready")}
	}
	issuer, err := ca.CACertificate()
	if err != nil {
		return nil, &NodeLinkCredentialError{Op: "read CA certificate", Cause: err}
	}
	if issuer == nil {
		return nil, &NodeLinkCredentialError{Op: "read CA certificate", Cause: errors.New("the platform CA has no certificate")}
	}
	now := time.Now()
	if c.cert != nil && now.Before(c.renewAt) && bytes.Equal(c.issuer, issuer.Raw) {
		return c.cert, nil
	}
	cert, err := s.issueNodeLinkClientCredential(ctx, ca)
	if err != nil {
		return nil, err
	}
	if err := cert.Leaf.CheckSignatureFrom(issuer); err != nil {
		return nil, &NodeLinkCredentialError{Op: "sign", Cause: fmt.Errorf("the issued certificate is not signed by the platform CA: %w", err)}
	}
	lifetime := cert.Leaf.NotAfter.Sub(cert.Leaf.NotBefore)
	c.cert = cert
	c.renewAt = cert.Leaf.NotBefore.Add(lifetime * 2 / 3)
	c.issuer = append([]byte(nil), issuer.Raw...)
	return cert, nil
}

// issueNodeLinkClientCredential has the platform CA sign a fresh key for the
// node link.
// DialFleetNode builds the runtime link to the fleet node reg records for
// backend the way the remote backend resolver does: mutual TLS with this
// server's node-link client credential (nodeLinkClientTLS), verified against
// the CAs that sign fleet node certificates and pinned to the identity and
// key the registration records. tokens supplies the bearer the node checks.
// The credential stays inside the server; the caller closes the returned
// backend with CloseAll.
func (s *Server) DialFleetNode(reg *orchestration.FleetNode, backend string, tokens orchestration.RemoteTokenSource) (*orchestration.RemoteACPBackend, error) {
	linkTLS := s.nodeLinkClientTLS()
	if linkTLS == nil {
		return nil, &NodeLinkCredentialError{Op: "dial", Cause: errors.New("the node-link TLS is not available")}
	}
	deps := orchestration.RemoteACPBackendDeps{
		Registration:    reg,
		Backend:         backend,
		TokenSource:     tokens,
		ClientTLSConfig: linkTLS,
	}
	if s.logger != nil {
		deps.Logger = logger.NewAdapter(s.logger)
	}
	return orchestration.NewRemoteACPBackend(deps)
}

func (s *Server) issueNodeLinkClientCredential(ctx context.Context, ca xkmssdk.TrustedCA) (*tls.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeLinkCredentialIssueTimeout)
	defer cancel()
	signer, _, err := dbxkms.GenerateRequesterKey(dbxkms.KeyAlgorithmECDSAP256)
	if err != nil {
		return nil, &NodeLinkCredentialError{Op: "generate key", Cause: err}
	}
	csrPEM, err := xkmssdk.CreateCSRWithKey(&xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{CommonName: s.nodeLinkCredentialCommonName()},
	}, signer)
	if err != nil {
		return nil, &NodeLinkCredentialError{Op: "build certificate request", Cause: err}
	}
	leaf, err := ca.SignCSR(ctx, csrPEM, &xkmssdk.TrustedCASignOptions{
		ValidityDays:    nodeLinkCredentialValidityDays,
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtKeyUsage:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		ExtraExtensions: []pkix.Extension{fleet.NodeLinkControlPlaneExtension()},
	})
	if err != nil {
		return nil, &NodeLinkCredentialError{Op: "sign", Cause: err}
	}
	if leaf == nil {
		return nil, &NodeLinkCredentialError{Op: "sign", Cause: errors.New("the platform CA returned no certificate")}
	}
	if !fleet.IsNodeLinkControlPlaneCertificate(leaf) {
		return nil, &NodeLinkCredentialError{Op: "sign", Cause: fmt.Errorf("the issued certificate %q is not a node-link client credential", leaf.Subject.CommonName)}
	}
	return &tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: signer, Leaf: leaf}, nil
}
