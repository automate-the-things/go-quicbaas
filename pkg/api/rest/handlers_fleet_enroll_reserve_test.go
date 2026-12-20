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

// handlers_fleet_enroll_reserve_test.go covers the enrolment's name
// reservation, made before any IAM write, and the cert_ metadata keys only
// the certificate fills.

package rest

import (
	"context"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// reservingRegistrar refuses every name reservation with reserveErr and
// every registration with registerErr, and counts the reservations,
// releases and registrations it was asked for.
type reservingRegistrar struct {
	fleetNodeCertRecords
	reserveErr    error
	registerErr   error
	reservations  int
	releases      int
	registrations int
}

// ReserveFleetNodeNames implements fleetNameReserver.
func (r *reservingRegistrar) ReserveFleetNodeNames(_ context.Context, _ *iam.FleetRegistrarRequest) (func(context.Context) error, error) {
	r.reservations++
	if r.reserveErr != nil {
		return nil, r.reserveErr
	}
	return func(context.Context) error {
		r.releases++
		return nil
	}, nil
}

// RegisterFleetNode implements iam.FleetRegistrar.
func (r *reservingRegistrar) RegisterFleetNode(_ context.Context, _ *iam.FleetRegistrarRequest) error {
	r.registrations++
	return r.registerErr
}

// requireNothingEnrolled asserts the enrolment left no application, mTLS
// client, certificate identity or grant in the tenant.
func requireNothingEnrolled(t *testing.T, f *agentOAuthFixture) {
	t.Helper()
	ctx := context.Background()
	apps, err := f.storage.ListApps(ctx, agentOAuthTestTenant, iam.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, apps, "a refused enrolment must create no application or mTLS client")

	users, err := f.identity.ListUsers(ctx, agentOAuthTestTenant, iam.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, users, "a refused enrolment must enroll or re-pin no certificate identity")

	_, err = f.identity.GetRole(ctx, agentOAuthTestTenant, iam.FleetRuntimeRoleID(agentOAuthTestTenant))
	require.Error(t, err, "a refused enrolment must confer no grant")
}

// TestHandleFleetEnroll_UncheckedReservationWritesNothing enrols a node while
// the name reservation can not be checked. The enrolment is refused and
// writes nothing.
func TestHandleFleetEnroll_UncheckedReservationWritesNothing(t *testing.T) {
	f := newAgentOAuthFixture(t)
	registrar := &reservingRegistrar{reserveErr: errors.New("reservation store unavailable")}
	f.server.SetFleetRegistrar(registrar)

	cert := agentSPIFFEPeerCert(t, agentOAuthTestTenant, agentOAuthTestTenant, "agent-agent-07")
	w := f.postRegister(t, cert)
	// 3433 open question 7
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "register body: %s", w.Body.String())
	require.Equal(t, 1, registrar.reservations)
	require.Zero(t, registrar.registrations, "a refused enrolment must not reach the registration")
	requireNothingEnrolled(t, f)
}

// TestHandleFleetEnroll_FailureAfterReservationReleasesNames enrols a node
// whose registration is refused after its names were reserved. The names
// the enrolment reserved are released; a successful enrolment keeps them.
func TestHandleFleetEnroll_FailureAfterReservationReleasesNames(t *testing.T) {
	f := newAgentOAuthFixture(t)
	registrar := &reservingRegistrar{
		registerErr: &orchestration.FleetNodeNameTakenError{
			TenantID: agentOAuthTestTenant,
			NodeID:   "agent-agent-08",
			Name:     "shared.fleet.test",
			Holder:   "agent-agent-04",
		},
	}
	f.server.SetFleetRegistrar(registrar)

	cert := agentSPIFFEPeerCert(t, agentOAuthTestTenant, agentOAuthTestTenant, "agent-agent-08")
	w := f.postRegister(t, cert)
	// 3433 open question 7
	require.Equal(t, http.StatusConflict, w.Code, "register body: %s", w.Body.String())
	require.Equal(t, 1, registrar.reservations)
	require.Equal(t, 1, registrar.registrations)
	require.Equal(t, 1, registrar.releases, "a failed enrolment must release the names it reserved")

	registrar.registerErr = nil
	w = f.postRegister(t, cert)
	require.Equal(t, http.StatusCreated, w.Code, "register body: %s", w.Body.String())
	require.Equal(t, 1, registrar.releases, "a successful enrolment keeps the names it reserved")
}

// TestHandleFleetEnroll_TakenNameWritesNothing enrols a node whose
// certificate names a name another node holds. The enrolment answers 409 and
// leaves no application, grant, client or certificate identity behind.
func TestHandleFleetEnroll_TakenNameWritesNothing(t *testing.T) {
	f := newAgentOAuthFixture(t)
	registrar := &reservingRegistrar{
		reserveErr: &orchestration.FleetNodeNameTakenError{
			TenantID: agentOAuthTestTenant,
			NodeID:   "agent-agent-05",
			Name:     "shared.fleet.test",
			Holder:   "agent-agent-04",
		},
	}
	f.server.SetFleetRegistrar(registrar)

	cert := agentSPIFFEPeerCert(t, agentOAuthTestTenant, agentOAuthTestTenant, "agent-agent-05")
	w := f.postRegister(t, cert)
	// 3433 open question 7
	require.Equal(t, http.StatusConflict, w.Code, "register body: %s", w.Body.String())
	require.Contains(t, w.Body.String(), "agent_name_conflict")
	require.Equal(t, 1, registrar.reservations)
	require.Zero(t, registrar.registrations, "a refused enrolment must not reach the registration")
	requireNothingEnrolled(t, f)
}

// TestMergeRegisterMetadata_DropsBodyCertKeys sets every cert_ key in the
// request body. The certificate fills the keys it has a value for, and a key
// it has none for (no alt names here) stays absent.
func TestMergeRegisterMetadata_DropsBodyCertKeys(t *testing.T) {
	t.Parallel()

	cert := &x509.Certificate{
		SerialNumber: big.NewInt(0x2a),
		Subject:      pkix.Name{CommonName: "agent-agent-06"},
	}
	req := &fleetEnrollRequest{
		Metadata: map[string]string{
			orchestration.FleetNodePrincipalMetadataKey:    "forged-principal",
			orchestration.FleetNodePrincipalKeyMetadataKey: "forged-key",
			orchestration.FleetNodeCertNamesMetadataKey:    "forged.fleet.test",
			"cert_serial": "ffff",
			"cert_other":  "forged",
			"gpu":         "a100",
		},
	}

	out := mergeRegisterMetadata(req, cert)

	assert.Equal(t, "agent-agent-06", out[orchestration.FleetNodePrincipalMetadataKey])
	assert.NotEqual(t, "forged-key", out[orchestration.FleetNodePrincipalKeyMetadataKey])
	assert.Equal(t, "2a", out["cert_serial"])
	assert.NotContains(t, out, orchestration.FleetNodeCertNamesMetadataKey,
		"a certificate without alt names leaves cert_names unset")
	assert.NotContains(t, out, "cert_other")
	assert.Equal(t, "a100", out["gpu"], "other body keys are kept")

	bare := mergeRegisterMetadata(req, nil)
	for key := range bare {
		assert.NotRegexp(t, "^cert_", key, "without a certificate no cert_ key is set")
	}
}
