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

//go:build integration && rest

package fleet_enrollment_test

// SPEC row fleet-node-enrolment (go-quicbaas#3550): a fleet node is enrolled
// from a declared object and a join credential, with no CLI run on the
// server host. The tenant's API client declares the node; the node redeems
// the credential at the public join route for an identity from the server's
// real CA, and enrols with that identity over mTLS; it is then listed. Run
// by `make integration-test-fleet-node-enrolment`.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// declaredNodeName is the node's name: its certificate's CN is
// "agent-<name>", the enrolled agent the harness expects (enrollAgent).
const declaredNodeName = "agent-04"

// FleetNodeJoin serves the fixture's join service, as the facade does.
func (s *enrollmentService) FleetNodeJoin() service.FleetNodeJoinService {
	return s.nodeJoin
}

// bindNodeJoin binds the join service to a guarded KV and a real CA.
func (f *enrollmentFixture) bindNodeJoin(t *testing.T) {
	t.Helper()
	binder, ok := f.nodeJoin.(service.FleetNodeJoinBinder)
	require.True(t, ok, "the join service must accept a store and an issuer, as server lifecycle binds it")
	issuer, err := service.NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "QuicBaaS #3550 Fleet Root CA"))
	require.NoError(t, err)
	require.NoError(t, binder.BindFleetNodeJoin(orchestration.NewMemoryTaskKV(), issuer, "burnin.example.internal"))
}

// declare drives POST /api/v1/fleet/declared-nodes as a caller of tenant.
func (f *enrollmentFixture) declare(t *testing.T, tenant, name string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(service.DeclareFleetNodeRequest{Name: name})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/declared-nodes", bytes.NewReader(body))
	req = req.WithContext(tenantctx.WithTenant(context.Background(), tenant))
	w := httptest.NewRecorder()
	f.server.HandleDeclareFleetNode(w, req)
	return w
}

// join drives POST /api/v1/fleet/join with the credential as the bearer.
func (f *enrollmentFixture) join(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/join", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.server.HandleFleetNodeJoin(w, req)
	return w
}

func TestE2E_FleetNodeEnrolment_DeclaredNodeJoinsAndEnrols(t *testing.T) {
	f := newEnrollmentFixture(t)
	f.bindNodeJoin(t)

	w := f.declare(t, enrollTenant, declaredNodeName)
	require.Equal(t, http.StatusCreated, w.Code, "declare body: %s", w.Body.String())
	var declared service.DeclaredFleetNode
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &declared))
	require.NotEmpty(t, declared.JoinToken)
	require.Equal(t, enrollTenant, declared.Declaration.TenantID)

	w = f.join(t, declared.JoinToken)
	require.Equal(t, http.StatusOK, w.Code, "join body: %s", w.Body.String())
	var identity service.FleetNodeJoinResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &identity))

	// The identity is a key pair whose certificate chains to the CA bundle
	// it came with and is a client certificate.
	pair, err := tls.X509KeyPair([]byte(identity.CertificatePEM), []byte(identity.PrivateKeyPEM))
	require.NoError(t, err, "the joined key must be the certificate's")
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM([]byte(identity.CAPEM)), "the CA bundle must parse")
	_, err = cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	require.NoError(t, err, "the joined certificate must chain to the CA bundle")
	require.Equal(t, enrollAgent, cert.Subject.CommonName)

	// The node enrols with that identity over mTLS, and is listed.
	f.register(t, cert)
	count, nodes := f.listFleet(t, enrollTenant)
	require.Equal(t, 1, count, "the joined node must be listed: %+v", nodes)

	// The credential was single-use, and the declaration records the join.
	w = f.join(t, declared.JoinToken)
	require.Equal(t, http.StatusUnauthorized, w.Code, "replayed join body: %s", w.Body.String())
	got, err := f.nodeJoin.GetFleetNodeDeclaration(tenantctx.WithTenant(context.Background(), enrollTenant), "", declaredNodeName)
	require.NoError(t, err)
	require.NotNil(t, got.JoinedAt)
	require.Equal(t, cert.SerialNumber.Text(16), got.CertificateSerial)
}

func TestE2E_FleetNodeEnrolment_JoinRefusals(t *testing.T) {
	f := newEnrollmentFixture(t)

	// Before the server binds the service, a join is unavailable, not let
	// through.
	w := f.join(t, service.FleetJoinTokenPrefix+"x")
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "unbound join body: %s", w.Body.String())

	f.bindNodeJoin(t)
	for what, token := range map[string]string{
		"no credential":      "",
		"unknown credential": service.FleetJoinTokenPrefix + "YQ.Yg.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"not a credential":   "eyJhbGciOiJub25lIn0.e30.",
	} {
		w := f.join(t, token)
		require.Equal(t, http.StatusUnauthorized, w.Code, "%s: %s", what, w.Body.String())
		require.NotContains(t, w.Body.String(), "BEGIN", "%s: a refused join must carry no identity", what)
	}

	// A declared name is not declared twice, and its answer carries the
	// credential only to the declaring call.
	require.Equal(t, http.StatusCreated, f.declare(t, enrollTenant, declaredNodeName).Code)
	w = f.declare(t, enrollTenant, declaredNodeName)
	require.Equal(t, http.StatusConflict, w.Code, "second declare body: %s", w.Body.String())
	require.NotContains(t, w.Body.String(), service.FleetJoinTokenPrefix)

	// No identity was issued for any refusal: nothing enrolled.
	count, _ := f.listFleet(t, enrollTenant)
	require.Zero(t, count)
}
