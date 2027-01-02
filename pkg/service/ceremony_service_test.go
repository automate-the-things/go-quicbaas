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

package service_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// Mock transport.CeremonyClient for unit testing the CeremonyService facade.
// =============================================================================

type ceremonyBackendError struct{}

func (e *ceremonyBackendError) Error() string { return "ceremony backend failure" }

var errCeremonyBackend = &ceremonyBackendError{}

// mockCeremonyClient implements transport.CeremonyClient. Each method captures
// the request (so tests can assert mapping) and returns the configured
// response/error.
type mockCeremonyClient struct {
	initReq     *transport.CeremonyInitializeRequest
	initResp    *transport.CeremonyInitializeResponse
	initErr     error
	statusResp  *transport.CeremonyStatusResponse
	statusErr   error
	signCSRResp *transport.SignCSRInitResponse
	signCSRErr  error
}

func (m *mockCeremonyClient) CeremonyInitialize(_ context.Context, req *transport.CeremonyInitializeRequest) (*transport.CeremonyInitializeResponse, error) {
	m.initReq = req
	return m.initResp, m.initErr
}

func (m *mockCeremonyClient) CeremonyStatus(_ context.Context) (*transport.CeremonyStatusResponse, error) {
	return m.statusResp, m.statusErr
}

func (m *mockCeremonyClient) CeremonySignCSR(_ context.Context, _ *transport.SignCSRInitRequest) (*transport.SignCSRInitResponse, error) {
	return m.signCSRResp, m.signCSRErr
}

var _ transport.CeremonyClient = (*mockCeremonyClient)(nil)

// =============================================================================
// Missing-client guard
// =============================================================================

func TestCeremonyService_NilClient_ReturnsMissingError(t *testing.T) {
	svc := service.NewCeremonyService(nil)
	ctx := context.Background()

	var missing *service.CeremonyServiceMissingError
	assertMissing := func(err error) {
		t.Helper()
		require.Error(t, err)
		assert.ErrorAs(t, err, &missing)
		assert.Equal(t, "ceremony service not configured", err.Error())
	}

	_, err := svc.CeremonyInitialize(ctx, &service.CeremonyInitRequest{})
	assertMissing(err)

	_, err = svc.CeremonyStatus(ctx)
	assertMissing(err)

	_, err = svc.CeremonySignCSR(ctx, "officer", "pin", "csr", "role")
	assertMissing(err)
}

// =============================================================================
// CeremonyInitialize
// =============================================================================

func TestCeremonyService_CeremonyInitialize_Success(t *testing.T) {
	mc := &mockCeremonyClient{
		initResp: &transport.CeremonyInitializeResponse{
			SPKIPin:    "pin-base64",
			CACertPEM:  "CA",
			TLSCertPEM: "TLS",
			State:      "complete",
			ShareCount: 3,
		},
	}
	svc := service.NewCeremonyService(mc)

	req := &service.CeremonyInitRequest{
		SOPin:     "so-pin",
		UserPin:   "user-pin",
		Threshold: 2,
		Officers: []service.CeremonyOfficer{
			{Username: "alice", CSRPEM: "csr-a"},
			{Username: "bob", CSRPEM: "csr-b"},
		},
		Hostname: "host.example",
		SANs:     []string{"alt.example"},
	}

	info, err := svc.CeremonyInitialize(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, "pin-base64", info.SPKIPin)
	assert.Equal(t, []byte("CA"), info.CACertPEM)
	assert.Equal(t, []byte("TLS"), info.TLSCertPEM)
	assert.Equal(t, "complete", info.State)
	assert.Equal(t, 3, info.ShareCount)

	// Verify the officer slice and scalar fields were mapped onto the
	// transport request.
	require.NotNil(t, mc.initReq)
	assert.Equal(t, transport.Secret("so-pin"), mc.initReq.SOPin)
	assert.Equal(t, 2, mc.initReq.Threshold)
	require.Len(t, mc.initReq.Officers, 2)
	assert.Equal(t, "alice", mc.initReq.Officers[0].Username)
	assert.Equal(t, "csr-b", mc.initReq.Officers[1].CSRPEM)
	assert.Equal(t, []string{"alt.example"}, mc.initReq.SANs)
}

func TestCeremonyService_CeremonyInitialize_NilRequestDefaulted(t *testing.T) {
	mc := &mockCeremonyClient{
		initResp: &transport.CeremonyInitializeResponse{State: "started"},
	}
	svc := service.NewCeremonyService(mc)

	// A nil request must be replaced with a zero-value request rather than
	// panicking.
	info, err := svc.CeremonyInitialize(context.Background(), nil)
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, "started", info.State)
	require.NotNil(t, mc.initReq)
	assert.Empty(t, mc.initReq.Officers)
}

func TestCeremonyService_CeremonyInitialize_Error(t *testing.T) {
	mc := &mockCeremonyClient{initErr: errCeremonyBackend}
	svc := service.NewCeremonyService(mc)

	info, err := svc.CeremonyInitialize(context.Background(), &service.CeremonyInitRequest{})
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errCeremonyBackend)
}

// =============================================================================
// CeremonyStatus
// =============================================================================

func TestCeremonyService_CeremonyStatus_Success(t *testing.T) {
	mc := &mockCeremonyClient{
		statusResp: &transport.CeremonyStatusResponse{State: "in_progress", SPKIPin: "pin"},
	}
	svc := service.NewCeremonyService(mc)

	info, err := svc.CeremonyStatus(context.Background())
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, "in_progress", info.State)
	assert.Equal(t, "pin", info.SPKIPin)
}

func TestCeremonyService_CeremonyStatus_Error(t *testing.T) {
	mc := &mockCeremonyClient{statusErr: errCeremonyBackend}
	svc := service.NewCeremonyService(mc)

	info, err := svc.CeremonyStatus(context.Background())
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errCeremonyBackend)
}

// =============================================================================
// CeremonyBeginClaimCert
// =============================================================================

// =============================================================================
// CeremonyCompleteClaimCert
// =============================================================================

// =============================================================================
// CeremonyBeginClaimShare
// =============================================================================

// =============================================================================
// CeremonyCompleteClaimShare
// =============================================================================

// =============================================================================
// CeremonySignCSR
// =============================================================================

func TestCeremonyService_CeremonySignCSR_Success(t *testing.T) {
	mc := &mockCeremonyClient{
		signCSRResp: &transport.SignCSRInitResponse{CertPEM: "SIGNED"},
	}
	svc := service.NewCeremonyService(mc)

	res, err := svc.CeremonySignCSR(context.Background(), "officer", "pin", "csr", "role")
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, []byte("SIGNED"), res.CertPEM)
}

func TestCeremonyService_CeremonySignCSR_Error(t *testing.T) {
	mc := &mockCeremonyClient{signCSRErr: errCeremonyBackend}
	svc := service.NewCeremonyService(mc)

	res, err := svc.CeremonySignCSR(context.Background(), "officer", "pin", "csr", "role")
	require.Error(t, err)
	assert.Nil(t, res)
	assert.ErrorIs(t, err, errCeremonyBackend)
}

// =============================================================================
// CeremonyEnrollExternalOfficer
// =============================================================================
