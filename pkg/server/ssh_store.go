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

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"

	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// sshStoreKeyPrefix namespaces the SSH key store inside the platform shard's
// system keyspace, which tenant KV operations cannot reach.
const sshStoreKeyPrefix = "__sys:ssh/"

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

// buildSSHClient composes the client behind Security().SSH(), mirroring
// xkmsd's own SSH wiring:
//
//   - xkms.url set: the REST client for that remote xkmsd, which holds the
//     keys in its own sealed storage.
//   - otherwise: the embedded go-xkms client over the node's barrier-sealed
//     platform keyspace. Its backend provider mints and signs backend-backed
//     keys on the registered xkms crypto backends.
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

	sealed, err := s.sshSealedBackend()
	var notSealed *SSHStoreNotSealedError
	if errors.As(err, &notSealed) {
		s.logger.WithError(err).Warn("SSH key store unavailable: every SSH verb fails with ssh-not-configured")
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	provider, err := xkmsssh.NewBackendProvider(resolveSSHKeyProvider)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "backend provider", Err: err}
	}
	stores, err := sshStoresOver(sealed)
	if err != nil {
		return nil, err
	}
	client, err := xkmsssh.NewEmbedded(xkmsssh.EmbeddedOptions{Stores: stores, BackendProvider: provider})
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "embedded client", Err: err}
	}
	s.logger.Info("SSH key store served from barrier-sealed storage")
	return client, nil
}

// sshSealedBackend returns the SSH store's storage: the platform shard's
// replicated, barrier-encrypted keyspace under sshStoreKeyPrefix. The node
// encrypts its data plane at rest with the barrier exactly when it has one,
// and it has one exactly when its BarrierRegistry is set.
func (s *Server) sshSealedBackend() (xkmssdk.StorageBackend, error) {
	node := s.getQRDBNode()
	if node == nil || node.BarrierRegistry() == nil {
		return nil, &SSHStoreNotSealedError{}
	}
	if s.qrdbClient == nil {
		return nil, &SSHStoreBuildError{Op: "platform shard client", Err: &QRDBClientNotInitializedError{}}
	}
	shardClient, err := s.qrdbClient.ForShard(qbshards.PlatformShardID)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "platform shard client", Err: err}
	}
	// The keyspace is the platform's, so its operations run as the system tenant.
	backend, err := xkmssdk.NewStoragePrefixBackend(xkmssdk.NewQRDBStorageBackend(newSystemKVClient(shardClient.KV())), sshStoreKeyPrefix)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "sealed storage", Err: err}
	}
	return backend, nil
}

// sshStoresOver builds the go-xkms SSH DAO stores over the sealed backend.
// The SSH stores use no secondary index, so the backend DAO factory's KV
// adapter serves them. The caller keeps ownership of sealed.
func sshStoresOver(sealed xkmssdk.StorageBackend) (*xkmsssh.Stores, error) {
	daos, err := xkmssdk.NewBackendDAOFactory(sealed)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "ssh stores", Err: err}
	}
	stores, err := xkmsssh.NewStores(daos)
	if err != nil {
		return nil, &SSHStoreBuildError{Op: "ssh stores", Err: err}
	}
	return stores, nil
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
