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
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

func agentRegisterReq(t *testing.T, body string, cert *x509.Certificate) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/enroll", strings.NewReader(body))
	req.Host = "192.0.2.1:18080"
	req.Header.Set("Content-Type", "application/json")
	if cert != nil {
		req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
	}
	return req
}

func TestHandleAgentRegister_NoPeerCert(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, nil))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestHandleAgentRegister_InvalidOU(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	// Cert without an OU, so without the tenant (#1388).
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "agent01", Organization: []string{"acme"}},
	}
	asFleetNodeCert(cert)
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestHandleAgentRegister_InvalidJSON(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	cert := agentRegisterTestPeerCert(t, "acme", "agent01")
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, "{bad", cert))
	// 3433 open question 7
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestHandleAgentRegister_MissingTenant(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	cert := agentRegisterTestPeerCert(t, "acme", "agent01")
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":""}`, cert))
	// 3433 open question 7
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestHandleAgentRegister_TenantMismatch(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	// Cert Organization=acme but request tenant=other -> 403.
	cert := agentRegisterTestPeerCert(t, "acme", "agent01")
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"other"}`, cert))
	// 3433 open question 7
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestHandleAgentRegister_CertMissingTenant(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	// A service-principal certificate with the EKUs and an Organization but
	// no OU -> tenant claim missing -> 401. The CA always stamps the tenant
	// as the OU, so only a certificate it did not sign can lack one.
	san, err := url.Parse("spiffe://acme/svc/agent01")
	require.NoError(t, err)
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "agent01", Organization: []string{"acme"}},
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:         []*url.URL{san},
	}
	asFleetNodeCert(cert)
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "tenant claim")
}

// fakeFleetRegistrar captures the publish request.
type fakeFleetRegistrar struct {
	fleetNodeCertRecords
	called bool
	req    *iam.FleetRegistrarRequest
	err    error
}

func (f *fakeFleetRegistrar) RegisterFleetNode(_ context.Context, req *iam.FleetRegistrarRequest) error {
	f.called = true
	f.req = req
	return f.err
}

// With an agent registrar wired, a successful registration publishes the agent
// into the fleet registry (exercising the dialable-host + metadata path).
func TestHandleAgentRegister_PublishesToRegistry(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	reg := &fakeFleetRegistrar{}
	srv.SetFleetRegistrar(reg)

	cert := agentRegisterTestPeerCert(t, "acme", "10.0.0.5")
	body := `{"tenant_id":"acme","bind_addr":"0.0.0.0:9091","hostname":"agent01","metadata":{"backends":"kv,blob"}}`
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, body, cert))

	// 3433 open question 7
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	require.True(t, reg.called, "registrar must be invoked")
	assert.Equal(t, "acme", reg.req.TenantID)
	assert.Equal(t, []string{"kv", "blob"}, reg.req.Backends)
}
