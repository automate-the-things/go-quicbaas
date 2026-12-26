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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// usageRecordingCA records the profile of each request that reaches the CA.
type usageRecordingCA struct {
	xkmstransport.Client
	profiles []string
}

func (c *usageRecordingCA) IssueCertificate(_ context.Context, req *xkmstransport.IssueCertificateRequest) (*xkmstransport.IssueCertificateResponse, error) {
	c.profiles = append(c.profiles, req.Profile)
	return &xkmstransport.IssueCertificateResponse{}, nil
}

func (c *usageRecordingCA) SignCSR(_ context.Context, req *xkmstransport.SignCSRRequest) (*xkmstransport.SignCSRResponse, error) {
	c.profiles = append(c.profiles, req.Profile)
	return &xkmstransport.SignCSRResponse{}, nil
}

func TestHandleCertificate_Usage(t *testing.T) {
	endpoints := []struct {
		name    string
		path    string
		created int
		body    func(usage string) any
		handler func(*Server) http.HandlerFunc
	}{
		{
			name: "issue", path: "/api/v1/certificate/issue", created: http.StatusCreated,
			body: func(usage string) any {
				return IssueCertificateRESTRequest{CommonName: "usage.example.com", Usage: usage}
			},
			handler: func(s *Server) http.HandlerFunc { return s.HandleIssueCertificate },
		},
		{
			name: "sign-csr", path: "/api/v1/certificate/sign-csr", created: http.StatusOK,
			body:    func(usage string) any { return SignCSRRESTRequest{CSRPEM: "csr", Usage: usage} },
			handler: func(s *Server) http.HandlerFunc { return s.HandleSignCSR },
		},
	}
	tests := []struct {
		name     string
		usage    string
		profiles []string // nil: refused with 400
	}{
		{"client", "client", []string{"client"}},
		{"server", "server", []string{"server"}},
		{"empty", "", []string{"server"}},
		{"both", "both", nil},
		{"unknown", "codesigning", nil},
	}
	for _, ep := range endpoints {
		for _, tt := range tests {
			t.Run(ep.name+"/"+tt.name, func(t *testing.T) {
				server, mockService, cleanup := setupMockServer(t)
				defer cleanup()
				ca := &usageRecordingCA{}
				mockService.CertificateSvc = service.NewCertificateService(ca)

				body, err := json.Marshal(ep.body(tt.usage))
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewReader(body))
				req = req.WithContext(tenantctx.WithSystem(req.Context()))
				w := httptest.NewRecorder()
				ep.handler(server)(w, req)

				want := ep.created
				if tt.profiles == nil {
					want = http.StatusBadRequest
				}
				assert.Equal(t, want, w.Code, "body: %s", w.Body.String())
				assert.Equal(t, tt.profiles, ca.profiles)
			})
		}
	}
}
