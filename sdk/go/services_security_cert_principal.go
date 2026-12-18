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

package quicbaas

import (
	"context"
	"crypto/x509"
	"errors"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// CertificatePrincipal is the go-qrdb principal a verified certificate
// resolves to: the user its SPKI thumbprint is bound to and the tenant the
// certificate names.
type CertificatePrincipal struct {
	// User is the go-qrdb user bound to the certificate's SPKI thumbprint.
	User *QRDBUser
	// TenantID is the tenant the certificate names, read by go-qrdb's
	// TenantFromClientCert rule.
	TenantID string
}

// PrincipalByCertificate implements AuthService.
func (s *authServiceImpl) PrincipalByCertificate(ctx context.Context, cert *x509.Certificate, trustDomain string) (*CertificatePrincipal, error) {
	const op = "auth.PrincipalByCertificate"
	if ctx == nil {
		return nil, sdkerrors.NewInvalidInput(op, "context is required")
	}
	if cert == nil || len(cert.RawSubjectPublicKeyInfo) == 0 {
		return nil, sdkerrors.NewInvalidInput(op, "a certificate with a public key is required")
	}
	if trustDomain == "" {
		return nil, sdkerrors.NewInvalidInput(op, "a trust domain is required")
	}
	tenantID, err := qrdbsdk.TenantFromClientCert(cert, trustDomain)
	if errors.Is(err, qrdbsdk.ErrSpiffeNoTenantID) || errors.Is(err, qrdbsdk.ErrNoClientCertificateTenantOU) {
		// A certificate that lacks the tenant SPIFFE ID or the tenant OU
		// names no tenant (maintainer decision 2026-12-11).
		return nil, sdkerrors.NewUnauthorized(op, "the certificate names no tenant")
	}
	if err != nil {
		return nil, err
	}
	if tenantID == "" {
		return nil, sdkerrors.NewUnauthorized(op, "the certificate names no tenant")
	}
	if !s.c.inBoundTenant(ctx, tenantID) {
		return nil, sdkerrors.NewNotFound(op, "no user is bound to this certificate")
	}
	u, err := s.UserByCertThumbprint(transport.ContextWithTenant(ctx, tenantID), ComputeSPKIThumbprint(cert))
	if err != nil {
		return nil, err
	}
	return &CertificatePrincipal{User: u, TenantID: tenantID}, nil
}
