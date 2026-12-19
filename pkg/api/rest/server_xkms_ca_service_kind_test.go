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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"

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
// body over the cap is refused with 413 before the CA is reached, and a body
// that is not JSON is handed on for go-xkms to answer 400.
func TestXKMSCA_ServiceKindPrecheckBody(t *testing.T) {
	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(testca.New(t, "rest-service-kind-body-ca"))

	for _, tc := range []struct {
		name string
		body []byte
		want int
	}{
		{"oversized", bytes.Repeat([]byte("a"), xkmsCARequestMaxBody+1), http.StatusRequestEntityTooLarge},
		{"malformed", []byte("{not json"), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/xkms/ca/issue", bytes.NewReader(tc.body))
			r = r.WithContext(tenantctx.WithTenant(r.Context(), "tenant-a"))
			w := httptest.NewRecorder()

			s.HandleXKMSIssueCertificate(w, r)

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
