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
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// fleetNodeCertRefusals are peer certificates that are not the certificate of
// the fleet node they claim: no serverAuth, or no name matching their common
// name.
func fleetNodeCertRefusals(t *testing.T, tenantID, cn string) map[string]*x509.Certificate {
	noServerAuth := agentRegisterTestPeerCert(t, tenantID, cn)
	noServerAuth.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	otherName := agentRegisterTestPeerCert(t, tenantID, cn)
	otherName.DNSNames = []string{"other.example"}
	otherName.IPAddresses = nil
	return map[string]*x509.Certificate{"no serverAuth": noServerAuth, "names another node": otherName}
}

// Enrolment refuses a peer certificate that is not a fleet node certificate
// and says to redeploy the node.
func TestHandleAgentRegister_RefusesNonFleetNodeCert(t *testing.T) {
	for name, cert := range fleetNodeCertRefusals(t, "acme", "agent01") {
		t.Run(name, func(t *testing.T) {
			srv := newFleetEnrollTestServer(t, "")
			w := httptest.NewRecorder()
			srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", w.Code)
			}
			// 3433 open question 7
			if !strings.Contains(w.Body.String(), "redeploy the node") {
				t.Fatalf("body = %q, want it to say redeploy the node", w.Body.String())
			}
		})
	}
}

// Heartbeat recovery refuses a peer certificate that is not a fleet node
// certificate, says to redeploy the node, and registers nothing.
func TestHeartbeatRecover_RefusesNonFleetNodeCert(t *testing.T) {
	const tenantID = "acme"
	const cn = "198.51.100.91"
	for name, cert := range fleetNodeCertRefusals(t, tenantID, cn) {
		t.Run(name, func(t *testing.T) {
			// 3433 open question 7
			if _, err := validateRecoveryPeerCert(cert); err == nil || !strings.Contains(err.Error(), "redeploy the node") {
				t.Fatalf("validateRecoveryPeerCert err = %v, want it to say redeploy the node", err)
			}
			srv, _, registrar := newRecoveryTestServer(t, 100)
			rec := makeHeartbeatRequest(t, srv, tenantID, iam.FleetNodeAppName(tenantID, cn), cert)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", rec.Code)
			}
			if calls := registrar.snapshot(); len(calls) != 0 {
				t.Fatalf("registrar called %d times for a refused certificate", len(calls))
			}
		})
	}
}
