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

package grpc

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
)

// v0587Tenant is the tenant the certificates below name. At go-qrdb v0.58.7 a
// tenant is a SPIFFE trust domain, and a certificate names it only when its
// first Subject OU and its SPIFFE ID's trust domain both say so.
const v0587Tenant = "tenant-a"

// v0587ClientCert issues a self-signed client certificate carrying spiffeID
// as its URI SAN (none when empty) and ou as its Subject OU (none when empty).
func v0587ClientCert(t *testing.T, spiffeID, ou string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "alice"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	if ou != "" {
		tmpl.Subject.OrganizationalUnit = []string{ou}
	}
	if spiffeID != "" {
		uri, err := url.Parse(spiffeID)
		if err != nil {
			t.Fatalf("parse spiffe id: %v", err)
		}
		tmpl.URIs = []*url.URL{uri}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	return cert
}

func TestTenantContextFromClientCert_SPIFFEAndOUResolveTheTenant(t *testing.T) {
	cert := v0587ClientCert(t, "spiffe://"+v0587Tenant+"/user/alice", v0587Tenant)

	ctx, err := tenantContextFromClientCert(context.Background(), cert, tenantInterceptorTrustDomain)
	if err != nil {
		t.Fatalf("tenantContextFromClientCert: %v", err)
	}
	got, ok := qrdbsdk.TenantFromContext(ctx)
	if !ok || got != qrdbsdk.NormalizeTenantID(v0587Tenant) {
		t.Fatalf("bound tenant = %q (%v), want %q", got, ok, v0587Tenant)
	}
}

func TestTenantContextFromClientCert_MissingOUIsRefused(t *testing.T) {
	for _, spiffeID := range []string{
		"spiffe://" + v0587Tenant + "/user/alice",
		"spiffe://" + tenantInterceptorTrustDomain + "/user/alice",
	} {
		t.Run(spiffeID, func(t *testing.T) {
			cert := v0587ClientCert(t, spiffeID, "")

			ctx, err := tenantContextFromClientCert(context.Background(), cert, tenantInterceptorTrustDomain)
			if !errors.Is(err, qrdbsdk.ErrInvalidClientCertificate) {
				t.Fatalf("err = %v, want ErrInvalidClientCertificate", err)
			}
			if _, ok := qrdbsdk.TenantFromContext(ctx); ok {
				t.Fatal("a certificate with no OU bound a tenant")
			}
		})
	}
}

func TestTenantContextFromClientCert_MissingSPIFFEIDIsRefused(t *testing.T) {
	cert := v0587ClientCert(t, "", v0587Tenant)

	ctx, err := tenantContextFromClientCert(context.Background(), cert, tenantInterceptorTrustDomain)
	if !errors.Is(err, qrdbsdk.ErrInvalidClientCertificate) {
		t.Fatalf("err = %v, want ErrInvalidClientCertificate", err)
	}
	if _, ok := qrdbsdk.TenantFromContext(ctx); ok {
		t.Fatal("a certificate with no SPIFFE ID bound a tenant")
	}
}
