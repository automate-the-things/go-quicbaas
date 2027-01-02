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

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// selfSignedTestCert returns a self-signed client certificate valid now.
func selfSignedTestCert(t *testing.T) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return cert
}

// TestSelfSignedAuth_JWKSURIReservedAddressRefused proves the authenticator
// the server uses never connects to a reserved address, given by number or by
// name.
func TestSelfSignedAuth_JWKSURIReservedAddressRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cert := selfSignedTestCert(t)
	set, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: cert.PublicKey, Certificates: []*x509.Certificate{cert}}}})
	if err != nil {
		t.Fatalf("marshal the set: %v", err)
	}
	var reads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		_, _ = w.Write(set)
	}))
	t.Cleanup(server.Close)

	for _, uri := range []string{server.URL, strings.Replace(server.URL, "127.0.0.1", "localhost", 1)} {
		storage := iam.NewMemoryStorage()
		app, err := iam.NewAppManager(storage, nil).RegisterApp(ctx, "tenant-1", iam.RegisterAppOptions{
			Name:                    "svc",
			GrantTypes:              []string{iam.GrantTypeClientCredentials},
			TokenEndpointAuthMethod: iam.AuthMethodSelfSignedTLSClientAuth,
			JWKSURI:                 uri,
		})
		if err != nil {
			t.Fatalf("RegisterApp: %v", err)
		}
		auth := iam.NewSelfSignedClientAuth(storage, iam.WithClientKeySetTransport(clientKeySetTransport()))
		_, err = auth.AuthenticateClient(ctx, cert, app.ClientID)
		if !errors.Is(err, iam.ErrMTLSKeySetAddressRefused) {
			t.Fatalf("%s: err = %v, want ErrMTLSKeySetAddressRefused", uri, err)
		}
	}
	if got := reads.Load(); got != 0 {
		t.Fatalf("the reserved address was read %d times", got)
	}
}
