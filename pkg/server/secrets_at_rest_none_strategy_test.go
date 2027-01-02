//go:build !integration

package server

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
)

// TestStartSecrets_NoneStrategyRefuses: a running node whose seal is enabled
// with the strategy none has a barrier service and is not sealed, but encrypts
// nothing, so it refuses to store and to read a secret value.
func TestStartSecrets_NoneStrategyRefuses(t *testing.T) {
	cfg := &config.Config{}
	cfg.Storage.Backend = config.StorageBackendMemory
	cfg.Storage.DataDir = t.TempDir()
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = string(qrdbsdk.StrategyNone)
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)

	ctx := context.Background()
	require.False(t, srv.qrdbNode.IsSealed(), "a node with the strategy none starts unsealed")
	barrier := srv.nodeBarrier()
	require.NotNil(t, barrier, "the node has a barrier service")
	status, err := barrier.BarrierStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, string(qrdbsdk.StrategyNone), status.Strategy)

	require.NoError(t, srv.startSecrets())
	m := srv.secretsManager
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"store", func() error {
			return m.Store(ctx, "app/db", map[string][]byte{"password": []byte("v")}, nil)
		}},
		{"ensure", func() error {
			_, _, err := m.EnsureSecret(ctx, "app/db", &secrets.SecretSpec{Length: 32, Encoding: secrets.EncodingHex})
			return err
		}},
		{"roll back", func() error { return m.Rollback(ctx, "app/db", 1) }},
		{"get", func() error {
			_, _, err := m.Get(ctx, "app/db")
			return err
		}},
		{"get a version", func() error {
			_, _, err := m.GetVersion(ctx, "app/db", 1)
			return err
		}},
		{"list", func() error {
			_, err := m.List(ctx, "app/")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			require.ErrorIs(t, err, secrets.ErrAtRestEncryptionRequired)
			assert.Equal(t, pkgerrors.ErrPreconditionFailed, pkgerrors.Code(err))
			assert.ErrorContains(t, err, "seal.enabled")
		})
	}

	_, err = m.ListVersions(ctx, "app/db")
	require.ErrorIs(t, err, secrets.ErrSecretNotFound, "a refused call stored a secret")
}
