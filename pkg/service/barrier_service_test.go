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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// Mock transport.BarrierClient for unit testing the BarrierService facade.
// =============================================================================

// errBarrierBackend is a typed sentinel error returned by the mock client to
// exercise the error-propagation branches of the BarrierService facade.
type barrierBackendError struct{}

func (e *barrierBackendError) Error() string { return "barrier backend failure" }

var errBarrierBackend = &barrierBackendError{}

// mockBarrierClient implements transport.BarrierClient. Each method returns the
// configured response/error, allowing tests to drive both happy and error
// paths through the facade without a live qrdb transport.
type mockBarrierClient struct {
	statusResp     *transport.BarrierStatusResponse
	statusErr      error
	initErr        error
	unsealErr      error
	sealErr        error
	sealCalls      int
	initShamirResp *transport.BarrierInitializeShamirResponse
	initShamirErr  error
	recoveryResp   *transport.BarrierRecoveryKeysResponse
	recoveryErr    error
	delRecoveryErr error
	hasRecResp     *transport.BarrierHasRecoveryKeysResponse
	hasRecErr      error

	// requests received, for the forwarding assertions
	gotInit       *transport.BarrierInitializeRequest
	gotInitShamir *transport.BarrierInitializeShamirRequest
	gotRecovery   *transport.BarrierGenerateRecoveryKeysRequest
}

func (m *mockBarrierClient) BarrierInitialize(_ context.Context, req *transport.BarrierInitializeRequest) error {
	m.gotInit = req
	return m.initErr
}

func (m *mockBarrierClient) BarrierUnseal(_ context.Context, _ *transport.BarrierUnsealRequest) error {
	return m.unsealErr
}

func (m *mockBarrierClient) BarrierSeal(_ context.Context) error {
	m.sealCalls++
	return m.sealErr
}

func (m *mockBarrierClient) BarrierStatus(_ context.Context) (*transport.BarrierStatusResponse, error) {
	return m.statusResp, m.statusErr
}

func (m *mockBarrierClient) BarrierEnableEncryption(_ context.Context, _ *transport.BarrierEnableEncryptionRequest) (*transport.BarrierEnableEncryptionResponse, error) {
	return &transport.BarrierEnableEncryptionResponse{Status: "migration_started"}, nil
}

func (m *mockBarrierClient) BarrierInitializeShamir(_ context.Context, req *transport.BarrierInitializeShamirRequest) (*transport.BarrierInitializeShamirResponse, error) {
	m.gotInitShamir = req
	return m.initShamirResp, m.initShamirErr
}

func (m *mockBarrierClient) BarrierGenerateRecoveryKeys(_ context.Context, req *transport.BarrierGenerateRecoveryKeysRequest) (*transport.BarrierRecoveryKeysResponse, error) {
	m.gotRecovery = req
	return m.recoveryResp, m.recoveryErr
}

func (m *mockBarrierClient) BarrierDeleteRecoveryKeys(_ context.Context) error {
	return m.delRecoveryErr
}

func (m *mockBarrierClient) BarrierHasRecoveryKeys(_ context.Context) (*transport.BarrierHasRecoveryKeysResponse, error) {
	return m.hasRecResp, m.hasRecErr
}

func (m *mockBarrierClient) BarrierChangePassphrase(context.Context, *transport.BarrierChangePassphraseRequest) error {
	return errors.New("BarrierChangePassphrase not expected")
}

func (m *mockBarrierClient) BarrierClusterUnseal(context.Context) (*transport.ClusterSeal, error) {
	return nil, errors.New("BarrierClusterUnseal not expected")
}

func (m *mockBarrierClient) BarrierQuorumBegin(context.Context, *transport.QuorumBeginRequest) (*transport.QuorumChallenge, error) {
	return nil, errors.New("BarrierQuorumBegin not expected")
}

func (m *mockBarrierClient) BarrierQuorumSubmit(context.Context, *transport.QuorumSubmitRequest) (*transport.QuorumOutcome, error) {
	return nil, errors.New("BarrierQuorumSubmit not expected")
}

func (m *mockBarrierClient) BarrierRekeyStart(context.Context, *transport.RekeyStartRequest) (*transport.QuorumRound, error) {
	return nil, errors.New("BarrierRekeyStart not expected")
}

func (m *mockBarrierClient) BarrierOfficerRevoke(context.Context, *transport.OfficerRevokeRequest) (*transport.QuorumRound, error) {
	return nil, errors.New("BarrierOfficerRevoke not expected")
}

// Officer enrollment and share-claim methods are unused by the facade; they
// satisfy the share-free transport.BarrierClient contract.

func (m *mockBarrierClient) OfficerRegister(_ context.Context, _ *transport.OfficerRegisterRequest) (*transport.OfficerRegisterResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) OfficerList(_ context.Context) ([]*transport.OfficerStatus, error) {
	return nil, nil
}

func (m *mockBarrierClient) ShareClaimBegin(_ context.Context, _ *transport.ShareClaimBeginRequest) (*transport.ShareClaimBeginResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) ShareClaimComplete(_ context.Context, _ *transport.ShareClaimCompleteRequest) (*transport.ShareClaimCompleteResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) RecoveryOfficerRegister(_ context.Context, _ *transport.OfficerRegisterRequest) (*transport.OfficerRegisterResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) RecoveryShareClaimBegin(_ context.Context, _ *transport.ShareClaimBeginRequest) (*transport.ShareClaimBeginResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) RecoveryShareClaimComplete(_ context.Context, _ *transport.ShareClaimCompleteRequest) (*transport.ShareClaimCompleteResponse, error) {
	return nil, nil
}

// Compile-time check that the mock satisfies the qrdb BarrierClient contract.
var _ transport.BarrierClient = (*mockBarrierClient)(nil)

// =============================================================================
// Missing-client guard: every facade method must short-circuit with
// BarrierServiceMissingError when constructed with a nil client.
// =============================================================================

func TestBarrierService_NilClient_ReturnsMissingError(t *testing.T) {
	svc := service.NewBarrierService(nil)
	ctx := context.Background()

	var missing *service.BarrierServiceMissingError
	assertMissing := func(err error) {
		t.Helper()
		require.Error(t, err)
		assert.ErrorAs(t, err, &missing)
		assert.Equal(t, "barrier service not configured", err.Error())
	}

	_, err := svc.BarrierStatus(ctx)
	assertMissing(err)

	assertMissing(svc.BarrierUnseal(ctx, []byte("secret")))
	assertMissing(svc.BarrierSeal(ctx, &service.BarrierSealRequest{}))

	_, err = svc.BarrierGenerateRecoveryKeys(ctx, &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2})
	assertMissing(err)

	assertMissing(svc.BarrierDeleteRecoveryKeys(ctx))

	_, err = svc.BarrierHasRecoveryKeys(ctx)
	assertMissing(err)
}

// =============================================================================
// BarrierStatus
// =============================================================================

func TestBarrierService_BarrierStatus_Success(t *testing.T) {
	initAt := "2026-05-29T10:00:00Z"
	mc := &mockBarrierClient{
		statusResp: &transport.BarrierStatusResponse{
			Sealed:         true,
			Strategy:       "shamir",
			HardwareBacked: true,
			InitializedAt:  initAt,
		},
	}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierStatus(context.Background())
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.True(t, info.Sealed)
	assert.Equal(t, "shamir", info.Strategy)
	assert.True(t, info.HardwareBacked)

	// The facade answers with go-qrdb's response as it is (row #1650).
	assert.Same(t, mc.statusResp, info)
}

func TestBarrierService_BarrierStatus_Error(t *testing.T) {
	mc := &mockBarrierClient{statusErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierStatus(context.Background())
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errBarrierBackend)
}

// =============================================================================
// Unseal / Seal
// =============================================================================

// TestBarrierService_ForwardsRequestsUnchanged pins finding #1 of Codex
// round 7: the facade must hand the caller's go-qrdb request (with SOPin) to
// the client, not rebuild it from scalars.
func TestBarrierService_ForwardsRequestsUnchanged(t *testing.T) {
	mc := &mockBarrierClient{
		recoveryResp: &transport.BarrierRecoveryKeysResponse{},
	}
	svc := service.NewBarrierService(mc)
	ctx := context.Background()

	recReq := &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2, SOPin: transport.Secret("so-4")}
	_, err := svc.BarrierGenerateRecoveryKeys(ctx, recReq)
	require.NoError(t, err)
	assert.Same(t, recReq, mc.gotRecovery)
}

func TestBarrierService_BarrierUnseal(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	require.NoError(t, svc.BarrierUnseal(context.Background(), []byte("secret")))

	mc.unsealErr = errBarrierBackend
	assert.ErrorIs(t, svc.BarrierUnseal(context.Background(), []byte("secret")), errBarrierBackend)
}

func TestBarrierService_BarrierSeal(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	require.NoError(t, svc.BarrierSeal(context.Background(), nil))
	assert.Equal(t, 1, mc.sealCalls)

	mc.sealErr = errBarrierBackend
	assert.ErrorIs(t, svc.BarrierSeal(context.Background(), &service.BarrierSealRequest{}), errBarrierBackend)
}

// newSOPINBackend returns an in-memory qrdb software PIN backend, with
// soPIN set as its SO PIN when soPIN is not empty.
func newSOPINBackend(t *testing.T, soPIN string) qrdbsdk.PINBackend {
	t.Helper()
	backend, err := qrdbsdk.NewSoftwareBackend(nil, qrdbsdk.DefaultHashConfig())
	require.NoError(t, err)
	if soPIN != "" {
		require.NoError(t, backend.SetSOPIN("", soPIN))
	}
	return backend
}

func TestBarrierService_BarrierSeal_VerifiesSOPIN(t *testing.T) {
	const soPIN = "so-pin-1234"
	backend := newSOPINBackend(t, soPIN)

	tests := []struct {
		name    string
		req     *service.BarrierSealRequest
		wantErr error
	}{
		{name: "right PIN seals", req: &service.BarrierSealRequest{SOPIN: []byte(soPIN)}},
		{name: "nil request is refused", req: nil, wantErr: qrdbsdk.ErrSOPINRequired},
		{name: "empty PIN is refused", req: &service.BarrierSealRequest{}, wantErr: qrdbsdk.ErrSOPINRequired},
		{name: "wrong PIN is refused", req: &service.BarrierSealRequest{SOPIN: []byte("not-the-pin")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mc := &mockBarrierClient{}
			svc := service.NewBarrierService(mc)
			svc.SetPINBackend(backend)

			err := svc.BarrierSeal(context.Background(), tt.req)
			if tt.req != nil && string(tt.req.SOPIN) == soPIN {
				require.NoError(t, err)
				assert.Equal(t, 1, mc.sealCalls)
				return
			}
			var qbErr *dberrors.QBError
			require.ErrorAs(t, err, &qbErr)
			assert.Equal(t, dberrors.ErrForbidden, qbErr.Code)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			}
			assert.Zero(t, mc.sealCalls, "a refused seal must leave the barrier untouched")
		})
	}
}

func TestBarrierService_BarrierSeal_NoSOPINSetIsUngated(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	svc.SetPINBackend(newSOPINBackend(t, ""))

	require.NoError(t, svc.BarrierSeal(context.Background(), &service.BarrierSealRequest{}))
	assert.Equal(t, 1, mc.sealCalls)
}

func TestBarrierService_SetPINBackend_NilClearsTheGate(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	svc.SetPINBackend(newSOPINBackend(t, "so-pin-1234"))
	require.Error(t, svc.BarrierSeal(context.Background(), nil))

	svc.SetPINBackend(nil)
	require.NoError(t, svc.BarrierSeal(context.Background(), nil))
	assert.Equal(t, 1, mc.sealCalls)
}

// =============================================================================
// Shamir share management
// =============================================================================

// =============================================================================
// Rekey
// =============================================================================

// =============================================================================
// Recovery keys
// =============================================================================

func TestBarrierService_BarrierGenerateRecoveryKeys_Success(t *testing.T) {
	mc := &mockBarrierClient{
		recoveryResp: &transport.BarrierRecoveryKeysResponse{
			Threshold:  2,
			Total:      3,
			ShareCount: 3,
		},
	}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierGenerateRecoveryKeys(context.Background(), &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2})
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, 2, info.Threshold)
	assert.Equal(t, 3, info.Total)
	assert.Equal(t, 3, info.ShareCount)
}

func TestBarrierService_BarrierGenerateRecoveryKeys_Error(t *testing.T) {
	mc := &mockBarrierClient{recoveryErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierGenerateRecoveryKeys(context.Background(), &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2})
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errBarrierBackend)
}

func TestBarrierService_BarrierDeleteRecoveryKeys(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	require.NoError(t, svc.BarrierDeleteRecoveryKeys(context.Background()))

	mc.delRecoveryErr = errBarrierBackend
	assert.ErrorIs(t, svc.BarrierDeleteRecoveryKeys(context.Background()), errBarrierBackend)
}

func TestBarrierService_BarrierHasRecoveryKeys_Success(t *testing.T) {
	mc := &mockBarrierClient{
		hasRecResp: &transport.BarrierHasRecoveryKeysResponse{HasKeys: true},
	}
	svc := service.NewBarrierService(mc)

	has, err := svc.BarrierHasRecoveryKeys(context.Background())
	require.NoError(t, err)
	assert.True(t, has)
}

func TestBarrierService_BarrierHasRecoveryKeys_Error(t *testing.T) {
	mc := &mockBarrierClient{hasRecErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	has, err := svc.BarrierHasRecoveryKeys(context.Background())
	require.Error(t, err)
	assert.False(t, has)
	assert.ErrorIs(t, err, errBarrierBackend)
}

// =============================================================================
// Root token
// =============================================================================

// Guard against the sentinel being accidentally reclassified as a wrapped
// chain error; the facade returns it verbatim.
func TestBarrierService_ErrorIsVerbatim(t *testing.T) {
	mc := &mockBarrierClient{statusErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)
	_, err := svc.BarrierStatus(context.Background())
	assert.True(t, errors.Is(err, errBarrierBackend))
}
