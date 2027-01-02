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
	"crypto/tls"
	"crypto/x509"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// foreignTenantSANError refuses a client certificate that names a tenant by
// its SPIFFE SAN but whose chain does not end at this cluster's CA.
type foreignTenantSANError struct {
	tenantID string
}

// Error describes the refusal without echoing the certificate.
func (e *foreignTenantSANError) Error() string {
	return "tls: client certificate names tenant " + e.tenantID +
		" by SPIFFE SAN but was not issued by this cluster's CA"
}

// withTenantSANIssuerCheck returns a copy of cfg whose handshake refuses a
// client certificate that names a tenant by SPIFFE SAN unless its chain ends
// at this cluster's CA.
//
// The listener also trusts operator and PIV CAs, so a certificate one of them
// issued passes the handshake. Every transport then reads the tenant from the
// SAN (go-qrdb's mTLS authenticator on gRPC, QUIC, MCP and the Unix socket,
// go-xkms's PIV login, this server's IAM PIV login), and only this cluster's
// CA may name a tenant that way: a certificate from another CA logs in by the
// thumbprint bound to it, with its tenant placed by home-realm discovery. A
// certificate that names no tenant passes unchanged, and so does a handshake
// with no client certificate. An existing VerifyConnection runs first.
func (s *Server) withTenantSANIssuerCheck(cfg *tls.Config) *tls.Config {
	if cfg == nil {
		return nil
	}
	out := cfg.Clone()
	previous := cfg.VerifyConnection
	out.VerifyConnection = func(cs tls.ConnectionState) error {
		if previous != nil {
			if err := previous(cs); err != nil {
				return err
			}
		}
		return s.verifyTenantSANIssuer(cs)
	}
	return out
}

// verifyTenantSANIssuer applies the rule withTenantSANIssuerCheck documents
// to one handshake.
func (s *Server) verifyTenantSANIssuer(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		return nil
	}
	leaf := cs.PeerCertificates[0]
	trustDomain := ""
	if s.config != nil {
		trustDomain = s.config.IAM.SPIFFETrustDomain
	}
	tenantID, err := qrdbsdk.TenantFromCert(leaf, trustDomain)
	if err != nil || tenantID == "" {
		// The certificate names no tenant (or one the readers refuse anyway).
		return nil
	}
	if roots := s.clusterCAPool(); roots != nil {
		intermediates := x509.NewCertPool()
		for _, c := range cs.PeerCertificates[1:] {
			intermediates.AddCert(c)
		}
		if _, verr := leaf.Verify(x509.VerifyOptions{
			Roots:         roots,
			Intermediates: intermediates,
			KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
		}); verr == nil {
			return nil
		}
	}
	return &foreignTenantSANError{tenantID: tenantID}
}

// clusterCAPool is this cluster's CA: the platform CA this node issues with
// and, in cluster mode, every member's published platform CA. It is nil when
// no CA is known, so no certificate can name a tenant by SAN.
func (s *Server) clusterCAPool() *x509.CertPool {
	pool := x509.NewCertPool()
	found := false
	if s.xkmsCA != nil {
		if bundle, err := s.xkmsCA.CABundle(); err == nil && pool.AppendCertsFromPEM(bundle) {
			found = true
		}
	}
	if s.isClusterMode() {
		for _, bundle := range s.clientCASnapshot().members {
			if pool.AppendCertsFromPEM(bundle) {
				found = true
			}
		}
	}
	if !found {
		return nil
	}
	return pool
}
