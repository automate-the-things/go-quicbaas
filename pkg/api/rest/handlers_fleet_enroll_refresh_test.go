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

// handlers_fleet_enroll_refresh_test.go covers the register handler's half
// of the re-registration contract (go-quicbaas#646): the registrar's refusals
// about WHO is registering reach the daemon, and the record names the
// principal and key the refresh is bounded to.

package rest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// refusingRegistrar answers every registration with a fixed error, standing in
// for the fleet registry's decision about the caller's identity.
type refusingRegistrar struct {
	fleetNodeCertRecords
	err error
}

// RegisterFleetNode implements iam.FleetRegistrar.
func (r *refusingRegistrar) RegisterFleetNode(_ context.Context, _ *iam.FleetRegistrarRequest) error {
	return r.err
}

// registerRequestWithRegistrar drives one registration through the handler
// with the supplied registrar wired, returning the recorded response.
func registerRequestWithRegistrar(t *testing.T, registrar interface{}, cn string) *httptest.ResponseRecorder {
	t.Helper()

	srv := newFleetEnrollTestServer(t, "https://ingest.example:19090")
	srv.SetFleetRegistrar(registrar)

	body := `{"tenant_id":"acme","bind_addr":"10.0.0.5:9091","hostname":"` + cn + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/enroll", strings.NewReader(body))
	req.Host = "central.example:18080"
	req.Header.Set("Content-Type", "application/json")
	req.TLS = &tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{agentRegisterTestPeerCert(t, "acme", cn)},
	}

	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, req)
	return w
}

// TestHandleAgentRegister_PrincipalMismatchIsRefused pins that an identity
// takeover is ANSWERED rather than logged. The agent id is a sanitised
// derivation of the certificate CommonName, so two subjects can address one
// record; the caller must be told it may not have that record instead of
// leaving with credentials and a silently unrefreshed registration.
func TestHandleAgentRegister_PrincipalMismatchIsRefused(t *testing.T) {
	w := registerRequestWithRegistrar(t, &refusingRegistrar{
		err: &orchestration.FleetNodePrincipalMismatchError{
			TenantID: "acme", NodeID: "agent-acme-agent01",
			Recorded: "agent.01", Presented: "agent 01",
		},
	}, "agent01")

	// 3433 open question 7
	require.Equal(t, http.StatusConflict, w.Code, "body=%s", w.Body.String())

	var resp map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "agent_id_conflict", resp["error"])
}

// TestHandleAgentRegister_DisabledAgentIsRefused keeps DisableFleetNode
// meaningful: a daemon an operator took out of service must not re-enroll its
// way back in, and must be told so.
func TestHandleAgentRegister_DisabledAgentIsRefused(t *testing.T) {
	w := registerRequestWithRegistrar(t, &refusingRegistrar{
		err: &orchestration.FleetNodeDisabledError{TenantID: "acme", NodeID: "agent-acme-agent02"},
	}, "agent02")

	// 3433 open question 7
	require.Equal(t, http.StatusForbidden, w.Code, "body=%s", w.Body.String())

	var resp map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "agent_disabled", resp["error"])
}

// TestHandleAgentRegister_OperationalRegistrarFailureIsRetryable pins the
// other half: a registry that is merely broken refuses the enrolment as
// retryable (503), because a node whose key binding was not committed
// would heartbeat as healthy while no work can be dispatched to it.
func TestHandleAgentRegister_OperationalRegistrarFailureIsRetryable(t *testing.T) {
	w := registerRequestWithRegistrar(t, &refusingRegistrar{
		err: &orchestration.FleetRegistryError{
			Sentinel: orchestration.ErrFleetRegistryRequired,
			Message:  "store is down",
		},
	}, "agent03")

	// 3433 open question 7
	// The registry record binds the node's certificate key; a refresh that
	// did not commit must not answer 201, or the node caches an enrolment
	// under a key no dispatch will accept. 503 is what the enroller retries.
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "temporarily_unavailable")
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	require.NotContains(t, w.Body.String(), "client_secret", "a refused enrolment must hand back no credentials")
}

// switchableRegistrar commits registrations until err is set, standing in for
// a fleet registry that becomes unavailable between two enrolments.
type switchableRegistrar struct {
	fleetNodeCertRecords
	mu  sync.Mutex
	err error
}

// RegisterFleetNode implements iam.FleetRegistrar.
func (r *switchableRegistrar) RegisterFleetNode(_ context.Context, _ *iam.FleetRegistrarRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *switchableRegistrar) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

// enrolWithCert drives one enrolment of cn presenting peer.
func enrolWithCert(srv *Server, cn string, peer *x509.Certificate) *httptest.ResponseRecorder {
	body := `{"tenant_id":"acme","bind_addr":"10.0.0.5:9091","hostname":"` + cn + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/enroll", strings.NewReader(body))
	req.Host = "central.example:18080"
	req.Header.Set("Content-Type", "application/json")
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{peer}}
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, req)
	return w
}

// TestHandleAgentRegister_RefusedReEnrolmentKeepsTheWorkingCredentials pins
// that a re-enrolment whose registry refresh does not commit leaves the node
// with the credentials it enrolled with: the client secret still validates,
// the mTLS application is still pinned to the enrolled certificate and the
// certificate principal is still bound to the enrolled key.
func TestHandleAgentRegister_RefusedReEnrolmentKeepsTheWorkingCredentials(t *testing.T) {
	ctx := context.Background()
	srv := newFleetEnrollTestServer(t, "https://ingest.example:19090")
	registrar := &switchableRegistrar{}
	srv.SetFleetRegistrar(registrar)
	svc, ok := srv.service.(*agentRegisterTestService)
	require.True(t, ok)

	// Two real certificates with two keys: a template without DER or key bytes
	// gives both the same thumbprints, and the pin assertions would hold even
	// if the renewed certificate stayed pinned.
	enrolled := agentOAuthSignedPeerCert(t, "acme", "agent05")
	renewed := agentOAuthSignedPeerCert(t, "acme", "agent05")
	require.NotEqual(t, iam.CertThumbprintS256(enrolled), iam.CertThumbprintS256(renewed))
	require.NotEqual(t, qrdbsdk.ComputeSPKIThumbprint(enrolled), qrdbsdk.ComputeSPKIThumbprint(renewed))

	w := enrolWithCert(srv, "agent05", enrolled)
	require.Equal(t, http.StatusCreated, w.Code, "body=%s", w.Body.String())
	var resp fleetEnrollResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.ClientSecret)
	require.NotEmpty(t, resp.MTLSClientID)

	tctx := tenantctx.WithTenant(ctx, "acme")
	before, err := svc.identityStore.GetUserByUsername(tctx, "acme", "agent05")
	require.NoError(t, err)
	beforeJSON, err := json.Marshal(before)
	require.NoError(t, err)

	registrar.fail(&orchestration.FleetRegistryError{
		Sentinel: orchestration.ErrFleetRegistryRequired,
		Message:  "store is down",
	})
	w = enrolWithCert(srv, "agent05", renewed)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())

	valid, err := svc.appManager.ValidateClientCredentials(ctx, resp.ClientID, resp.ClientSecret)
	require.NoError(t, err)
	assert.True(t, valid, "the secret the node enrolled with must still obtain a token")

	mtlsApp, err := svc.appStorage.GetApp(ctx, resp.MTLSClientID)
	require.NoError(t, err)
	assert.Equal(t, iam.CertThumbprintS256(enrolled), mtlsApp.MTLSCertThumbprint,
		"the mTLS application must stay pinned to the enrolled certificate")

	// The principal is the complete record it was: the binding to the
	// enrolled key with that certificate's expiry, its roles, methods and
	// lifecycle.
	after, err := svc.identityStore.GetUserByUsername(tctx, "acme", "agent05")
	require.NoError(t, err)
	// Storage stamps every write; the restored record is otherwise the same.
	stamped := *after
	stamped.Updated = before.Updated
	afterJSON, err := json.Marshal(&stamped)
	require.NoError(t, err)
	assert.JSONEq(t, string(beforeJSON), string(afterJSON), "the certificate principal must be restored whole")
	require.Len(t, after.CertBindings, 1)
	assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(enrolled), after.CertBindings[0].Thumbprint)
	assert.True(t, enrolled.NotAfter.Equal(after.CertBindings[0].NotAfter),
		"the binding keeps the enrolled certificate's expiry")

	// And the node enrols again with the certificate it holds.
	registrar.fail(nil)
	w = enrolWithCert(srv, "agent05", enrolled)
	require.Equal(t, http.StatusCreated, w.Code, "body=%s", w.Body.String())
}

// TestAgentRegistrarRefusal covers the classifier's whole vocabulary: the two
// refusals it names and the operational failures it must not claim.
func TestAgentRegistrarRefusal(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		err        error
		wantStatus int
		wantCode   string
		wantRefuse bool
	}{
		"principal mismatch": {
			err:        &orchestration.FleetNodePrincipalMismatchError{TenantID: "t", NodeID: "a"},
			wantStatus: http.StatusConflict,
			wantCode:   "agent_id_conflict",
			wantRefuse: true,
		},
		"certificate name taken": {
			err:        &orchestration.FleetNodeNameTakenError{TenantID: "t", NodeID: "a", Name: "n", Holder: orchestration.FleetNodeNameHolderControlPlane},
			wantStatus: http.StatusConflict,
			wantCode:   "agent_name_conflict",
			wantRefuse: true,
		},
		"disabled agent": {
			err:        &orchestration.FleetNodeDisabledError{TenantID: "t", NodeID: "a"},
			wantStatus: http.StatusForbidden,
			wantCode:   "agent_disabled",
			wantRefuse: true,
		},
		"already exists is no longer terminal": {
			err: &orchestration.FleetNodeAlreadyExistsError{NodeID: "a"},
		},
		"store failure": {
			err: &orchestration.FleetRegistryError{Sentinel: orchestration.ErrFleetRegistryRequired},
		},
		"no error": {},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			status, code, refused := fleetRegistrarRefusal(tt.err)
			assert.Equal(t, tt.wantRefuse, refused)
			assert.Equal(t, tt.wantStatus, status)
			assert.Equal(t, tt.wantCode, code)
		})
	}
}

// TestMergeRegisterMetadata_RecordsThePrincipalAndItsKey pins what the refresh
// guard reads. The CommonName is the record's owner; the SPKI thumbprint is
// the canonical mTLS identifier #674 binds onto the enrolled user, recorded so
// an operator can see which key a record is currently bound to.
func TestMergeRegisterMetadata_RecordsThePrincipalAndItsKey(t *testing.T) {
	t.Parallel()

	cert := agentOAuthSignedPeerCert(t, "acme", "agent01")
	meta := mergeRegisterMetadata(&fleetEnrollRequest{Hostname: "agent01"}, cert)

	assert.Equal(t, "agent01", meta[orchestration.FleetNodePrincipalMetadataKey])
	assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(cert), meta[orchestration.FleetNodePrincipalKeyMetadataKey])
	assert.NotEmpty(t, meta[orchestration.FleetNodePrincipalKeyMetadataKey])
}

// TestMergeRegisterMetadata_NoCertificateNamesNoPrincipal fails closed: a
// registration with no certificate names no owner, and a record naming no
// owner is refreshable by nobody.
func TestMergeRegisterMetadata_NoCertificateNamesNoPrincipal(t *testing.T) {
	t.Parallel()

	meta := mergeRegisterMetadata(&fleetEnrollRequest{Hostname: "agent01"}, nil)

	assert.NotContains(t, meta, orchestration.FleetNodePrincipalMetadataKey)
	assert.NotContains(t, meta, orchestration.FleetNodePrincipalKeyMetadataKey)
}
