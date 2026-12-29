//go:build rest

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

package rest

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// countingTCGCA is a TCGCA that counts the calls that reach it. Every other
// method is the nil embedded interface and is never called by these tests.
type countingTCGCA struct {
	xkmssdk.TCGCA
	calls atomic.Int32
}

func (c *countingTCGCA) IssueEKCertificate(context.Context, *xkmssdk.TrustedCACertificateRequest, crypto.PublicKey) (*x509.Certificate, error) {
	c.calls.Add(1)
	return nil, xkmsca.ErrXKMSCATCGNotSupported
}

func (c *countingTCGCA) IssueAKCertificate(context.Context, *xkmssdk.TrustedCACertificateRequest, crypto.PublicKey) (*x509.Certificate, error) {
	c.calls.Add(1)
	return nil, xkmsca.ErrXKMSCATCGNotSupported
}

func (c *countingTCGCA) EnrollDevice(context.Context, []byte, *xkmssdk.TrustedCACertificateRequest) (*xkmssdk.TCGEnrollmentResult, error) {
	c.calls.Add(1)
	return &xkmssdk.TCGEnrollmentResult{IAKCertDER: []byte("IAK"), IDevIDCertDER: []byte("IDEVID")}, nil
}

// tcgTestPublicKeyDER returns a valid DER (PKIX) public key.
func tcgTestPublicKeyDER(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	return der
}

// xkmsCATCGRoute is one TCG route of the REST server with a request body
// builder for the requested tenant.
type xkmsCATCGRoute struct {
	name    string
	path    string
	handler func(*Server, http.ResponseWriter, *http.Request)
	body    func(tenantID string) any
}

func xkmsCATCGRoutes(t *testing.T) []xkmsCATCGRoute {
	pubDER := tcgTestPublicKeyDER(t)
	return []xkmsCATCGRoute{
		{"EK", "/api/v1/xkms/ca/tcg/ek", (*Server).HandleXKMSIssueEKCertificate, func(tenantID string) any {
			return &xkmstransport.IssueEKCertificateRequest{CommonName: "dev-1", EKPublicKey: pubDER, TenantID: tenantID}
		}},
		{"AK", "/api/v1/xkms/ca/tcg/ak", (*Server).HandleXKMSIssueAKCertificate, func(tenantID string) any {
			return &xkmstransport.IssueAKCertificateRequest{CommonName: "ak-1", PublicKey: pubDER, TenantID: tenantID}
		}},
		{"SignTCGCSR", "/api/v1/xkms/ca/tcg/sign-csr", (*Server).HandleXKMSSignTCGCSR, func(tenantID string) any {
			return &xkmstransport.SignTCGCSRRequest{CommonName: "dev-1", TCGCSR: []byte{1}, TenantID: tenantID}
		}},
		{"EnrollDevice", "/api/v1/xkms/ca/tcg/enroll", (*Server).HandleXKMSEnrollDevice, func(tenantID string) any {
			return &xkmstransport.EnrollDeviceRequest{CommonName: "dev-1", PackedCSR: []byte{1}, TenantID: tenantID}
		}},
	}
}

// serveXKMSCATCG sends body to route with the caller bound to bound (unbound
// when empty) and returns the recorded response.
func serveXKMSCATCG(t *testing.T, s *Server, route xkmsCATCGRoute, bound string, body any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(payload))
	if bound != "" {
		r = r.WithContext(tenantctx.WithTenant(r.Context(), bound))
	}
	w := httptest.NewRecorder()
	BodyLimitMiddleware(s.config.MaxBodySize)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route.handler(s, w, r)
	})).ServeHTTP(w, r)
	return w
}

// TestXKMSCA_TCGBareKeyIsUnimplemented: an EK or AK request with a valid
// public key in the system tenant is refused with 501 and the evidence
// refusal, not an internal error.
func TestXKMSCA_TCGBareKeyIsUnimplemented(t *testing.T) {
	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(testca.New(t, "rest-tcg-bare-key-ca"))

	for _, route := range xkmsCATCGRoutes(t)[:2] {
		t.Run(route.name, func(t *testing.T) {
			w := serveXKMSCATCG(t, s, route, tenantctx.SystemTenantID, route.body(""))
			if want := http.StatusNotImplemented; w.Code != want {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, want, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "evidence") {
				t.Fatalf("body = %s, want the evidence refusal", w.Body.String())
			}
		})
	}
}

// TestXKMSCA_TCGTenantRefusalIsForbidden: every TCG route called by a tenant
// other than the system tenant, for itself, is refused with 403 and the
// refusal text.
func TestXKMSCA_TCGTenantRefusalIsForbidden(t *testing.T) {
	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(testca.New(t, "rest-tcg-tenant-ca"))

	for _, route := range xkmsCATCGRoutes(t) {
		for _, tc := range []struct {
			name, bound, tenantID string
		}{
			{"own tenant", "tenant-a", ""},
			{"own tenant named", "tenant-a", "tenant-a"},
		} {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				w := serveXKMSCATCG(t, s, route, tc.bound, route.body(tc.tenantID))
				if want := http.StatusForbidden; w.Code != want {
					t.Fatalf("status = %d, want %d; body=%s", w.Code, want, w.Body.String())
				}
				if !strings.Contains(w.Body.String(), "system tenant only") {
					t.Fatalf("body = %s, want the tenant refusal", w.Body.String())
				}
			})
		}
	}
}

// TestXKMSCA_TCGPrecheckHandsOn: a request the pre-check does not refuse
// keeps the answer go-xkms gives it: a body that does not decode, a missing
// common name and a missing key are 400, a tenant the caller may not act
// for (or no bound tenant) is 404, and a body over the limit is 413.
func TestXKMSCA_TCGPrecheckHandsOn(t *testing.T) {
	s := &Server{config: &Config{SPIFFETrustDomain: "example.test", MaxBodySize: 1024}}
	s.SetCertificateAuthority(testca.New(t, "rest-tcg-hand-on-ca"))
	routes := xkmsCATCGRoutes(t)

	for _, route := range routes {
		for _, tc := range []struct {
			name  string
			body  any
			bound string
			want  int
		}{
			{"malformed", json.RawMessage(`"not a request"`), tenantctx.SystemTenantID, http.StatusBadRequest},
			{"no common name", map[string]any{"ek_public_key": []byte{1}, "public_key": []byte{1}, "tcg_csr": []byte{1}, "packed_csr": []byte{1}}, tenantctx.SystemTenantID, http.StatusBadRequest},
			{"no key", map[string]any{"common_name": "dev-1"}, tenantctx.SystemTenantID, http.StatusBadRequest},
			{"foreign tenant", route.body("tenant-b"), "tenant-a", http.StatusNotFound},
			{"system for an unknown tenant", route.body("tenant-a"), tenantctx.SystemTenantID, http.StatusNotFound},
			{"unbound", route.body(""), "", http.StatusNotFound},
			{"over the limit", strings.Repeat("a", 2048), tenantctx.SystemTenantID, http.StatusRequestEntityTooLarge},
		} {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				w := serveXKMSCATCG(t, s, route, tc.bound, tc.body)
				if w.Code != tc.want {
					t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.want, w.Body.String())
				}
			})
		}
	}
}

// TestXKMSCA_TCGAllowedReachesCA: device enrollment in the system tenant
// still reaches the CA, and a refused request does not.
func TestXKMSCA_TCGAllowedReachesCA(t *testing.T) {
	ca := &countingTCGCA{}
	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(ca)
	routes := xkmsCATCGRoutes(t)
	enroll := routes[3]

	w := serveXKMSCATCG(t, s, enroll, tenantctx.SystemTenantID, enroll.body(""))
	if w.Code < 200 || w.Code > 299 {
		t.Fatalf("enroll status = %d, want success; body=%s", w.Code, w.Body.String())
	}
	if got := ca.calls.Load(); got != 1 {
		t.Fatalf("CA calls after enroll = %d, want 1", got)
	}

	for _, refused := range []struct {
		route xkmsCATCGRoute
		bound string
		want  int
	}{
		{routes[0], tenantctx.SystemTenantID, http.StatusNotImplemented},
		{routes[1], tenantctx.SystemTenantID, http.StatusNotImplemented},
		{routes[2], "tenant-a", http.StatusForbidden},
		{routes[3], "tenant-a", http.StatusForbidden},
	} {
		w := serveXKMSCATCG(t, s, refused.route, refused.bound, refused.route.body(""))
		if w.Code != refused.want {
			t.Fatalf("%s status = %d, want %d; body=%s", refused.route.name, w.Code, refused.want, w.Body.String())
		}
	}
	if got := ca.calls.Load(); got != 1 {
		t.Fatalf("CA calls after refused requests = %d, want 1", got)
	}
}
