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
	"math/big"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// reservingRegistrar refuses every name reservation with reserveErr and
// counts the reservations and registrations it was asked for.
type reservingRegistrar struct {
	reserveErr    error
	reservations  int
	registrations int
}

// ReserveFleetNodeNames implements fleetNameReserver.
func (r *reservingRegistrar) ReserveFleetNodeNames(_ context.Context, _ *iam.FleetRegistrarRequest) error {
	r.reservations++
	return r.reserveErr
}

// RegisterFleetNode implements iam.FleetRegistrar.
func (r *reservingRegistrar) RegisterFleetNode(_ context.Context, _ *iam.FleetRegistrarRequest) error {
	r.registrations++
	return nil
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
	require.Equal(t, http.StatusConflict, w.Code, "register body: %s", w.Body.String())
	require.Contains(t, w.Body.String(), "agent_name_conflict")
	require.Equal(t, 1, registrar.reservations)
	require.Zero(t, registrar.registrations, "a refused enrolment must not reach the registration")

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
