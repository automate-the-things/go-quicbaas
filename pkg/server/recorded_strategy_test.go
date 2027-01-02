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

//go:build !integration

package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

const recordedTestPassphrase = "recorded-strategy-test-passphrase"

func testCredentials(t *testing.T) qrdbsdk.Credentials {
	t.Helper()
	creds, err := qrdbsdk.CredentialsFor([]byte(recordedTestPassphrase))
	require.NoError(t, err)
	return creds
}

// sealingTPM2Strategy is a tpm2 strategy that really seals and unseals the
// root key, under a key held in memory, so a barrier can be initialized with
// it, closed, and opened again. It counts the seals and closes it serves.
type sealingTPM2Strategy struct {
	fakeTPM2Strategy
	aead   cipher.AEAD
	seals  int
	closes int
}

func newSealingTPM2Strategy(t *testing.T) *sealingTPM2Strategy {
	t.Helper()
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	aead, err := cipher.NewGCM(block)
	require.NoError(t, err)
	return &sealingTPM2Strategy{aead: aead}
}

func (s *sealingTPM2Strategy) SealRootKey(_ context.Context, rootKey []byte, _ qrdbsdk.Credentials) (*qrdbsdk.SealedRootKey, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	s.seals++
	return &qrdbsdk.SealedRootKey{
		Strategy:   xkmssdk.StrategyTPM2,
		Ciphertext: s.aead.Seal(nil, nonce, rootKey, nil),
		Nonce:      nonce,
	}, nil
}

func (s *sealingTPM2Strategy) UnsealRootKey(_ context.Context, sealed *qrdbsdk.SealedRootKey, _ qrdbsdk.Credentials) ([]byte, error) {
	return s.aead.Open(nil, sealed.Nonce, sealed.Ciphertext, nil)
}

func (s *sealingTPM2Strategy) Close() error {
	s.closes++
	return nil
}

// useAutoTPM makes seal.strategy auto find tpm, or no TPM when tpm is nil,
// until the test ends or the next call.
func useAutoTPM(t *testing.T, tpm *sealingTPM2Strategy) {
	t.Helper()
	prev := tpm2AutoSealStrategy
	tpm2AutoSealStrategy = func(*config.Config, *slog.Logger) (qrdbsdk.SealingStrategy, *xkmssdk.TPM2Backend) {
		if tpm == nil {
			return nil, nil
		}
		return tpm, nil
	}
	t.Cleanup(func() { tpm2AutoSealStrategy = prev })
}

// autoSealConfig is a config whose data dir is dataDir and whose operator
// wrote seal.strategy auto.
func autoSealConfig(dataDir string) *config.Config {
	cfg := config.TestConfig()
	cfg.Storage.DataDir = dataDir
	setAutoSeal(cfg)
	return cfg
}

func setAutoSeal(cfg *config.Config) {
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "auto"
	cfg.Seal.StrategyExplicit = true
}

// ---------------------------------------------------------------------------
// resolveBarrierStrategy
// ---------------------------------------------------------------------------

func TestResolveBarrierStrategy_ExplicitAutoKeepsTheRecord(t *testing.T) {
	withStubbedAutoStrategy(t, true)

	for _, auto := range []string{"auto", " Auto "} {
		t.Run("passphrase record, strategy "+auto, func(t *testing.T) {
			cfg := autoSealConfig(t.TempDir())
			cfg.Seal.Strategy = auto
			writeTestInitMarker(t, cfg.Storage.DataDir, "passphrase", 0, 0)

			strategy, _, _, fromMarker, err := resolveBarrierStrategy(cfg, cfg.Seal.StrategyExplicit)
			require.NoError(t, err)
			assert.Equal(t, qrdbsdk.StrategyPassphrase, strategy)
			assert.True(t, fromMarker, "auto is not an operator override: the record decides")
		})
	}

	t.Run("shamir record", func(t *testing.T) {
		cfg := autoSealConfig(t.TempDir())
		writeTestInitMarker(t, cfg.Storage.DataDir, "shamir", 3, 5)

		strategy, threshold, total, fromMarker, err := resolveBarrierStrategy(cfg, cfg.Seal.StrategyExplicit)
		require.NoError(t, err)
		assert.Equal(t, qrdbsdk.StrategyShamir, strategy)
		assert.Equal(t, 3, threshold)
		assert.Equal(t, 5, total)
		assert.True(t, fromMarker)
	})

	t.Run("none record", func(t *testing.T) {
		cfg := autoSealConfig(t.TempDir())
		writeTestInitMarker(t, cfg.Storage.DataDir, "none", 0, 0)

		strategy, _, _, _, err := resolveBarrierStrategy(cfg, cfg.Seal.StrategyExplicit)
		require.NoError(t, err)
		assert.Equal(t, qrdbsdk.StrategyNone, strategy)
	})
}

func TestRecordedStrategyUnavailableError_NamesTheStrategy(t *testing.T) {
	err := &RecordedStrategyUnavailableError{Strategy: xkmssdk.StrategyTPM2}
	assert.Contains(t, err.Error(), "tpm2")
	assert.Contains(t, err.Error(), "stays sealed")
}

// ---------------------------------------------------------------------------
// Embedded node
// ---------------------------------------------------------------------------

// nodeMode is one of the two ways a Server builds its embedded node.
type nodeMode struct {
	name  string
	start func(t *testing.T, dataDir string, passphrase string) *Server
	// errors holds the error lines of every server start made.
	errors *errorLines
}

// errorLines is a log sink the node's goroutines may write to while a test
// reads it.
type errorLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *errorLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *errorLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *errorLines) capture(t *testing.T, s *Server) {
	t.Helper()
	h := slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelError})
	log, err := qrdbsdk.NewLoggerWithHandler(h, logger.LogConfig{Level: "error"})
	require.NoError(t, err)
	s.logger = log
}

// nodeModes starts a node under seal.strategy auto over a data dir, standalone
// and clustered. The Server is stopped when the test ends.
func nodeModes() []nodeMode {
	prepare := func(t *testing.T, s *Server, log *errorLines, dataDir, passphrase string) {
		t.Helper()
		log.capture(t, s)
		s.config.Storage.DataDir = dataDir
		s.config.Server.Embedded = true
		setAutoSeal(s.config)
		if passphrase != "" {
			s.opts.sealPassphrase = []byte(passphrase)
		}
		t.Cleanup(func() { _ = s.stopQRDBNode() })
	}
	standalone, clustered := &errorLines{}, &errorLines{}
	return []nodeMode{
		{name: "standalone", errors: standalone, start: func(t *testing.T, dataDir, passphrase string) *Server {
			t.Helper()
			s := withTempServer(t)
			prepare(t, s, standalone, dataDir, passphrase)
			require.NoError(t, s.initStandaloneQRDBNode())
			return s
		}},
		{name: "clustered", errors: clustered, start: func(t *testing.T, dataDir, passphrase string) *Server {
			t.Helper()
			s := newSlotClusterServer(t)
			prepare(t, s, clustered, dataDir, passphrase)
			require.NoError(t, s.initClusteredQRDBNode())
			return s
		}},
	}
}

func nodeBarrier(t *testing.T, s *Server) *qrdbsdk.StorageBarrier {
	t.Helper()
	registry := s.getQRDBNode().BarrierRegistry()
	require.NotNil(t, registry)
	return registry.SystemBarrier()
}

func sealedBlob(t *testing.T, barrier *qrdbsdk.StorageBarrier) []byte {
	t.Helper()
	blob, err := barrier.ExportSealedBlob(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, blob)
	return blob
}

func TestAutoSealNode_RecordedTPMAbsentStaysSealed(t *testing.T) {
	ctx := context.Background()
	for _, mode := range nodeModes() {
		t.Run(mode.name, func(t *testing.T) {
			dataDir := t.TempDir()
			tpm := newSealingTPM2Strategy(t)

			useAutoTPM(t, tpm)
			first := mode.start(t, dataDir, "")
			require.False(t, first.getQRDBNode().IsSealed(), "a node with a TPM initializes itself")
			require.Equal(t, 1, tpm.seals)
			recorded := sealedBlob(t, nodeBarrier(t, first))
			require.NoError(t, first.stopQRDBNode())
			typed := (&RecordedStrategyUnavailableError{Strategy: xkmssdk.StrategyTPM2}).Error()
			require.NotContains(t, mode.errors.String(), typed)

			useAutoTPM(t, nil)
			second := mode.start(t, dataDir, recordedTestPassphrase)
			require.True(t, second.getQRDBNode().IsSealed())
			require.Contains(t, mode.errors.String(), typed, "a daemon has only the log to say why it is sealed")

			err := second.runSealedWindow()
			var refused *EmbeddedSealedBootError
			require.ErrorAs(t, err, &refused)
			var unavailable *RecordedStrategyUnavailableError
			require.ErrorAs(t, err, &unavailable)
			require.Equal(t, xkmssdk.StrategyTPM2, unavailable.Strategy)
			require.ErrorContains(t, err, "tpm2")

			barrier := nodeBarrier(t, second)
			creds := testCredentials(t)
			require.Error(t, barrier.Unseal(ctx, creds))
			require.Error(t, barrier.Initialize(ctx, creds))
			require.True(t, second.getQRDBNode().IsSealed())
			require.Equal(t, recorded, sealedBlob(t, barrier), "the stored root key must not change")
			require.NoError(t, second.stopQRDBNode())

			// The recorded strategy is back: the same root key opens again.
			useAutoTPM(t, tpm)
			third := mode.start(t, dataDir, "")
			require.False(t, third.getQRDBNode().IsSealed())
			require.Equal(t, 1, tpm.seals)
		})
	}
}

// TestAutoSealNode_RecordedPassphraseKeptWhenTPMAppears: a barrier initialized
// with a passphrase on a node without a TPM keeps it once a TPM is present.
func TestAutoSealNode_RecordedPassphraseKeptWhenTPMAppears(t *testing.T) {
	ctx := context.Background()
	for _, mode := range nodeModes() {
		t.Run(mode.name, func(t *testing.T) {
			dataDir := t.TempDir()

			useAutoTPM(t, nil)
			first := mode.start(t, dataDir, "")
			require.NoError(t, nodeBarrier(t, first).Initialize(ctx, testCredentials(t)))
			recorded := sealedBlob(t, nodeBarrier(t, first))
			require.NoError(t, first.stopQRDBNode())

			tpm := newSealingTPM2Strategy(t)
			useAutoTPM(t, tpm)
			second := mode.start(t, dataDir, "")
			require.True(t, second.getQRDBNode().IsSealed(), "a passphrase barrier waits for its passphrase")
			err := second.runSealedWindow()
			require.ErrorAs(t, err, new(*EmbeddedSealedBootError))
			require.False(t, errors.As(err, new(*RecordedStrategyUnavailableError)), "a passphrase record is available, got %v", err)
			require.Equal(t, recorded, sealedBlob(t, nodeBarrier(t, second)))
			require.NoError(t, second.stopQRDBNode())

			third := mode.start(t, dataDir, recordedTestPassphrase)
			require.False(t, third.getQRDBNode().IsSealed())
			require.Equal(t, qrdbsdk.StrategyPassphrase, nodeBarrier(t, third).PersistedStrategy(ctx))
			require.Zero(t, tpm.seals, "nothing may be sealed under tpm2")
		})
	}
}

// TestAutoSealNode_MarkerDecidesBeforeTheRootKeyExists: the strategy that
// `quicbaasd init` recorded seals the root key, not the TPM auto found. The
// unused TPM strategy is closed when the node stops.
func TestAutoSealNode_MarkerDecidesBeforeTheRootKeyExists(t *testing.T) {
	ctx := context.Background()
	for _, mode := range nodeModes() {
		t.Run(mode.name+"/passphrase", func(t *testing.T) {
			dataDir := t.TempDir()
			writeTestInitMarker(t, dataDir, "passphrase", 0, 0)
			tpm := newSealingTPM2Strategy(t)
			useAutoTPM(t, tpm)

			s := mode.start(t, dataDir, "")
			barrier := nodeBarrier(t, s)
			require.NoError(t, barrier.Initialize(ctx, testCredentials(t)))
			require.Equal(t, qrdbsdk.StrategyPassphrase, barrier.PersistedStrategy(ctx))
			require.Zero(t, tpm.seals)
			require.Zero(t, tpm.closes, "the PIN backend may share the open TPM while the node runs")
			require.NoError(t, s.stopQRDBNode())
			require.Equal(t, 1, tpm.closes)
		})
		t.Run(mode.name+"/shamir", func(t *testing.T) {
			dataDir := t.TempDir()
			writeTestInitMarker(t, dataDir, "shamir", 2, 3)
			tpm := newSealingTPM2Strategy(t)
			useAutoTPM(t, tpm)

			s := mode.start(t, dataDir, "")
			barrier := nodeBarrier(t, s)
			require.True(t, s.getQRDBNode().IsSealed(), "a shamir barrier waits for its ceremony")
			require.Equal(t, []qrdbsdk.StrategyID{qrdbsdk.StrategyShamir}, strategyIDs(barrier))
			require.Empty(t, barrier.PersistedStrategy(ctx))
			require.Zero(t, tpm.seals)
			require.NoError(t, s.stopQRDBNode())
			require.Equal(t, 1, tpm.closes)
		})
	}
}

// ---------------------------------------------------------------------------
// Data-plane barrier
// ---------------------------------------------------------------------------

// initializeDataPlane builds the data-plane barrier for cfg, initializes it,
// closes it and returns the stored root key blob.
func initializeDataPlane(t *testing.T, cfg *config.Config, creds qrdbsdk.Credentials) []byte {
	t.Helper()
	svc, barrier, _, closer, err := buildDataPlaneBarrierService(cfg, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, svc)
	require.NoError(t, barrier.Initialize(context.Background(), creds))
	blob := sealedBlob(t, barrier)
	require.NoError(t, barrier.Seal())
	require.NoError(t, closer.Close())
	return blob
}

// openDataPlane builds the data-plane barrier for cfg and closes it when the
// test ends.
func openDataPlane(t *testing.T, cfg *config.Config, log *slog.Logger) (BaasBarrierService, *qrdbsdk.StorageBarrier) {
	t.Helper()
	svc, barrier, _, closer, err := buildDataPlaneBarrierService(cfg, log)
	require.NoError(t, err)
	require.NotNil(t, svc)
	require.NotNil(t, barrier)
	t.Cleanup(func() { _ = closer.Close() })
	return svc, barrier
}

// strategyIDs lists the strategies a barrier was given.
func strategyIDs(barrier *qrdbsdk.StorageBarrier) []qrdbsdk.StrategyID {
	var ids []qrdbsdk.StrategyID
	for id := range barrier.Strategies() {
		ids = append(ids, id)
	}
	return ids
}

func TestDataPlaneBarrier_AutoKeepsTheRecordedStrategy(t *testing.T) {
	ctx := context.Background()
	passphraseOnly := []qrdbsdk.StrategyID{qrdbsdk.StrategyPassphrase}

	t.Run("passphrase marker and a TPM", func(t *testing.T) {
		cfg := autoSealConfig(t.TempDir())
		writeTestInitMarker(t, cfg.Storage.DataDir, "passphrase", 0, 0)
		tpm := newSealingTPM2Strategy(t)
		useAutoTPM(t, tpm)

		_, barrier := openDataPlane(t, cfg, nil)
		require.Equal(t, passphraseOnly, strategyIDs(barrier))
	})

	t.Run("shamir marker and a TPM", func(t *testing.T) {
		cfg := autoSealConfig(t.TempDir())
		writeTestInitMarker(t, cfg.Storage.DataDir, "shamir", 3, 5)
		useAutoTPM(t, newSealingTPM2Strategy(t))

		_, barrier := openDataPlane(t, cfg, nil)
		require.Equal(t, []qrdbsdk.StrategyID{qrdbsdk.StrategyShamir}, strategyIDs(barrier))
		require.Equal(t, 3, barrier.Config().Shamir.Threshold)
		require.Equal(t, 5, barrier.Config().Shamir.TotalShares)
	})

	// The marker still says none: a re-wrap changes the root key, not it.
	for _, marker := range []string{"", "none"} {
		t.Run("passphrase root key, marker "+marker, func(t *testing.T) {
			cfg := autoSealConfig(t.TempDir())
			useAutoTPM(t, nil)
			recorded := initializeDataPlane(t, cfg, testCredentials(t))
			if marker != "" {
				writeTestInitMarker(t, cfg.Storage.DataDir, marker, 0, 0)
			}
			tpm := newSealingTPM2Strategy(t)
			useAutoTPM(t, tpm)

			_, barrier := openDataPlane(t, cfg, nil)
			require.Equal(t, passphraseOnly, strategyIDs(barrier))
			require.Equal(t, recorded, sealedBlob(t, barrier))
			require.NoError(t, barrier.Unseal(ctx, testCredentials(t)))
			require.Zero(t, tpm.seals)
		})
	}

	t.Run("tpm2 root key and a TPM", func(t *testing.T) {
		cfg := autoSealConfig(t.TempDir())
		useAutoTPM(t, newSealingTPM2Strategy(t))
		initializeDataPlane(t, cfg, qrdbsdk.Credentials{})
		writeTestInitMarker(t, cfg.Storage.DataDir, "passphrase", 0, 0)

		_, barrier := openDataPlane(t, cfg, nil)
		require.Equal(t, []qrdbsdk.StrategyID{xkmssdk.StrategyTPM2}, strategyIDs(barrier))
		require.NoError(t, barrier.Unseal(ctx, qrdbsdk.Credentials{}))
	})
}

func TestDataPlaneBarrier_AutoChoosesWithoutARecord(t *testing.T) {
	t.Run("TPM present", func(t *testing.T) {
		useAutoTPM(t, newSealingTPM2Strategy(t))
		_, barrier := openDataPlane(t, autoSealConfig(t.TempDir()), nil)
		require.Equal(t, []qrdbsdk.StrategyID{xkmssdk.StrategyTPM2}, strategyIDs(barrier))
	})
	t.Run("no TPM", func(t *testing.T) {
		useAutoTPM(t, nil)
		_, barrier := openDataPlane(t, autoSealConfig(t.TempDir()), nil)
		require.Equal(t, []qrdbsdk.StrategyID{qrdbsdk.StrategyPassphrase}, strategyIDs(barrier))
	})
}

func TestDataPlaneBarrier_RecordedTPMAbsentStaysSealed(t *testing.T) {
	ctx := context.Background()
	cfg := autoSealConfig(t.TempDir())
	useAutoTPM(t, newSealingTPM2Strategy(t))
	recorded := initializeDataPlane(t, cfg, qrdbsdk.Credentials{})
	useAutoTPM(t, nil)

	var logged bytes.Buffer
	svc, barrier := openDataPlane(t, cfg, slog.New(slog.NewJSONHandler(&logged, nil)))
	require.Contains(t, logged.String(), `"level":"ERROR"`)
	require.Contains(t, logged.String(), (&RecordedStrategyUnavailableError{Strategy: xkmssdk.StrategyTPM2}).Error())
	require.NotContains(t, logged.String(), `"strategy":"passphrase"`)

	require.True(t, barrier.IsSealed())
	status, err := svc.BarrierStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, string(xkmssdk.StrategyTPM2), status.Strategy)

	creds := testCredentials(t)
	require.Error(t, barrier.Unseal(ctx, creds))
	require.Error(t, barrier.Initialize(ctx, creds))
	require.True(t, barrier.IsSealed())
	require.Equal(t, recorded, sealedBlob(t, barrier), "the stored root key must not change")
}

// TestDataPlaneBarrier_UnreadableRootKeyStaysSealed: a stored root key that
// names no strategy is not a fresh data dir, so auto chooses nothing for it.
func TestDataPlaneBarrier_UnreadableRootKeyStaysSealed(t *testing.T) {
	ctx := context.Background()
	cfg := autoSealConfig(t.TempDir())
	store, err := newSealStoreFn(filepath.Join(cfg.Storage.DataDir, "seal"))
	require.NoError(t, err)
	require.NoError(t, qrdbsdk.NewStorageAdapter(store).Put(ctx, "root-key", []byte("not a sealed root key")))
	require.NoError(t, store.Close())
	tpm := newSealingTPM2Strategy(t)
	useAutoTPM(t, tpm)

	_, barrier := openDataPlane(t, cfg, nil)
	require.NotContains(t, strategyIDs(barrier), xkmssdk.StrategyTPM2)
	require.Error(t, barrier.Unseal(ctx, qrdbsdk.Credentials{}))
	require.Error(t, barrier.Initialize(ctx, testCredentials(t)))
	require.True(t, barrier.IsSealed())
	require.Zero(t, tpm.seals)
}

// TestInitDataPlaneEncryptor_RecordedTPMAbsentKeepsTheBarrier: a missing
// barrier would open the stores in plaintext, so there must be one.
func TestInitDataPlaneEncryptor_RecordedTPMAbsentKeepsTheBarrier(t *testing.T) {
	cfg := autoSealConfig(t.TempDir())
	useAutoTPM(t, newSealingTPM2Strategy(t))
	initializeDataPlane(t, cfg, qrdbsdk.Credentials{})
	useAutoTPM(t, nil)

	s := &Server{config: cfg, logger: buildTestLogger(t)}
	require.NoError(t, s.initDataPlaneEncryptor())
	t.Cleanup(func() { _ = s.dataPlaneBarrierCloser.Close() })
	require.NotNil(t, s.dataPlaneBarrier.Load())
	require.True(t, s.dataPlaneBarrier.Load().IsSealed())
}
