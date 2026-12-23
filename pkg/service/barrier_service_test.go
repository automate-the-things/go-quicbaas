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
	"sync"
	"testing"
	"time"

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
	unsealShareRsp *transport.BarrierUnsealShareResponse
	unsealShareErr error
	unsealSharesEr error
	rekeyResp      *transport.BarrierRekeyResponse
	rekeyErr       error
	recoveryResp   *transport.BarrierRecoveryKeysResponse
	recoveryErr    error
	recoverErr     error
	delRecoveryErr error
	hasRecResp     *transport.BarrierHasRecoveryKeysResponse
	hasRecErr      error
	rootTokenResp  *transport.BarrierRootTokenResponse
	rootTokenErr   error

	// requests received, for the forwarding assertions
	gotInit       *transport.BarrierInitializeRequest
	gotInitShamir *transport.BarrierInitializeShamirRequest
	gotRekey      *transport.BarrierRekeyRequest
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

func (m *mockBarrierClient) BarrierUnsealWithShare(_ context.Context, _ *transport.BarrierUnsealShareRequest) (*transport.BarrierUnsealShareResponse, error) {
	return m.unsealShareRsp, m.unsealShareErr
}

func (m *mockBarrierClient) BarrierUnsealWithShares(_ context.Context, _ *transport.BarrierUnsealSharesRequest) error {
	return m.unsealSharesEr
}

func (m *mockBarrierClient) BarrierRekey(_ context.Context, req *transport.BarrierRekeyRequest) (*transport.BarrierRekeyResponse, error) {
	m.gotRekey = req
	return m.rekeyResp, m.rekeyErr
}

func (m *mockBarrierClient) BarrierGenerateRecoveryKeys(_ context.Context, req *transport.BarrierGenerateRecoveryKeysRequest) (*transport.BarrierRecoveryKeysResponse, error) {
	m.gotRecovery = req
	return m.recoveryResp, m.recoveryErr
}

func (m *mockBarrierClient) BarrierRecoverWithKeys(_ context.Context, _ *transport.BarrierRecoverWithKeysRequest) error {
	return m.recoverErr
}

func (m *mockBarrierClient) BarrierDeleteRecoveryKeys(_ context.Context) error {
	return m.delRecoveryErr
}

func (m *mockBarrierClient) BarrierHasRecoveryKeys(_ context.Context) (*transport.BarrierHasRecoveryKeysResponse, error) {
	return m.hasRecResp, m.hasRecErr
}

func (m *mockBarrierClient) BarrierGenerateRootToken(_ context.Context, _ *transport.BarrierGenerateRootTokenRequest) (*transport.BarrierRootTokenResponse, error) {
	return m.rootTokenResp, m.rootTokenErr
}

// Officer enrollment and share-claim methods are unused by the facade; they
// satisfy the share-free transport.BarrierClient contract.

func (m *mockBarrierClient) OfficerRegister(_ context.Context, _ *transport.OfficerRegisterRequest) (*transport.OfficerRegisterResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) OfficerList(_ context.Context) ([]*transport.OfficerStatus, error) {
	return nil, nil
}

func (m *mockBarrierClient) OfficerClaimStatus(_ context.Context) ([]*transport.OfficerStatus, error) {
	return nil, nil
}

func (m *mockBarrierClient) ShareClaimBegin(_ context.Context, _ *transport.ShareClaimBeginRequest) (*transport.ShareClaimBeginResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) ShareClaimComplete(_ context.Context, _ *transport.ShareClaimCompleteRequest) (*transport.ShareClaimCompleteResponse, error) {
	return nil, nil
}

func (m *mockBarrierClient) ShamirSealVote(_ context.Context, _ *transport.ShamirSealVoteRequest) (*transport.ShamirSealVoteResponse, error) {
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

	assertMissing(svc.BarrierInitialize(ctx, &transport.BarrierInitializeRequest{Secret: []byte("secret")}))
	assertMissing(svc.BarrierUnseal(ctx, []byte("secret")))
	assertMissing(svc.BarrierSeal(ctx, &service.BarrierSealRequest{}))

	_, err = svc.BarrierInitializeShamir(ctx, &transport.BarrierInitializeShamirRequest{Secret: []byte("secret"), Threshold: 2, TotalShares: 3})
	assertMissing(err)

	_, err = svc.BarrierUnsealWithShare(ctx, "share")
	assertMissing(err)

	assertMissing(svc.BarrierUnsealWithShares(ctx, []string{"a", "b"}))

	_, err = svc.BarrierRekey(ctx, &transport.BarrierRekeyRequest{Threshold: 2, Total: 3})
	assertMissing(err)

	_, err = svc.BarrierGenerateRecoveryKeys(ctx, &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2, Total: 3})
	assertMissing(err)

	assertMissing(svc.BarrierRecoverWithKeys(ctx, []string{"k1"}))
	assertMissing(svc.BarrierDeleteRecoveryKeys(ctx))

	_, err = svc.BarrierHasRecoveryKeys(ctx)
	assertMissing(err)

	_, err = svc.BarrierGenerateRootToken(ctx, []string{"s1"})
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
// BarrierInitialize / Unseal / Seal
// =============================================================================

func TestBarrierService_BarrierInitialize(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	require.NoError(t, svc.BarrierInitialize(context.Background(), &transport.BarrierInitializeRequest{Secret: []byte("secret")}))

	mc.initErr = errBarrierBackend
	assert.ErrorIs(t, svc.BarrierInitialize(context.Background(), &transport.BarrierInitializeRequest{Secret: []byte("secret")}), errBarrierBackend)
}

// TestBarrierService_ForwardsRequestsUnchanged pins finding #1 of Codex
// round 7: the facade must hand the caller's go-qrdb request (with SOPin,
// UserPin and BarrierStrategy) to the client, not rebuild it from scalars.
func TestBarrierService_ForwardsRequestsUnchanged(t *testing.T) {
	mc := &mockBarrierClient{
		statusResp:     &transport.BarrierStatusResponse{Sealed: true, Strategy: "software"}, // never initialized
		initShamirResp: &transport.BarrierInitializeShamirResponse{},
		rekeyResp:      &transport.BarrierRekeyResponse{},
		recoveryResp:   &transport.BarrierRecoveryKeysResponse{},
	}
	svc := service.NewBarrierService(mc)
	ctx := context.Background()

	initReq := &transport.BarrierInitializeRequest{Secret: []byte("s"), BarrierStrategy: "software", SOPin: "so-1", UserPin: "user-1"}
	require.NoError(t, svc.BarrierInitialize(ctx, initReq))
	assert.Same(t, initReq, mc.gotInit)

	shamirReq := &transport.BarrierInitializeShamirRequest{Secret: []byte("s"), Threshold: 2, TotalShares: 3, SOPin: "so-2", UserPin: "user-2"}
	_, err := svc.BarrierInitializeShamir(ctx, shamirReq)
	require.NoError(t, err)
	assert.Same(t, shamirReq, mc.gotInitShamir)

	rekeyReq := &transport.BarrierRekeyRequest{SOPin: "so-3", Threshold: 2, Total: 3}
	_, err = svc.BarrierRekey(ctx, rekeyReq)
	require.NoError(t, err)
	assert.Same(t, rekeyReq, mc.gotRekey)

	recReq := &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2, Total: 3, SOPin: "so-4"}
	_, err = svc.BarrierGenerateRecoveryKeys(ctx, recReq)
	require.NoError(t, err)
	assert.Same(t, recReq, mc.gotRecovery)
}

func TestBarrierService_InitializeRefusesStrategyMismatch(t *testing.T) {
	ctx := context.Background()

	t.Run("mismatch refused, nothing forwarded", func(t *testing.T) {
		mc := &mockBarrierClient{statusResp: &transport.BarrierStatusResponse{Sealed: true, Strategy: "software"}}
		svc := service.NewBarrierService(mc)
		err := svc.BarrierInitialize(ctx, &transport.BarrierInitializeRequest{Secret: []byte("s"), BarrierStrategy: "shamir"})
		require.Error(t, err)
		var qbErr *dberrors.QBError
		require.True(t, errors.As(err, &qbErr))
		assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code)
		var mismatch *service.BarrierStrategyMismatchError
		require.True(t, errors.As(err, &mismatch))
		assert.Equal(t, "shamir", mismatch.Requested)
		assert.Equal(t, "software", mismatch.Configured)
		assert.Nil(t, mc.gotInit)
	})

	t.Run("matching strategy forwarded", func(t *testing.T) {
		mc := &mockBarrierClient{statusResp: &transport.BarrierStatusResponse{Sealed: true, Strategy: "software"}}
		svc := service.NewBarrierService(mc)
		req := &transport.BarrierInitializeRequest{Secret: []byte("s"), BarrierStrategy: "software"}
		require.NoError(t, svc.BarrierInitialize(ctx, req))
		assert.Same(t, req, mc.gotInit)
	})

	t.Run("empty strategy forwarded without status", func(t *testing.T) {
		// A failing status proves no status call is needed for an empty strategy.
		mc := &mockBarrierClient{statusErr: errBarrierBackend}
		svc := service.NewBarrierService(mc)
		req := &transport.BarrierInitializeRequest{Secret: []byte("s")}
		require.NoError(t, svc.BarrierInitialize(ctx, req))
		assert.Same(t, req, mc.gotInit)
	})

	t.Run("status error returned, nothing forwarded", func(t *testing.T) {
		mc := &mockBarrierClient{statusErr: errBarrierBackend}
		svc := service.NewBarrierService(mc)
		err := svc.BarrierInitialize(ctx, &transport.BarrierInitializeRequest{Secret: []byte("s"), BarrierStrategy: "software"})
		require.ErrorIs(t, err, errBarrierBackend)
		assert.Nil(t, mc.gotInit)
	})

	t.Run("nil status refused", func(t *testing.T) {
		mc := &mockBarrierClient{}
		svc := service.NewBarrierService(mc)
		err := svc.BarrierInitialize(ctx, &transport.BarrierInitializeRequest{Secret: []byte("s"), BarrierStrategy: "software"})
		var mismatch *service.BarrierStrategyMismatchError
		require.True(t, errors.As(err, &mismatch))
		assert.Nil(t, mc.gotInit)
	})
}

// TestBarrierService_FreshBarrierUsesConfiguredStrategy pins that a fresh
// barrier (status reports no strategy) checks the first Initialize against
// the node's configured strategy instead of skipping the check.
func TestBarrierService_FreshBarrierUsesConfiguredStrategy(t *testing.T) {
	ctx := context.Background()

	t.Run("matching strategy forwarded", func(t *testing.T) {
		mc := &mockBarrierClient{statusResp: &transport.BarrierStatusResponse{Sealed: true}}
		svc := service.NewBarrierService(mc)
		svc.SetConfiguredStrategy("passphrase")
		req := &transport.BarrierInitializeRequest{Secret: []byte("s"), BarrierStrategy: "passphrase"}
		require.NoError(t, svc.BarrierInitialize(ctx, req))
		assert.Same(t, req, mc.gotInit)
	})

	t.Run("mismatch refused, nothing forwarded", func(t *testing.T) {
		mc := &mockBarrierClient{statusResp: &transport.BarrierStatusResponse{Sealed: true}}
		svc := service.NewBarrierService(mc)
		svc.SetConfiguredStrategy("passphrase")
		err := svc.BarrierInitialize(ctx, &transport.BarrierInitializeRequest{Secret: []byte("s"), BarrierStrategy: "shamir"})
		var qbErr *dberrors.QBError
		require.True(t, errors.As(err, &qbErr))
		assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code)
		var mismatch *service.BarrierStrategyMismatchError
		require.True(t, errors.As(err, &mismatch))
		assert.Equal(t, "shamir", mismatch.Requested)
		assert.Equal(t, "passphrase", mismatch.Configured)
		assert.Nil(t, mc.gotInit)
	})
}

func TestBarrierService_InitializePINs_RefusedUnlessFirstInit(t *testing.T) {
	const (
		soPIN   = "so-pin-1234"
		userPIN = "user-pin-1234"
	)
	initialized := &transport.BarrierStatusResponse{Sealed: true, InitializedAt: "2026-05-29T10:00:00Z"}
	neverInitialized := &transport.BarrierStatusResponse{Sealed: true}

	tests := []struct {
		name        string
		statusResp  *transport.BarrierStatusResponse
		statusErr   error
		existingSO  bool
		initErr     error
		wantRefused bool
		wantErr     error
		wantForward bool
	}{
		{name: "sealed and initialized is refused", statusResp: initialized, wantRefused: true},
		{name: "SO PIN already set is refused", statusResp: neverInitialized, existingSO: true, wantRefused: true},
		{name: "nil status response is refused", statusResp: nil, wantRefused: true},
		{name: "status error is returned", statusErr: errBarrierBackend, wantErr: errBarrierBackend},
		{name: "first init with no SO PIN is forwarded", statusResp: neverInitialized, wantForward: true},
		{name: "already initialized is not swallowed", statusResp: neverInitialized, initErr: qrdbsdk.ErrAlreadyInitialized, wantErr: qrdbsdk.ErrAlreadyInitialized, wantForward: true},
	}

	verbs := []struct {
		name string
		call func(svc *service.BarrierService, mc *mockBarrierClient) (bool, error)
	}{
		{name: "initialize", call: func(svc *service.BarrierService, mc *mockBarrierClient) (bool, error) {
			req := &transport.BarrierInitializeRequest{Secret: []byte("s"), SOPin: soPIN, UserPin: userPIN}
			err := svc.BarrierInitialize(context.Background(), req)
			if mc.gotInit == nil {
				return false, err
			}
			assert.Same(t, req, mc.gotInit)
			return true, err
		}},
		{name: "initialize shamir", call: func(svc *service.BarrierService, mc *mockBarrierClient) (bool, error) {
			req := &transport.BarrierInitializeShamirRequest{Secret: []byte("s"), Threshold: 2, TotalShares: 3, SOPin: soPIN, UserPin: userPIN}
			_, err := svc.BarrierInitializeShamir(context.Background(), req)
			if mc.gotInitShamir == nil {
				return false, err
			}
			assert.Same(t, req, mc.gotInitShamir)
			return true, err
		}},
	}

	for _, verb := range verbs {
		for _, tt := range tests {
			t.Run(verb.name+"/"+tt.name, func(t *testing.T) {
				mc := &mockBarrierClient{
					statusResp:     tt.statusResp,
					statusErr:      tt.statusErr,
					initErr:        tt.initErr,
					initShamirErr:  tt.initErr,
					initShamirResp: &transport.BarrierInitializeShamirResponse{},
				}
				svc := service.NewBarrierService(mc)
				if tt.existingSO {
					svc.SetPINBackend(newSOPINBackend(t, "existing-so-pin"))
				}

				forwarded, err := verb.call(svc, mc)
				assert.Equal(t, tt.wantForward, forwarded, "forwarded")
				switch {
				case tt.wantRefused:
					var refused *service.BarrierInitializePINRefusedError
					require.ErrorAs(t, err, &refused)
					var qbErr *dberrors.QBError
					require.ErrorAs(t, err, &qbErr)
					assert.Equal(t, dberrors.ErrForbidden, qbErr.Code)
				case tt.wantErr != nil:
					assert.ErrorIs(t, err, tt.wantErr)
				default:
					require.NoError(t, err)
				}
			})
		}
	}
}

func TestBarrierService_InitializeWithoutPINs_StaysIdempotent(t *testing.T) {
	mc := &mockBarrierClient{
		statusResp: &transport.BarrierStatusResponse{Sealed: true, InitializedAt: "2026-05-29T10:00:00Z"},
		initErr:    qrdbsdk.ErrAlreadyInitialized,
	}
	svc := service.NewBarrierService(mc)
	req := &transport.BarrierInitializeRequest{Secret: []byte("s")}
	require.NoError(t, svc.BarrierInitialize(context.Background(), req))
	assert.Same(t, req, mc.gotInit)
}

// racingInitClient is a race-safe barrier client for concurrent first
// initialization. BarrierStatus waits (at most 200ms) for a second
// concurrent BarrierStatus call and answers with the state at its arrival,
// so two initializers that
// are not serialized both observe the never-initialized barrier. Both
// initialize verbs mark the barrier initialized and record the PIN pair
// they were forwarded.
type racingInitClient struct {
	*mockBarrierClient

	mu            sync.Mutex
	statusCalls   int
	bothArrived   chan struct{}
	initializedAt string
	forwarded     [][2]string
}

func newRacingInitClient() *racingInitClient {
	return &racingInitClient{
		mockBarrierClient: &mockBarrierClient{},
		bothArrived:       make(chan struct{}),
	}
}

func (c *racingInitClient) BarrierStatus(_ context.Context) (*transport.BarrierStatusResponse, error) {
	// The answer is the state when the call arrived: two unserialized
	// callers both see the barrier as it was before either forwarded.
	c.mu.Lock()
	resp := &transport.BarrierStatusResponse{Sealed: true, InitializedAt: c.initializedAt}
	c.statusCalls++
	if c.statusCalls == 2 {
		close(c.bothArrived)
	}
	c.mu.Unlock()
	select {
	case <-c.bothArrived:
	case <-time.After(200 * time.Millisecond):
	}
	return resp, nil
}

func (c *racingInitClient) record(soPIN, userPIN string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initializedAt = "2026-12-06T00:00:00Z"
	c.forwarded = append(c.forwarded, [2]string{soPIN, userPIN})
}

func (c *racingInitClient) BarrierInitialize(_ context.Context, req *transport.BarrierInitializeRequest) error {
	c.record(req.SOPin, req.UserPin)
	return nil
}

func (c *racingInitClient) BarrierInitializeShamir(_ context.Context, req *transport.BarrierInitializeShamirRequest) (*transport.BarrierInitializeShamirResponse, error) {
	c.record(req.SOPin, req.UserPin)
	return &transport.BarrierInitializeShamirResponse{}, nil
}

// TestBarrierService_ConcurrentFirstInitializeEnrollsOnePINPair pins that the
// first-init check and the forward are one step on this node: of two
// concurrent initializers with different PIN pairs, exactly one succeeds,
// the other is refused (ErrForbidden), and only the winner's PINs reach the
// backend.
func TestBarrierService_ConcurrentFirstInitializeEnrollsOnePINPair(t *testing.T) {
	type initCall func(svc *service.BarrierService, soPIN, userPIN string) error
	initialize := func(svc *service.BarrierService, soPIN, userPIN string) error {
		return svc.BarrierInitialize(context.Background(), &transport.BarrierInitializeRequest{Secret: []byte("s"), SOPin: soPIN, UserPin: userPIN})
	}
	shamir := func(svc *service.BarrierService, soPIN, userPIN string) error {
		_, err := svc.BarrierInitializeShamir(context.Background(), &transport.BarrierInitializeShamirRequest{Secret: []byte("s"), Threshold: 2, TotalShares: 3, SOPin: soPIN, UserPin: userPIN})
		return err
	}
	cases := []struct {
		name  string
		calls [2]initCall
	}{
		{name: "two initialize", calls: [2]initCall{initialize, initialize}},
		{name: "initialize and Shamir initialize", calls: [2]initCall{initialize, shamir}},
	}
	pins := [2][2]string{{"so-pin-a", "user-pin-a"}, {"so-pin-b", "user-pin-b"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newRacingInitClient()
			svc := service.NewBarrierService(client)
			var (
				wg   sync.WaitGroup
				errs [2]error
			)
			for i := range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					errs[i] = tc.calls[i](svc, pins[i][0], pins[i][1])
				}()
			}
			wg.Wait()

			winner := -1
			for i, err := range errs {
				if err == nil {
					require.Equal(t, -1, winner, "both initializers succeeded")
					winner = i
					continue
				}
				var qbErr *dberrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, dberrors.ErrForbidden, qbErr.Code)
			}
			require.NotEqual(t, -1, winner, "no initializer succeeded: %v", errs)

			client.mu.Lock()
			defer client.mu.Unlock()
			require.Len(t, client.forwarded, 1, "only one PIN pair may reach the backend")
			assert.Equal(t, pins[winner], client.forwarded[0])
		})
	}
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
// Shamir initialize / unseal
// =============================================================================

func TestBarrierService_BarrierInitializeShamir_Success(t *testing.T) {
	mc := &mockBarrierClient{
		initShamirResp: &transport.BarrierInitializeShamirResponse{
			Threshold:   2,
			TotalShares: 3,
			ShareCount:  3,
		},
	}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierInitializeShamir(context.Background(), &transport.BarrierInitializeShamirRequest{Secret: []byte("secret"), Threshold: 2, TotalShares: 3})
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, 2, info.Threshold)
	assert.Equal(t, 3, info.TotalShares)
	assert.Equal(t, 3, info.ShareCount)
}

func TestBarrierService_BarrierInitializeShamir_Error(t *testing.T) {
	mc := &mockBarrierClient{initShamirErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierInitializeShamir(context.Background(), &transport.BarrierInitializeShamirRequest{Secret: []byte("secret"), Threshold: 2, TotalShares: 3})
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errBarrierBackend)
}

func TestBarrierService_BarrierUnsealWithShare_Success(t *testing.T) {
	mc := &mockBarrierClient{
		unsealShareRsp: &transport.BarrierUnsealShareResponse{
			Required:  3,
			Submitted: 1,
			Complete:  false,
		},
	}
	svc := service.NewBarrierService(mc)

	prog, err := svc.BarrierUnsealWithShare(context.Background(), "share")
	require.NoError(t, err)
	require.NotNil(t, prog)
	assert.Equal(t, 3, prog.Required)
	assert.Equal(t, 1, prog.Submitted)
	assert.False(t, prog.Complete)
}

func TestBarrierService_BarrierUnsealWithShare_Error(t *testing.T) {
	mc := &mockBarrierClient{unsealShareErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	prog, err := svc.BarrierUnsealWithShare(context.Background(), "share")
	require.Error(t, err)
	assert.Nil(t, prog)
	assert.ErrorIs(t, err, errBarrierBackend)
}

func TestBarrierService_BarrierUnsealWithShares(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	require.NoError(t, svc.BarrierUnsealWithShares(context.Background(), []string{"a", "b"}))

	mc.unsealSharesEr = errBarrierBackend
	assert.ErrorIs(t, svc.BarrierUnsealWithShares(context.Background(), []string{"a", "b"}), errBarrierBackend)
}

// =============================================================================
// Shamir share management
// =============================================================================

// =============================================================================
// Rekey
// =============================================================================

func TestBarrierService_BarrierRekey_Success(t *testing.T) {
	mc := &mockBarrierClient{
		rekeyResp: &transport.BarrierRekeyResponse{
			Threshold:   2,
			TotalShares: 2,
			ShareCount:  2,
		},
	}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierRekey(context.Background(), &transport.BarrierRekeyRequest{Threshold: 2, Total: 2})
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, 2, info.Threshold)
	assert.Equal(t, 2, info.TotalShares)
	assert.Equal(t, 2, info.ShareCount)
}

func TestBarrierService_BarrierRekey_Error(t *testing.T) {
	mc := &mockBarrierClient{rekeyErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierRekey(context.Background(), &transport.BarrierRekeyRequest{Threshold: 2, Total: 2})
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errBarrierBackend)
}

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

	info, err := svc.BarrierGenerateRecoveryKeys(context.Background(), &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2, Total: 3})
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, 2, info.Threshold)
	assert.Equal(t, 3, info.Total)
	assert.Equal(t, 3, info.ShareCount)
}

func TestBarrierService_BarrierGenerateRecoveryKeys_Error(t *testing.T) {
	mc := &mockBarrierClient{recoveryErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierGenerateRecoveryKeys(context.Background(), &transport.BarrierGenerateRecoveryKeysRequest{Threshold: 2, Total: 3})
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errBarrierBackend)
}

func TestBarrierService_BarrierRecoverWithKeys(t *testing.T) {
	mc := &mockBarrierClient{}
	svc := service.NewBarrierService(mc)
	require.NoError(t, svc.BarrierRecoverWithKeys(context.Background(), []string{"r1", "r2"}))

	mc.recoverErr = errBarrierBackend
	assert.ErrorIs(t, svc.BarrierRecoverWithKeys(context.Background(), []string{"r1", "r2"}), errBarrierBackend)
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

func TestBarrierService_BarrierGenerateRootToken_Success(t *testing.T) {
	createdAt := "2026-05-29T11:30:00Z"
	mc := &mockBarrierClient{
		rootTokenResp: &transport.BarrierRootTokenResponse{
			Token:     "root-token-hex",
			CreatedAt: createdAt,
		},
	}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierGenerateRootToken(context.Background(), []string{"s1", "s2"})
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, "root-token-hex", info.Token)

	assert.Same(t, mc.rootTokenResp, info)
}

func TestBarrierService_BarrierGenerateRootToken_Error(t *testing.T) {
	mc := &mockBarrierClient{rootTokenErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)

	info, err := svc.BarrierGenerateRootToken(context.Background(), []string{"s1"})
	require.Error(t, err)
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errBarrierBackend)
}

// Guard against the sentinel being accidentally reclassified as a wrapped
// chain error; the facade returns it verbatim.
func TestBarrierService_ErrorIsVerbatim(t *testing.T) {
	mc := &mockBarrierClient{statusErr: errBarrierBackend}
	svc := service.NewBarrierService(mc)
	_, err := svc.BarrierStatus(context.Background())
	assert.True(t, errors.Is(err, errBarrierBackend))
}
