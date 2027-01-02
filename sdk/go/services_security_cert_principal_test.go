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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net/url"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const principalTrustDomain = "quicbaas.test"

// newPrincipalCert returns a self-signed P-256 certificate with the given
// subject OUs and URI SANs.
func newPrincipalCert(t *testing.T, ou []string, uris []*url.URL) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "device", OrganizationalUnit: ou},
		URIs:         uris,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	return cert
}

// tenantPrincipalCert is a certificate naming tenant: SAN
// spiffe://<tenant>/svc/device with the tenant as first Subject OU. A
// certificate names a tenant only when both agree (maintainer decision
// 2026-12-11).
func tenantPrincipalCert(t *testing.T, tenant string) *x509.Certificate {
	t.Helper()
	uris := []*url.URL{{Scheme: "spiffe", Host: tenant, Path: "/svc/device"}}
	return newPrincipalCert(t, []string{tenant}, uris)
}

func boundPrincipal(cert *x509.Certificate, tenant string) map[string]*qrdbsdk.User {
	return map[string]*qrdbsdk.User{ComputeSPKIThumbprint(cert): {ID: 7, Username: "device", TenantID: tenant}}
}

func TestAuthPrincipalByCertificate_TenantFromOU(t *testing.T) {
	for _, tr := range certIdentityTransports() {
		t.Run(tr.name, func(t *testing.T) {
			cert := tenantPrincipalCert(t, "acme")
			auth := tr.auth(t, boundPrincipal(cert, "acme"))
			got, err := auth.PrincipalByCertificate(context.Background(), cert, principalTrustDomain)
			if err != nil {
				t.Fatalf("PrincipalByCertificate: %v", err)
			}
			if got.TenantID != "acme" || got.User == nil || got.User.ID != 7 || got.User.TenantID != "acme" {
				t.Fatalf("got %+v, user %+v", got, got.User)
			}
		})
	}
}

func TestAuthPrincipalByCertificate_NoTenantRefused(t *testing.T) {
	cases := []struct {
		name string
		ou   []string
	}{
		{name: "no OU and no SPIFFE ID"},
		// A tenant OU without a SPIFFE ID names no tenant (maintainer
		// decision 2026-12-11).
		{name: "OU only", ou: []string{"acme"}},
	}
	for _, tr := range certIdentityTransports() {
		for _, tc := range cases {
			t.Run(tr.name+"/"+tc.name, func(t *testing.T) {
				cert := newPrincipalCert(t, tc.ou, nil)
				auth := tr.auth(t, boundPrincipal(cert, "acme"))
				got, err := auth.PrincipalByCertificate(context.Background(), cert, principalTrustDomain)
				if !sdkerrors.IsUnauthorized(err) || got != nil {
					t.Fatalf("want Unauthorized and nil, got %+v, %v", got, err)
				}
			})
		}
	}
}

func TestAuthPrincipalByCertificate_UserInOtherTenantNotFound(t *testing.T) {
	for _, tr := range certIdentityTransports() {
		t.Run(tr.name, func(t *testing.T) {
			cert := tenantPrincipalCert(t, "acme")
			auth := tr.auth(t, boundPrincipal(cert, "globex"))
			_, err := auth.PrincipalByCertificate(context.Background(), cert, principalTrustDomain)
			if !sdkerrors.IsNotFound(err) {
				t.Fatalf("want NotFound, got %v", err)
			}
		})
	}
}

func TestAuthPrincipalByCertificate_CallerTenantMismatchNotFound(t *testing.T) {
	for _, tr := range certIdentityTransports() {
		t.Run(tr.name, func(t *testing.T) {
			cert := tenantPrincipalCert(t, "acme")
			auth := tr.auth(t, boundPrincipal(cert, "acme"), WithTenant("globex"))
			_, err := auth.PrincipalByCertificate(context.Background(), cert, principalTrustDomain)
			if !sdkerrors.IsNotFound(err) {
				t.Fatalf("want NotFound, got %v", err)
			}
		})
	}
}

func TestAuthPrincipalByCertificate_ForeignSPIFFERefused(t *testing.T) {
	for _, tr := range certIdentityTransports() {
		t.Run(tr.name, func(t *testing.T) {
			uris := []*url.URL{{Scheme: "spiffe", Host: "other.test", Path: "/tenant/acme"}}
			cert := newPrincipalCert(t, []string{"acme"}, uris)
			auth := tr.auth(t, boundPrincipal(cert, "acme"))
			_, err := auth.PrincipalByCertificate(context.Background(), cert, principalTrustDomain)
			if !errors.Is(err, qrdbsdk.ErrInvalidClientCertificate) {
				t.Fatalf("want ErrInvalidClientCertificate, got %v", err)
			}
		})
	}
}

func TestAuthPrincipalByCertificate_InvalidInput(t *testing.T) {
	auth := newCertIdentityEmbeddedAuth(t, map[string]*qrdbsdk.User{})
	ctx := context.Background()
	if _, err := auth.PrincipalByCertificate(ctx, nil, principalTrustDomain); !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("nil cert: want InvalidInput, got %v", err)
	}
	if _, err := auth.PrincipalByCertificate(ctx, &x509.Certificate{}, principalTrustDomain); !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("empty cert: want InvalidInput, got %v", err)
	}
	cert := tenantPrincipalCert(t, "acme")
	if _, err := auth.PrincipalByCertificate(ctx, cert, ""); !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("empty trust domain: want InvalidInput, got %v", err)
	}
}
