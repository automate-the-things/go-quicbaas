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
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/standalone"
	knownhosts "github.com/jeremyhahn/go-xkms/pkg/ssh/known_hosts"
	sshscope "github.com/jeremyhahn/go-xkms/pkg/ssh/scope"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

const (
	legacyPinOwner = "alice"
	legacyPinHost  = "git.example.com"
	// legacyPinPath is where the pre-DAO known_hosts store kept alice's pin,
	// below the platform shard's __sys:ssh/ keyspace.
	legacyPinPath = "ssh/users/" + legacyPinOwner + "/known_hosts/" + legacyPinHost
)

func newSSHStoreTestServer(t *testing.T, xkms config.XKMSConfig) *Server {
	t.Helper()
	return &Server{
		config: &config.Config{XKMS: xkms},
		logger: buildTestLogger(t),
	}
}

// newSSHStoreTestShard returns a go-qrdb client over an in-process,
// in-memory node, standing in for the platform shard.
func newSSHStoreTestShard(t *testing.T) *qrdbsdk.Client {
	t.Helper()
	srv, err := standalone.NewServer(context.Background(), &standalone.ServerConfig{Backend: qrdbsdk.BackendMemory})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	return srv.Client()
}

// seedLegacySSHPin writes alice's host-key pin the way the pre-DAO
// known_hosts store did: its JSON, straight into the shard's KV under
// __sys:ssh/. It returns the pinned fingerprint.
func seedLegacySSHPin(t *testing.T, shard *qrdbsdk.Client) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sshPub, err := gossh.NewPublicKey(pub)
	require.NoError(t, err)
	pin := &knownhosts.Pin{
		Host:        legacyPinHost,
		Fingerprint: gossh.FingerprintSHA256(sshPub),
		Algorithm:   sshPub.Type(),
		Scope:       sshscope.User,
		Owner:       legacyPinOwner,
		AddedAt:     time.Now().UTC().Truncate(time.Second),
		Source:      knownhosts.SourceManual,
	}
	data, err := json.Marshal(pin)
	require.NoError(t, err)
	raw := xkmssdk.NewQRDBStorageBackend(shard.KV())
	require.NoError(t, raw.Put(context.Background(), sshStoreKeyPrefix+legacyPinPath, data))
	return pin.Fingerprint
}

func TestBuildSSHClient_RemoteXKMSD(t *testing.T) {
	s := newSSHStoreTestServer(t, config.XKMSConfig{URL: " https://xkmsd.example.internal:8443 ", Token: "t"})

	client, err := s.buildSSHClient()
	require.NoError(t, err)
	require.NotNil(t, client)
	require.NoError(t, client.Close())
}

// TestBuildSSHClient_UnsealedNodeFailsClosed proves a node with no barrier
// gets no SSH store: nothing is migrated into, or served from, unsealed
// storage.
func TestBuildSSHClient_UnsealedNodeFailsClosed(t *testing.T) {
	s := newSSHStoreTestServer(t, config.XKMSConfig{})

	client, err := s.buildSSHClient()
	require.NoError(t, err)
	assert.Nil(t, client, "an unsealed node must have no SSH key store")
}

func TestSSHPlatformShard_NoBarrier(t *testing.T) {
	s := newSSHStoreTestServer(t, config.XKMSConfig{})

	shard, err := s.sshPlatformShard()
	assert.Nil(t, shard)
	var notSealed *SSHStoreNotSealedError
	require.ErrorAs(t, err, &notSealed)
}

// TestMigrateLegacySSHStore_MovesIntoDAOCatalogs proves a record the pre-DAO
// stores wrote under __sys:ssh/ is served by the DAO stores after migration
// and its old key is gone.
func TestMigrateLegacySSHStore_MovesIntoDAOCatalogs(t *testing.T) {
	ctx := context.Background()
	shard := newSSHStoreTestShard(t)
	fingerprint := seedLegacySSHPin(t, shard)
	s := newSSHStoreTestServer(t, config.XKMSConfig{})
	daos := qrdbsdk.NewClientDAOFactory(shard)

	require.NoError(t, s.migrateLegacySSHStore(shard, daos))

	stores, err := xkmsssh.NewStores(daos)
	require.NoError(t, err)
	got, err := stores.KnownHosts.Get(ctx, sshscope.User, legacyPinOwner, legacyPinHost)
	require.NoError(t, err)
	assert.Equal(t, fingerprint, got.Fingerprint)

	_, err = sshLegacyBackend(shard).Get(ctx, legacyPinPath)
	assert.Error(t, err, "the migrated record must be deleted from the legacy keyspace")
}

// TestMigrateLegacySSHStore_SecondStartMigratesNothing proves the migration
// is idempotent: a second start moves nothing and still serves the record.
func TestMigrateLegacySSHStore_SecondStartMigratesNothing(t *testing.T) {
	ctx := context.Background()
	shard := newSSHStoreTestShard(t)
	fingerprint := seedLegacySSHPin(t, shard)
	s := newSSHStoreTestServer(t, config.XKMSConfig{})
	daos := qrdbsdk.NewClientDAOFactory(shard)
	require.NoError(t, s.migrateLegacySSHStore(shard, daos))

	require.NoError(t, s.migrateLegacySSHStore(shard, daos))
	report, err := xkmsssh.MigrateLegacyStores(ctx, sshLegacyBackend(shard), daos)
	require.NoError(t, err)
	assert.Zero(t, report.Migrated)
	assert.Zero(t, report.Skipped)
	assert.Zero(t, report.Failed)

	stores, err := xkmsssh.NewStores(daos)
	require.NoError(t, err)
	got, err := stores.KnownHosts.Get(ctx, sshscope.User, legacyPinOwner, legacyPinHost)
	require.NoError(t, err)
	assert.Equal(t, fingerprint, got.Fingerprint)
}

func TestMigrateLegacySSHStore_NoLegacyStore(t *testing.T) {
	shard := newSSHStoreTestShard(t)
	s := newSSHStoreTestServer(t, config.XKMSConfig{})

	require.NoError(t, s.migrateLegacySSHStore(shard, qrdbsdk.NewClientDAOFactory(shard)))
}

// TestMigrateLegacySSHStore_FailureStopsTheBoot proves a record that cannot
// be migrated stops the boot with *SSHStoreMigrationError naming the legacy
// source, and stays in place for a later start to retry.
func TestMigrateLegacySSHStore_FailureStopsTheBoot(t *testing.T) {
	ctx := context.Background()
	shard := newSSHStoreTestShard(t)
	raw := xkmssdk.NewQRDBStorageBackend(shard.KV())
	require.NoError(t, raw.Put(ctx, sshStoreKeyPrefix+legacyPinPath, []byte("not a pin")))
	s := newSSHStoreTestServer(t, config.XKMSConfig{})

	err := s.migrateLegacySSHStore(shard, qrdbsdk.NewClientDAOFactory(shard))
	var migrationErr *SSHStoreMigrationError
	require.ErrorAs(t, err, &migrationErr)
	assert.Equal(t, sshStoreKeyPrefix, migrationErr.Source)
	var failed *xkmsssh.MigrateRecordsFailedError
	require.ErrorAs(t, err, &failed)

	_, err = sshLegacyBackend(shard).Get(ctx, legacyPinPath)
	assert.NoError(t, err, "a record that failed to migrate must stay in the legacy keyspace")
}

func TestResolveSSHKeyProvider_UnknownBackend(t *testing.T) {
	provider, err := resolveSSHKeyProvider(context.Background(), "no-such-backend")
	assert.Nil(t, provider)
	require.Error(t, err)
}

func TestSSHStoreErrorMessages(t *testing.T) {
	cause := errors.New("boom")
	tests := []struct {
		name  string
		err   error
		want  string
		cause error
	}{
		{name: "not sealed", err: &SSHStoreNotSealedError{}, want: "not barrier-sealed"},
		{name: "build", err: &SSHStoreBuildError{Op: "sealed storage", Err: cause}, want: "sealed storage: boom", cause: cause},
		{name: "migration", err: &SSHStoreMigrationError{Source: sshStoreKeyPrefix, Err: cause}, want: sshStoreKeyPrefix + ": boom", cause: cause},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Contains(t, tt.err.Error(), tt.want)
			if tt.cause != nil {
				assert.ErrorIs(t, tt.err, tt.cause)
			}
		})
	}
}
