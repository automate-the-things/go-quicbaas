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

package server

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/initmarker"
)

// TestRunBootstrapSystem_ProtectionFailureIsFatal is the verification #960
// asked for by name.
//
// go-qrdb#429 made BootstrapSystemConfig.Passphrase a *secure.Buffer, and the
// buffer needs mlocked pages the kernel can refuse (it also always fails on a
// GOEXPERIMENT=boringcrypto build). The tempting handling is to carry on with
// no passphrase — and that is the trap: BootstrapSystem would then bring up a
// StrategyNone barrier that reports itself UNSEALED, so an operator who asked
// for a passphrase barrier gets plaintext at rest, permanently, with nothing
// said about it. A silent downgrade of an at-rest guarantee is worse than a
// refused boot.
//
// So: a typed error, and the operator's passphrase wiped either way.
func TestRunBootstrapSystem_ProtectionFailureIsFatal(t *testing.T) {
	cfg := config.Default()
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "passphrase"
	cfg.Storage.DataDir = t.TempDir()

	svc, barrier, _, closer, err := buildDataPlaneBarrierService(cfg, nil)
	require.NoError(t, err)
	require.NotNil(t, barrier)
	require.NotNil(t, svc)
	defer func() { assert.NoError(t, closer.Close()) }()

	sentinel := errors.New("mlock refused: cannot allocate locked pages")
	restore := newProtectedPassphrase
	newProtectedPassphrase = func([]byte) (*secure.Buffer, error) { return nil, sentinel }
	defer func() { newProtectedPassphrase = restore }()

	s := &Server{
		config:                  cfg,
		bootstrapSealPassphrase: []byte("operator-seal-passphrase"),
	}
	s.dataPlaneBarrier.Store(barrier)

	// The failure happens before deps is read, so an empty value suffices and
	// keeps the test focused on the branch under test.
	result, err := s.runBootstrapSystem(t.Context(), &qrdbsdk.FirstBootDependencies{})

	require.Error(t, err, "an unusable passphrase buffer must refuse the boot")
	assert.Nil(t, result, "no first-boot result may be produced on this path")

	var typed *FirstBootBootstrapError
	require.ErrorAs(t, err, &typed, "the caller must be able to tell this case apart")
	assert.Equal(t, "protect seal passphrase", typed.Op)
	assert.ErrorIs(t, err, ErrFirstBootBootstrap, "the classification sentinel must be reachable")
	// FirstBootBootstrapError.Unwrap deliberately returns the sentinel rather
	// than the cause, so the cause is reached through the field, not errors.Is.
	assert.Same(t, sentinel, typed.Cause, "the underlying cause must be preserved")

	assert.Nil(t, s.bootstrapSealPassphrase,
		"the operator's passphrase copy must be released even on the failure path")
}

// TestRunBootstrapSystem_HardwareSealedBarrierIsRefused proves first-boot
// never runs over a system barrier a hardware strategy left sealed: it is
// refused with errHardwareBarrierSealed, and the barrier stays sealed.
func TestRunBootstrapSystem_HardwareSealedBarrierIsRefused(t *testing.T) {
	cfg := config.Default()
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "passphrase"
	cfg.Storage.DataDir = t.TempDir()

	_, barrier, _, closer, err := buildDataPlaneBarrierService(cfg, nil)
	require.NoError(t, err)
	require.NotNil(t, barrier)
	defer func() { assert.NoError(t, closer.Close()) }()
	require.True(t, barrier.IsSealed(), "the test needs a barrier nobody unsealed")

	// The node resolves a hardware strategy over that sealed barrier.
	cfg.Seal.Strategy = string(xkmssdk.StrategyTPM2)
	s := &Server{config: cfg}
	s.dataPlaneBarrier.Store(barrier)

	result, err := s.runBootstrapSystem(t.Context(), &qrdbsdk.FirstBootDependencies{})

	require.Error(t, err)
	assert.Nil(t, result)
	var typed *FirstBootBootstrapError
	require.ErrorAs(t, err, &typed)
	assert.Same(t, errHardwareBarrierSealed, typed.Cause)
	assert.True(t, barrier.IsSealed(), "a refused first-boot must leave the barrier sealed")
}

// newSealedAutoServer returns a server over a system barrier that nobody
// unsealed, configured with seal.strategy auto and the given node strategy.
// The caller sets StrategyExplicit on the returned config.
func newSealedAutoServer(t *testing.T, injected qrdbsdk.SealingStrategy) (*Server, *config.Config) {
	t.Helper()
	cfg := config.Default()
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "passphrase"
	cfg.Storage.DataDir = t.TempDir()

	_, barrier, _, closer, err := buildDataPlaneBarrierService(cfg, nil)
	require.NoError(t, err)
	require.NotNil(t, barrier)
	t.Cleanup(func() { assert.NoError(t, closer.Close()) })
	require.True(t, barrier.IsSealed(), "the test needs a barrier nobody unsealed")

	cfg.Seal.Strategy = "auto"
	s := &Server{
		config:                  cfg,
		sealStrategy:            injected,
		bootstrapSealPassphrase: []byte("operator-seal-passphrase"),
	}
	s.dataPlaneBarrier.Store(barrier)
	return s, cfg
}

// requirePassphrasePath runs first boot with an unusable passphrase buffer and
// requires the error only the passphrase path returns.
func requirePassphrasePath(t *testing.T, s *Server) {
	t.Helper()
	sentinel := errors.New("mlock refused: cannot allocate locked pages")
	restore := newProtectedPassphrase
	newProtectedPassphrase = func([]byte) (*secure.Buffer, error) { return nil, sentinel }
	defer func() { newProtectedPassphrase = restore }()

	result, err := s.runBootstrapSystem(t.Context(), &qrdbsdk.FirstBootDependencies{})

	require.Error(t, err)
	assert.Nil(t, result)
	var typed *FirstBootBootstrapError
	require.ErrorAs(t, err, &typed)
	assert.Equal(t, "protect seal passphrase", typed.Op)
	assert.Same(t, sentinel, typed.Cause)
	assert.True(t, s.dataPlaneBarrier.Load().IsSealed(), "a refused first-boot must leave the barrier sealed")
	assert.Nil(t, s.bootstrapSealPassphrase, "the operator's passphrase copy must be released")
}

// TestRunBootstrapSystem_AutoTPMSealedBarrierIsRefused proves first boot under
// seal.strategy auto follows the TPM strategy the node was configured with: a
// barrier the TPM left sealed is refused, never initialized with the
// operator's passphrase.
func TestRunBootstrapSystem_AutoTPMSealedBarrierIsRefused(t *testing.T) {
	s, cfg := newSealedAutoServer(t, idOnlyStrategy{id: xkmssdk.StrategyTPM2})
	cfg.Seal.StrategyExplicit = true

	result, err := s.runBootstrapSystem(t.Context(), &qrdbsdk.FirstBootDependencies{})

	require.Error(t, err)
	assert.Nil(t, result)
	var typed *FirstBootBootstrapError
	require.ErrorAs(t, err, &typed)
	assert.Equal(t, "hardware-sealed system barrier", typed.Op)
	assert.Same(t, errHardwareBarrierSealed, typed.Cause)
	assert.True(t, s.dataPlaneBarrier.Load().IsSealed(), "a refused first-boot must leave the barrier sealed")
	assert.Nil(t, s.bootstrapSealPassphrase, "the operator's passphrase copy must be released")
}

// TestRunBootstrapSystem_AutoWithoutTPMKeepsPassphrase proves auto on a node
// with no hardware strategy still takes the passphrase path.
func TestRunBootstrapSystem_AutoWithoutTPMKeepsPassphrase(t *testing.T) {
	s, cfg := newSealedAutoServer(t, nil)
	cfg.Seal.StrategyExplicit = true

	requirePassphrasePath(t, s)
}

// TestRunBootstrapSystem_AutoInitMarkerKeepsPassphrase proves a passphrase
// strategy recorded at init wins over the TPM that auto detected.
func TestRunBootstrapSystem_AutoInitMarkerKeepsPassphrase(t *testing.T) {
	s, cfg := newSealedAutoServer(t, idOnlyStrategy{id: xkmssdk.StrategyTPM2})
	cfg.Seal.StrategyExplicit = false
	require.NoError(t, initmarker.Write(cfg.Storage.DataDir, &initmarker.Marker{BarrierStrategy: "passphrase"}))

	requirePassphrasePath(t, s)
}
