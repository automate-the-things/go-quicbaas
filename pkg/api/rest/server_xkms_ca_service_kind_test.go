//go:build rest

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

package rest

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// TestXKMSCA_CertsGenerateRefusedServiceKind pins #3108: the REST issue and
// sign routes are gated by certs:generate alone, and that grant never mints a
// service-kind SPIFFE identity. A tenant-bound "server" profile (service
// kind) is refused with 403; a "client" profile (user kind) still issues.
func TestXKMSCA_CertsGenerateRefusedServiceKind(t *testing.T) {
	routes := []struct {
		name    string
		path    string
		handler func(*Server, http.ResponseWriter, *http.Request)
		body    func(profile string) any
		okCode  int
	}{
		{
			name:    "SignCSR",
			path:    "/api/v1/xkms/ca/sign",
			handler: (*Server).HandleXKMSSignCSR,
			body: func(profile string) any {
				return &xkmstransport.SignCSRRequest{CSRPEM: newXKMSCATenantTestCSR(t), Profile: profile, TenantID: "tenant-a"}
			},
			okCode: http.StatusOK,
		},
		{
			name:    "IssueCertificate",
			path:    "/api/v1/xkms/ca/issue",
			handler: (*Server).HandleXKMSIssueCertificate,
			body: func(profile string) any {
				return &xkmstransport.IssueCertificateRequest{CommonName: profile + ".example.test", Profile: profile, ValidityDays: 1, TenantID: "tenant-a"}
			},
			okCode: http.StatusCreated,
		},
	}

	// The only permission a caller needs on these routes is certs:generate.
	perms := map[string]RouteSpec{}
	for _, spec := range Routes() {
		perms[spec.Method+" "+spec.Pattern] = spec
	}
	for _, route := range routes {
		spec, ok := perms[http.MethodPost+" "+route.path]
		if !ok {
			t.Fatalf("route POST %s is not registered", route.path)
		}
		if spec.Resource+":"+spec.Action != "certs:generate" {
			t.Fatalf("POST %s permission = %s:%s, want certs:generate", route.path, spec.Resource, spec.Action)
		}
	}

	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(testca.New(t, "rest-service-kind-ca"))

	for _, route := range routes {
		for _, tc := range []struct {
			profile string
			want    func(okCode int) int
		}{
			{"server", func(int) int { return http.StatusForbidden }},
			{"client", func(okCode int) int { return okCode }},
		} {
			t.Run(route.name+"/profile="+tc.profile, func(t *testing.T) {
				payload, err := json.Marshal(route.body(tc.profile))
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				r := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(payload))
				r = r.WithContext(tenantctx.WithTenant(r.Context(), "tenant-a"))
				w := httptest.NewRecorder()

				route.handler(s, w, r)

				if want := tc.want(route.okCode); w.Code != want {
					t.Fatalf("status = %d, want %d; body=%s", w.Code, want, w.Body.String())
				}
			})
		}
	}
}

// TestXKMSCA_ServiceKindPrecheckBody pins the pre-check's body handling: a
// body over the configured limit is refused with 413 before the CA is
// reached, and a body that is not JSON is handed on for go-xkms to answer 400.
func TestXKMSCA_ServiceKindPrecheckBody(t *testing.T) {
	s := &Server{config: &Config{SPIFFETrustDomain: "example.test", MaxBodySize: 1024}}
	s.SetCertificateAuthority(testca.New(t, "rest-service-kind-body-ca"))

	for _, tc := range []struct {
		name string
		body []byte
		want int
	}{
		{"over the configured limit", bytes.Repeat([]byte("a"), 2048), http.StatusRequestEntityTooLarge},
		{"malformed", []byte("{not json"), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/xkms/ca/issue", bytes.NewReader(tc.body))
			r = r.WithContext(tenantctx.WithTenant(r.Context(), "tenant-a"))
			w := httptest.NewRecorder()

			BodyLimitMiddleware(s.config.MaxBodySize)(http.HandlerFunc(s.HandleXKMSIssueCertificate)).ServeHTTP(w, r)

			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

// TestXKMSCA_ServiceKindTenantRefusedFirst pins #3108: a service-kind request
// naming a foreign tenant, or made with no tenant bound, gets the tenant
// refusal (404), not the service-kind 403.
func TestXKMSCA_ServiceKindTenantRefusedFirst(t *testing.T) {
	routes := []struct {
		name    string
		path    string
		handler func(*Server, http.ResponseWriter, *http.Request)
		body    func(profile, tenantID string) any
	}{
		{
			name:    "SignCSR",
			path:    "/api/v1/xkms/ca/sign",
			handler: (*Server).HandleXKMSSignCSR,
			body: func(profile, tenantID string) any {
				return &xkmstransport.SignCSRRequest{CSRPEM: newXKMSCATenantTestCSR(t), Profile: profile, TenantID: tenantID}
			},
		},
		{
			name:    "IssueCertificate",
			path:    "/api/v1/xkms/ca/issue",
			handler: (*Server).HandleXKMSIssueCertificate,
			body: func(profile, tenantID string) any {
				return &xkmstransport.IssueCertificateRequest{CommonName: profile + ".example.test", Profile: profile, ValidityDays: 1, TenantID: tenantID}
			},
		},
	}

	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(testca.New(t, "rest-service-kind-tenant-ca"))

	for _, route := range routes {
		for _, tc := range []struct {
			name     string
			tenantID string
			bound    string
		}{
			{"foreign tenant", "tenant-b", "tenant-a"},
			{"unbound", "", ""},
		} {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				payload, err := json.Marshal(route.body("server", tc.tenantID))
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				r := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(payload))
				if tc.bound != "" {
					r = r.WithContext(tenantctx.WithTenant(r.Context(), tc.bound))
				}
				w := httptest.NewRecorder()

				route.handler(s, w, r)

				if want := http.StatusNotFound; w.Code != want {
					t.Fatalf("status = %d, want %d; body=%s", w.Code, want, w.Body.String())
				}
			})
		}
	}
}

// xkmsCALeafSPIFFEURIs decodes the leaf a go-xkms CA issue or sign response
// carries and returns it with the String() of each of its URI SANs.
func xkmsCALeafSPIFFEURIs(t *testing.T, body []byte) (*x509.Certificate, []string) {
	t.Helper()
	var resp struct {
		CertificatePEM []byte `json:"certificate_pem"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, body)
	}
	if len(resp.CertificatePEM) == 0 {
		t.Fatalf("response carries no certificate_pem; body=%s", body)
	}
	block, _ := pem.Decode(resp.CertificatePEM)
	if block == nil {
		t.Fatal("certificate PEM did not decode")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	uris := make([]string, 0, len(cert.URIs))
	for _, u := range cert.URIs {
		uris = append(uris, u.String())
	}
	return cert, uris
}

// TestXKMSCA_CertsGenerateClientLeafIsUserKind pins #3108: a certs:generate
// client issuance on either route carries exactly one SPIFFE ID, user-kind,
// in the caller's tenant.
func TestXKMSCA_CertsGenerateClientLeafIsUserKind(t *testing.T) {
	routes := []struct {
		name    string
		path    string
		handler func(*Server, http.ResponseWriter, *http.Request)
		body    func(profile string) any
		okCode  int
	}{
		{
			name:    "SignCSR",
			path:    "/api/v1/xkms/ca/sign",
			handler: (*Server).HandleXKMSSignCSR,
			body: func(profile string) any {
				return &xkmstransport.SignCSRRequest{CSRPEM: newXKMSCATenantTestCSR(t), Profile: profile, TenantID: "tenant-a"}
			},
			okCode: http.StatusOK,
		},
		{
			name:    "IssueCertificate",
			path:    "/api/v1/xkms/ca/issue",
			handler: (*Server).HandleXKMSIssueCertificate,
			body: func(profile string) any {
				return &xkmstransport.IssueCertificateRequest{CommonName: profile + ".example.test", Profile: profile, ValidityDays: 1, TenantID: "tenant-a"}
			},
			okCode: http.StatusCreated,
		},
	}

	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(testca.New(t, "rest-service-kind-leaf-ca"))

	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			payload, err := json.Marshal(route.body("client"))
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			r := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(payload))
			r = r.WithContext(tenantctx.WithTenant(r.Context(), "tenant-a"))
			w := httptest.NewRecorder()

			route.handler(s, w, r)

			if w.Code != route.okCode {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, route.okCode, w.Body.String())
			}
			cert, uris := xkmsCALeafSPIFFEURIs(t, w.Body.Bytes())
			if len(uris) != 1 {
				t.Fatalf("leaf URI SANs = %q, want exactly one SPIFFE ID", uris)
			}
			if want := "spiffe://example.test/tenant/tenant-a/user/"; !strings.HasPrefix(uris[0], want) {
				t.Fatalf("leaf SPIFFE ID = %q, want prefix %q", uris[0], want)
			}
			tenantID, err := qrdbsdk.TenantFromCert(cert, "example.test")
			if err != nil {
				t.Fatalf("read SPIFFE tenant: %v", err)
			}
			id, err := qrdbsdk.WorkloadFromCert(cert)
			if err != nil {
				t.Fatalf("read SPIFFE workload: %v", err)
			}
			if id.Kind != qrdbsdk.SpiffeKindUser {
				t.Fatalf("leaf SPIFFE kind = %q, want %q", id.Kind, qrdbsdk.SpiffeKindUser)
			}
			if tenantID != "tenant-a" {
				t.Fatalf("leaf SPIFFE tenant = %q, want %q", tenantID, "tenant-a")
			}
		})
	}
}

// TestXKMSCA_ServiceKindPrecheckHonoursBodyLimit pins #3108: a body over 1 MiB
// but under the configured limit reaches the CA.
func TestXKMSCA_ServiceKindPrecheckHonoursBodyLimit(t *testing.T) {
	s := &Server{config: &Config{SPIFFETrustDomain: "example.test", MaxBodySize: 4 << 20}}
	s.SetCertificateAuthority(testca.New(t, "rest-service-kind-limit-ca"))

	payload, err := json.Marshal(&xkmstransport.IssueCertificateRequest{CommonName: "big.example.test", Profile: "client", ValidityDays: 1, TenantID: "tenant-a"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	body := append(payload, bytes.Repeat([]byte(" "), (1<<20)+1)...)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/xkms/ca/issue", bytes.NewReader(body))
	r = r.WithContext(tenantctx.WithTenant(r.Context(), "tenant-a"))
	w := httptest.NewRecorder()

	BodyLimitMiddleware(s.config.MaxBodySize)(http.HandlerFunc(s.HandleXKMSIssueCertificate)).ServeHTTP(w, r)

	if want := http.StatusCreated; w.Code != want {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, want, w.Body.String())
	}
}
