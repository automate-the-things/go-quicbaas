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
	"errors"
	"strings"
	"time"

	qrdbseal "github.com/jeremyhahn/go-qrdb/pkg/seal"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"

	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// sshStoreKeyPrefix namespaces the SSH key store inside the platform shard's
// system keyspace, which tenant KV operations cannot reach.
const sshStoreKeyPrefix = "__sys:ssh/"

// sshStoreMigrationTimeout bounds the one-time move of a legacy plaintext SSH
// store into the sealed store at boot.
const sshStoreMigrationTimeout = 2 * time.Minute

// SSHStoreNotSealedError reports that the node has no SSH key store: its data
// plane is not barrier-sealed and no remote xkmsd is configured. Private keys
// are never kept on the filesystem, so there is no other place to hold them.
type SSHStoreNotSealedError struct{}

// Error implements the error interface.
func (e *SSHStoreNotSealedError) Error() string {
	return "server: no ssh key store: the node's data plane is not barrier-sealed (seal is disabled) and xkms.url names no remote xkmsd"
}

// SSHStoreBuildError wraps a failure composing the SSH key store client. Op
// names the stage that failed.
type SSHStoreBuildError struct {
	Op  string
	Err error
}

// Error implements the error interface.
func (e *SSHStoreBuildError) Error() string {
	return "server: ssh key store: " + e.Op + ": " + e.Err.Error()
}

// Unwrap returns the underlying failure.
func (e *SSHStoreBuildError) Unwrap() error { return e.Err }

// SSHStoreMigrationError reports that the pre-DAO SSH records in the sealed
// keyspace under Source could not all be moved into the go-qrdb DAO catalogs.
// The boot stops rather than serve SSH with keys missing; records that failed
// stay in place and the next boot retries them.
type SSHStoreMigrationError struct {
	Source string
	Err    error
}

// Error implements the error interface.
func (e *SSHStoreMigrationError) Error() string {
	return "server: migrate legacy ssh store " + e.Source + ": " + e.Err.Error()
}

// Unwrap returns the underlying failure.
func (e *SSHStoreMigrationError) Unwrap() error { return e.Err }

// buildSSHClient composes the client behind Security().SSH(), mirroring
// xkmsd's own SSH wiring:
//
//   - xkms.url set: the REST client for that remote xkmsd, which holds the
//     keys in its own sealed storage.
//   - otherwise: the embedded go-xkms client over go-xkms's go-qrdb DAO
//     stores on the node's barrier-sealed platform shard. Its backend
//     provider mints and signs backend-backed keys on the registered xkms
//     crypto backends. Records the pre-DAO stores kept in the sealed
//     keyspace are migrated in first (go-xkms MigrateLegacyStores).
//
// A node whose data plane is not barrier-sealed gets no client (nil, nil). Its
// SSH verbs fail closed with *service.SSHNotConfiguredError.
func (s *Server) buildSSHClient() (xkmsssh.Client, error) {
	if url := strings.TrimSpace(s.config.XKMS.URL); url != "" {
		client, err := xkmsssh.NewREST(xkmsssh.RESTOptions{
			BaseURL:   url,
			AuthToken: strings.TrimSpace(s.config.XKMS.Token),
		})
		if err != nil {
			return nil, &SSHStoreBuildError{Op: "remote xkmsd client", Err: err}
		}
		return client, nil
	}

	shard, err := s.sshPlatformShard()
	var notSealed *SSHStoreNotSealedError
	if errors.As(err, &notSealed) {
		s.reportUnservedSSHStore(err)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// go-xkms keeps the SSH stores in go-qrdb DAO catalogs; the records the
	// pre-DAO stores kept in the sealed keyspace move there before the stores
	// serve.
	daos := qrdbsdk.NewClientDAOFactory(shard)
	if err := s.migrateLegacySSHStore(shard, daos); err != nil {
		return nil, err
	}
	stores, err := xkmsssh.NewStores(daos)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "stores", Err: err}
	}
	provider, err := xkmsssh.NewBackendProvider(resolveSSHKeyProvider)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "backend provider", Err: err}
	}
	client, err := xkmsssh.NewEmbedded(xkmsssh.EmbeddedOptions{Stores: stores, BackendProvider: provider})
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "embedded client", Err: err}
	}
	s.logger.Info("SSH key store served from barrier-sealed storage")
	return client, nil
}

// sshPlatformShard returns the platform shard client the SSH stores live on.
// The node encrypts its data plane at rest with the barrier exactly when it
// has one, and it has one exactly when its BarrierRegistry is set; without it
// there is no SSH store.
func (s *Server) sshPlatformShard() (*qrdbsdk.Client, error) {
	node := s.getQRDBNode()
	if node == nil || node.BarrierRegistry() == nil {
		return nil, &SSHStoreNotSealedError{}
	}
	if s.qrdbClient == nil {
		return nil, &SSHStoreBuildError{Op: "platform shard client", Err: &QRDBClientNotInitializedError{}}
	}
	shard, err := s.qrdbClient.ForShard(qbshards.PlatformShardID)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "platform shard client", Err: err}
	}
	return shard, nil
}

// sshLegacyBackend is the sealed keyspace the pre-DAO SSH stores wrote
// through: the platform shard's KV under sshStoreKeyPrefix. Its keys keep each
// tenant's "{tenant}/" prefix, so it is the unpartitioned source
// MigrateLegacyStores takes. go-qrdb's namespaced view gives the same keys as
// the old prefix view, which MigrateLegacyStores refuses by type.
func sshLegacyBackend(shard *qrdbsdk.Client) xkmssdk.StorageBackend {
	return qrdbseal.NewNamespacedBackend(sshStoreKeyPrefix, xkmssdk.NewQRDBStorageBackend(shard.KV()))
}

// migrateLegacySSHStore moves the records the pre-DAO SSH stores kept in the
// sealed keyspace into the DAO catalogs of daos through go-xkms, logging what
// moved. It is idempotent: once everything has moved it migrates nothing.
func (s *Server) migrateLegacySSHStore(shard *qrdbsdk.Client, daos *qrdbsdk.DAOFactory) error {
	ctx, cancel := context.WithTimeout(context.Background(), sshStoreMigrationTimeout)
	defer cancel()

	report, err := xkmsssh.MigrateLegacyStores(ctx, sshLegacyBackend(shard), daos)
	if err != nil {
		return &SSHStoreMigrationError{Source: sshStoreKeyPrefix, Err: err}
	}
	if report.Migrated == 0 && report.Skipped == 0 {
		return nil
	}
	s.logger.WithFields(map[string]interface{}{
		"source":   sshStoreKeyPrefix,
		"migrated": report.Migrated,
		"skipped":  report.Skipped,
	}).Info("SSH key store records migrated into the go-qrdb DAO catalogs")
	return nil
}

// reportUnservedSSHStore logs why the node has no SSH key store.
func (s *Server) reportUnservedSSHStore(cause error) {
	s.logger.WithError(cause).Warn("SSH key store unavailable: every SSH verb fails with ssh-not-configured")
}

// resolveSSHKeyProvider returns the crypto KeyProvider of a registered xkms
// backend, so backend-backed SSH keys are minted and signed on that backend.
func resolveSSHKeyProvider(_ context.Context, backendID string) (xkmssdk.KeyProvider, error) {
	backend, err := dbxkms.GetBackend(backendID)
	if err != nil {
		return nil, err
	}
	return backend.KeyProvider(), nil
}
