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

// TestXKMSCA_RefusesServiceKindSPIFFE pins #3108: the REST CA routes are
// gated by certs:generate, which does not grant a workload identity, so a
// tenant-bound request whose profile would stamp a service-kind (svc) SPIFFE
// ID is refused, while a client-kind (user) request still issues.
func TestXKMSCA_RefusesServiceKindSPIFFE(t *testing.T) {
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
				return &xkmstransport.IssueCertificateRequest{CommonName: "bob", Profile: profile, ValidityDays: 1, TenantID: "tenant-a"}
			},
			okCode: http.StatusCreated,
		},
	}
	cases := []struct {
		profile string
		refused bool
	}{
		{"server", true},
		{"client", false},
	}

	s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}}
	s.SetCertificateAuthority(testca.New(t, "rest-service-kind-ca"))

	for _, route := range routes {
		for _, tc := range cases {
			t.Run(route.name+"/profile="+tc.profile, func(t *testing.T) {
				payload, err := json.Marshal(route.body(tc.profile))
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				r := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(payload))
				r = r.WithContext(tenantctx.WithTenant(r.Context(), "tenant-a"))
				w := httptest.NewRecorder()

				route.handler(s, w, r)

				if !tc.refused {
					if w.Code != route.okCode {
						t.Fatalf("status = %d, want %d; body=%s", w.Code, route.okCode, w.Body.String())
					}
					return
				}
				// go-xkms's CAHandlers does not yet map the servicer's
				// forbidden refusal to 403 (it answers 500); what this pins
				// is that no certificate is issued.
				if w.Code < http.StatusBadRequest {
					t.Fatalf("service-kind request was not refused: status = %d; body=%s", w.Code, w.Body.String())
				}
				if bytes.Contains(w.Body.Bytes(), []byte("BEGIN CERTIFICATE")) {
					t.Fatalf("refused response carries a certificate: %s", w.Body.String())
				}
			})
		}
	}
}
