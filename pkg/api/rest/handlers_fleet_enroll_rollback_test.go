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
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// hookRegistrar runs hook in place of the fleet registry's commit, so a test
// can act between the enrolment's credential writes and its refusal.
type hookRegistrar struct {
	fleetNodeCertRecords
	hook func() error
}

// RegisterFleetNode implements iam.FleetRegistrar.
func (h *hookRegistrar) RegisterFleetNode(_ context.Context, _ *iam.FleetRegistrarRequest) error {
	if h.hook == nil {
		return nil
	}
	return h.hook()
}

func retryableRegistryFault() error {
	return &orchestration.FleetRegistryError{
		Sentinel: orchestration.ErrFleetRegistryRequired,
		Message:  "store is down",
	}
}

// A refused FIRST enrolment leaves no principal behind: the one the request
// created holds the fleet runtime role and could authenticate.
func TestHandleAgentRegister_RefusedFirstEnrolmentRemovesItsPrincipal(t *testing.T) {
	ctx := context.Background()
	srv := newFleetEnrollTestServer(t, "https://ingest.example:19090")
	srv.SetFleetRegistrar(&hookRegistrar{hook: retryableRegistryFault})
	svc, ok := srv.service.(*agentRegisterTestService)
	require.True(t, ok)

	peer := agentOAuthSignedPeerCert(t, "acme", "agent06")
	w := enrolWithCert(srv, "agent06", peer)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())

	_, err := svc.identityStore.GetUserByUsername(tenantctx.WithTenant(ctx, "acme"), "acme", "agent06")
	require.Error(t, err)
	assert.True(t, dberrors.IsNotFound(err), "the principal the refused enrolment created must be removed: %v", err)

	_, err = svc.appStorage.GetApp(ctx, iam.FleetNodeClientID("acme", "agent06"))
	assert.True(t, dberrors.IsNotFound(err), "the OAuth2 application must be removed: %v", err)
	_, err = svc.appStorage.GetApp(ctx, iam.FleetNodeAppName("acme", "agent06")+"-mtls")
	assert.True(t, dberrors.IsNotFound(err), "the mTLS application must be removed: %v", err)
}

// enrolInOAuthFixture drives one enrolment against the barrier-tenant fixture
// and returns the recorder, whatever its status.
func enrolInOAuthFixture(f *agentOAuthFixture, peer *x509.Certificate) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{
		"tenant_id": agentOAuthTestTenant,
		"hostname":  "burnin-node",
		"bind_addr": "0.0.0.0:19091",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/enroll", strings.NewReader(string(body)))
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{peer}}
	w := httptest.NewRecorder()
	f.server.HandleFleetEnroll(w, req)
	return w
}

// The snapshot and the restore of a refused re-enrolment read and write the
// barrier-isolated tenant's own store: a lookup in the shared store would
// record the pin as absent, and the restore would leave the refused
// certificate pinned.
func TestHandleAgentRegister_RefusedReEnrolmentRestoresThePinInABarrierTenant(t *testing.T) {
	f := newAgentOAuthFixture(t)
	registrar := &switchableRegistrar{}
	f.server.SetFleetRegistrar(registrar)

	enrolled := agentOAuthSignedPeerCert(t, agentOAuthTestTenant, "agent-gpu-02")
	renewed := agentOAuthSignedPeerCert(t, agentOAuthTestTenant, "agent-gpu-02")
	require.NotEqual(t, iam.CertThumbprintS256(enrolled), iam.CertThumbprintS256(renewed))

	first := f.registerWithCert(t, enrolled)
	require.NotEmpty(t, first.MTLSClientID)

	registrar.fail(retryableRegistryFault())
	w := enrolInOAuthFixture(f, renewed)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())

	ctx := loginContextWithTenant(context.Background(), agentOAuthTestTenant)
	app, err := f.storage.GetAppByTenant(ctx, agentOAuthTestTenant, first.MTLSClientID)
	require.NoError(t, err, "the restore must not delete the tenant's mTLS application")
	assert.Equal(t, iam.CertThumbprintS256(enrolled), app.MTLSCertThumbprint,
		"the tenant's mTLS application must be pinned to the enrolled certificate again")

	oauth, err := f.storage.GetAppByTenant(ctx, agentOAuthTestTenant, first.ClientID)
	require.NoError(t, err)
	valid, err := f.storage.ValidateClientSecret(ctx, oauth.ClientID, first.ClientSecret)
	require.NoError(t, err)
	assert.True(t, valid, "the secret the node enrolled with must still validate")
}

// A failed enrolment's compensation undoes only its own writes: credentials
// another enrolment of the same node committed meanwhile (on another
// control-plane instance) are that enrolment's and stay.
func TestHandleAgentRegister_FailedEnrolmentKeepsAConcurrentWinnersCredentials(t *testing.T) {
	ctx := context.Background()
	srv := newFleetEnrollTestServer(t, "https://ingest.example:19090")
	registrar := &hookRegistrar{}
	srv.SetFleetRegistrar(registrar)
	svc, ok := srv.service.(*agentRegisterTestService)
	require.True(t, ok)
	tctx := tenantctx.WithTenant(ctx, "acme")

	enrolled := agentOAuthSignedPeerCert(t, "acme", "agent07")
	w := enrolWithCert(srv, "agent07", enrolled)
	require.Equal(t, http.StatusCreated, w.Code, "body=%s", w.Body.String())
	var resp fleetEnrollResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	loser := agentOAuthSignedPeerCert(t, "acme", "agent07")
	winner := agentOAuthSignedPeerCert(t, "acme", "agent07")
	var winnerSecret string
	registrar.hook = func() error {
		// The winning enrolment commits its own credentials after this one
		// wrote its, then this one's registry commit fails.
		app, err := svc.appManager.RegisterAgentApp(tctx, "acme", "agent07", iam.RegisterAppOptions{
			Name:           iam.FleetNodeAppName("acme", "agent07"),
			GrantTypes:     []string{iam.GrantTypeClientCredentials},
			ResponseTypes:  []string{},
			ResourcePrefix: "agent-runtime",
			Scopes:         iam.FleetRuntimeGrant(),
		})
		require.NoError(t, err)
		winnerSecret = app.ClientSecret
		mtls, err := svc.appStorage.GetApp(ctx, resp.MTLSClientID)
		require.NoError(t, err)
		repinned := *mtls
		repinned.MTLSCertThumbprint = iam.CertThumbprintS256(winner)
		require.NoError(t, svc.appStorage.UpdateApp(ctx, &repinned))
		_, err = svc.identityStore.EnrollFleetNodeCertIdentity(tctx, "acme", iam.FleetNodeCertIdentityOptions{
			Certificate: winner,
			DisplayName: "agent07",
			Permissions: iam.FleetRuntimeGrant(),
		})
		require.NoError(t, err)
		return retryableRegistryFault()
	}
	w = enrolWithCert(srv, "agent07", loser)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())

	valid, err := svc.appManager.ValidateClientCredentials(ctx, resp.ClientID, winnerSecret)
	require.NoError(t, err)
	assert.True(t, valid, "the winner's secret must still obtain a token")

	mtls, err := svc.appStorage.GetApp(ctx, resp.MTLSClientID)
	require.NoError(t, err)
	assert.Equal(t, iam.CertThumbprintS256(winner), mtls.MTLSCertThumbprint, "the winner's pin must stay")

	user, err := svc.identityStore.GetUserByUsername(tctx, "acme", "agent07")
	require.NoError(t, err)
	require.Len(t, user.CertBindings, 1)
	assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(winner), user.CertBindings[0].Thumbprint,
		"the principal must stay bound to the winner's key")
}

// The in-process enrolment lock serializes one identity and frees its entry.
func TestLockFleetNodeEnrolment_SerializesOneIdentity(t *testing.T) {
	release := lockFleetNodeEnrolment("acme", "node-a")
	acquired := make(chan struct{})
	released := make(chan struct{})
	go func() {
		r := lockFleetNodeEnrolment("acme", "node-a")
		close(acquired)
		r()
		close(released)
	}()
	other := lockFleetNodeEnrolment("acme", "node-b")
	other()
	select {
	case <-acquired:
		t.Fatal("a second enrolment of the same identity must wait")
	default:
	}
	release()
	<-acquired
	// The table is inspected only once the second holder has released.
	<-released
	fleetEnrolmentLocks.mu.Lock()
	defer fleetEnrolmentLocks.mu.Unlock()
	assert.Empty(t, fleetEnrolmentLocks.locks)
}
