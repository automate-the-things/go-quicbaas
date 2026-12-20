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
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordedFleetNodeCerts stands in for the fleet node registry the CA's sign
// path records into: the tests' CA fixtures record every fleet node
// certificate they sign here, keyed by tenant and SPKI thumbprint.
var recordedFleetNodeCerts sync.Map

func fleetNodeCertRecordKey(tenantID string, cert *x509.Certificate) string {
	return tenantID + "|" + qrdbsdk.ComputeSPKIThumbprint(cert)
}

// recordTestFleetNodeCert records cert as a fleet node certificate of
// tenantID, as the CA sign path does when it signs one.
func recordTestFleetNodeCert(tenantID string, cert *x509.Certificate) {
	recordedFleetNodeCerts.Store(fleetNodeCertRecordKey(tenantID, cert), struct{}{})
}

// fleetNodeCertRecords implements fleetNodeCertRegistry over
// recordedFleetNodeCerts. The tests' fake registrars embed it; on its own it is
// a registrar that records certificates and registers no node.
type fleetNodeCertRecords struct{}

func (fleetNodeCertRecords) RecordFleetNodeCert(_ context.Context, tenantID string, cert *x509.Certificate) error {
	recordTestFleetNodeCert(tenantID, cert)
	return nil
}

func (fleetNodeCertRecords) FleetNodeCertRecorded(_ context.Context, tenantID string, cert *x509.Certificate) (bool, error) {
	_, ok := recordedFleetNodeCerts.Load(fleetNodeCertRecordKey(tenantID, cert))
	return ok, nil
}

// failingFleetNodeCertRecords is a certificate registry whose lookups fail.
type failingFleetNodeCertRecords struct{ fleetNodeCertRecords }

func (failingFleetNodeCertRecords) FleetNodeCertRecorded(context.Context, string, *x509.Certificate) (bool, error) {
	return false, errors.New("injected lookup failure")
}

// unrecordedFleetNodeCert signs a fleet node certificate for tenantID that the
// CA sign path never recorded: a service certificate of the tenant with the
// fleet node usages, which is not a fleet node's.
func unrecordedFleetNodeCert(t *testing.T, tenantID, cn string) *x509.Certificate {
	t.Helper()
	cert := caSignedFleetNodeCert(t, tenantID, xkmssdk.TrustedCASubject{CommonName: cn, Organization: tenantID})
	recordedFleetNodeCerts.Delete(fleetNodeCertRecordKey(tenantID, cert))
	return cert
}

func TestHandleFleetEnroll_RefusesAServiceCertificateTheCADidNotRecord(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	cert := unrecordedFleetNodeCert(t, "acme", "agent01")

	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))

	assert.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "invalid_client")
}

func TestHandleFleetEnroll_RefusesACertificateRecordedForAnotherTenant(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	cert := unrecordedFleetNodeCert(t, "acme", "agent01")
	recordTestFleetNodeCert("other", cert)

	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))

	assert.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
}

func TestHandleFleetEnroll_RefusesWithoutACertificateRegistry(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	srv.SetFleetRegistrar(nil)
	cert := agentRegisterTestPeerCert(t, "acme", "agent01")

	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))

	assert.Equal(t, http.StatusUnauthorized, w.Code, "no registry to check the certificate against must refuse")
}

func TestHandleFleetEnroll_LookupFailureIs503(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	srv.SetFleetRegistrar(failingFleetNodeCertRecords{})
	cert := agentRegisterTestPeerCert(t, "acme", "agent01")

	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
}

func TestHandleFleetEnroll_RefusesAUserCertificate(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	cert := caSignedFleetNodeCertOfKind(t, "acme", xkmssdk.TrustedCASubject{CommonName: "agent01", Organization: "acme"}, qrdbsdk.SpiffeKindUser)
	recordTestFleetNodeCert("acme", cert)

	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, agentRegisterReq(t, `{"tenant_id":"acme"}`, cert))

	assert.Equal(t, http.StatusUnauthorized, w.Code, "a user certificate is not a fleet node's, recorded or not")
}

func TestRecordFleetNodeCert_RecordsThroughTheRegistrar(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	cert := unrecordedFleetNodeCert(t, "acme", "agent02")

	require.NoError(t, srv.recordFleetNodeCert(context.Background(), "acme", cert))
	found, err := fleetNodeCertRecords{}.FleetNodeCertRecorded(context.Background(), "acme", cert)
	require.NoError(t, err)
	assert.True(t, found)
}

func TestRecordFleetNodeCert_RefusesWithoutARegistry(t *testing.T) {
	srv := newFleetEnrollTestServer(t, "")
	srv.SetFleetRegistrar(&struct{}{})

	err := srv.recordFleetNodeCert(context.Background(), "acme", unrecordedFleetNodeCert(t, "acme", "agent03"))
	assert.ErrorIs(t, err, errNoFleetNodeCertRegistry)
}

func TestValidateRecoveryPeerCert_RefusesAUserCertificate(t *testing.T) {
	cert := caSignedFleetNodeCertOfKind(t, "acme", xkmssdk.TrustedCASubject{CommonName: "agent01"}, qrdbsdk.SpiffeKindUser)
	_, err := validateRecoveryPeerCert(cert)
	assert.ErrorIs(t, err, ErrHeartbeatRecoverInvalidPeerOU)
}
