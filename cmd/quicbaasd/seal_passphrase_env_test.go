package main

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
)

// errStopBeforeServe stops runDaemon at server construction, after it has
// chosen every option the server is built with.
var errStopBeforeServe = errors.New("stop before serve")

// TestRunDaemon_IgnoresSealPassphraseEnv proves the daemon reads no seal
// credential from the environment (docs/SPEC.md, node-package; ruling 2112):
// with QUICBAAS_SEAL_PASSPHRASE set, runDaemon still builds the server with no
// option at all, so no passphrase reaches the node and it starts under
// seal.strategy auto.
func TestRunDaemon_IgnoresSealPassphraseEnv(t *testing.T) {
	log = createTestLogger(t)
	t.Setenv("QUICBAAS_SEAL_PASSPHRASE", "a-passphrase-that-must-not-be-read")

	cfg = config.Default()
	cfg.Storage.DataDir = t.TempDir()
	cfg.Storage.WALDir = filepath.Join(cfg.Storage.DataDir, "wal")
	cfg.Server.Unix.Enabled = false
	cfg.Server.Shards = nil
	cfg.Server.EntityShardPins = nil
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "auto"

	var (
		called  bool
		gotOpts []server.ServerOption
	)
	orig := newDaemonServer
	t.Cleanup(func() { newDaemonServer = orig })
	newDaemonServer = func(c *config.Config, opts ...server.ServerOption) (*server.Server, error) {
		called = true
		gotOpts = opts
		return nil, errStopBeforeServe
	}

	err := runDaemon("test-seal-passphrase-env")
	require.ErrorIs(t, err, errStopBeforeServe)
	require.True(t, called, "runDaemon never built the server")
	require.Empty(t, gotOpts, "runDaemon passed a server option; the seal passphrase env must not reach the node")
}
