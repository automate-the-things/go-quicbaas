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

// Package secrets provides secret storage and retrieval functionality for QuicBaaS.
package secrets

import (
	"context"
	stderrors "errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Manager provides a unified interface for secrets management operations.
// It wraps a backend and implements the interfaces.SecretsManager interface.
type Manager struct {
	backend Backend
	logger  interfaces.Logger

	// locker is the optional distributed lock service used by
	// EnsureSecret to serialize concurrent generate-or-read critical
	// sections across processes and cluster nodes. When the Manager is
	// configured with a Locker (typical for production), EnsureSecret
	// acquires a per-path lock via lock.Service.TryLock before reading
	// or generating a secret. This works identically on standalone
	// Pebble backends and Raft-replicated clusters because the lock
	// service composes only generic TransactionServicer / LeaseServicer
	// / MVCCKVServicer primitives that both backends implement.
	//
	// When locker is nil, EnsureSecret falls back to a PROCESS-LOCAL
	// mutex (ensureMu) keyed by path. That is ONLY safe in single-
	// process embedded test deployments. Cluster setups MUST pass a
	// non-nil locker via ManagerOptions.Locker or EnsureSecret calls
	// will race between replicas.
	locker qrdbsdk.Locker

	// atRestEncrypted reports that the node's barrier encrypts what the backend stores; when false every secret write and read is refused.
	atRestEncrypted bool

	// ensureMu protects the process-local fallback path inside
	// EnsureSecret. Keyed by secret path. Only used when locker == nil.
	ensureMu sync.Map

	// maxVersions is ManagerOptions.MaxVersions; 0 keeps every version.
	maxVersions int
}

// ManagerOptions configures the secrets Manager.
type ManagerOptions struct {
	// Backend is the underlying secrets backend (required).
	Backend Backend

	// Logger for operation logging (optional).
	Logger interfaces.Logger

	// Locker is the distributed lock service used by EnsureSecret to
	// prevent concurrent generation of the same secret across processes
	// and cluster nodes. Strongly recommended in production. May be nil
	// in single-process embedded deployments (e.g. unit tests); see the
	// Manager.locker field docs for the consequences.
	Locker qrdbsdk.Locker

	// MaxVersions bounds how many versions of one secret the Manager
	// keeps (secrets.versioning.max_versions). After every successful
	// write through the Manager, versions older than the newest
	// MaxVersions are pruned when the backend implements VersionPruner.
	// 0 keeps every version.
	MaxVersions int

	// AtRestEncrypted must be true for the Manager to write or read secrets: the caller sets it only when a seal other than none protects the storage. The zero value refuses.
	AtRestEncrypted bool
}

// NewManager creates a new secrets Manager with the specified options.
func NewManager(opts *ManagerOptions) (*Manager, error) {
	if opts == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.NewManager",
			Err:  stderrors.New("options cannot be nil"),
		}
	}

	if opts.Backend == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.NewManager",
			Err:  stderrors.New("backend cannot be nil"),
		}
	}

	m := &Manager{
		backend:         opts.Backend,
		logger:          opts.Logger,
		locker:          opts.Locker,
		atRestEncrypted: opts.AtRestEncrypted,
	}
	if opts.MaxVersions > 0 {
		m.maxVersions = opts.MaxVersions
	}

	if m.logger != nil {
		m.logger.WithField("backend", m.backend.Type()).Info("Secrets Manager initialized")
	}

	return m, nil
}

// requireAtRestEncryption refuses the operation when no seal protects stored secrets.
func (m *Manager) requireAtRestEncryption(op string) error {
	if m.atRestEncrypted {
		return nil
	}
	return &errors.QBError{
		Code: errors.ErrPreconditionFailed,
		Op:   op,
		Err:  ErrAtRestEncryptionRequired,
	}
}

// ensureLockTTL is the TTL of the per-path lock held while EnsureSecret
// is generating and storing a new secret. Generate+Store is a few
// milliseconds at most; 10s is a safe upper bound that covers slow
// Raft commit latency or an unusually long backend store.
const ensureLockTTL = 10 * time.Second

// Store saves a secret at the specified path.
func (m *Manager) Store(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) error {
	if err := m.requireAtRestEncryption("Manager.Store"); err != nil {
		return err
	}
	if err := validateStoreArgs(ctx, "Manager.Store", path, data); err != nil {
		return err
	}

	if err := m.backend.Store(ctx, path, data, metadata); err != nil {
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.Store",
			Err:  err,
		}
	}

	m.enforceRetention(ctx, path)

	if m.logger != nil {
		m.logger.WithField("path", path).Info("Secret stored")
	}

	return nil
}

// BackendWithOptions defines backends that support encryption options.
type BackendWithOptions interface {
	StoreWithOptions(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, opts *interfaces.StoreOptions) error
}

// StoreWithOptions saves a secret with custom encryption options.
// If opts.TenantID is empty, it will be auto-populated from the context.
func (m *Manager) StoreWithOptions(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, opts *interfaces.StoreOptions) error {
	if err := m.requireAtRestEncryption("Manager.StoreWithOptions"); err != nil {
		return err
	}
	if err := validateStoreArgs(ctx, "Manager.StoreWithOptions", path, data); err != nil {
		return err
	}

	// Auto-populate TenantID from context if not explicitly set
	opts = m.enrichOptionsFromContext(ctx, opts)

	// Check if backend supports StoreWithOptions
	if backendWithOpts, ok := m.backend.(BackendWithOptions); ok {
		// Backend supports options, use it
		if err := backendWithOpts.StoreWithOptions(ctx, path, data, metadata, opts); err != nil {
			return &errors.QBError{
				Code: errors.ErrInternal,
				Op:   "Manager.StoreWithOptions",
				Err:  err,
			}
		}

		m.enforceRetention(ctx, path)

		// Log with options if logger exists
		if m.logger != nil {
			fields := map[string]interface{}{
				"path": path,
			}
			if opts != nil {
				if opts.TenantID != "" {
					fields["tenant_id"] = opts.TenantID
				}
				if opts.KeyIdentifier != "" {
					fields["key_identifier"] = opts.KeyIdentifier
				}
				if opts.Algorithm != "" {
					fields["algorithm"] = opts.Algorithm
				}
			}
			m.logger.WithFields(fields).Info("Secret stored with options")
		}

		return nil
	}

	// Fallback to regular Store if backend doesn't support options
	if m.logger != nil {
		m.logger.Debug("Backend does not support StoreWithOptions, using fallback Store")
	}

	if err := m.backend.Store(ctx, path, data, metadata); err != nil {
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.StoreWithOptions",
			Err:  err,
		}
	}

	m.enforceRetention(ctx, path)

	if m.logger != nil {
		m.logger.WithField("path", path).Info("Secret stored (options not supported by backend)")
	}

	return nil
}

// StoreVersion saves a secret as Store does and returns the version the
// backend assigned to this write. A backend that is not a VersionedBackend
// fails with ErrVersionNotReported: the version a writer is told must come
// from its own write (go-quicbaas#179).
func (m *Manager) StoreVersion(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	if err := m.requireAtRestEncryption("Manager.StoreVersion"); err != nil {
		return 0, err
	}
	if err := validateStoreArgs(ctx, "Manager.StoreVersion", path, data); err != nil {
		return 0, err
	}
	release, err := m.acquireWriteLock(ctx, path)
	if err != nil {
		return 0, &errors.QBError{Code: errors.ErrUnavailable, Op: "Manager.StoreVersion", Err: err}
	}
	defer release()
	return m.storeVersionLocked(ctx, path, data, metadata)
}

// storeVersionLocked is StoreVersion's write, run with the path's write
// lock held.
func (m *Manager) storeVersionLocked(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	backend, ok := m.backend.(VersionedBackend)
	if !ok {
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.StoreVersion",
			Err:  ErrVersionNotReported,
		}
	}
	version, err := backend.StoreVersion(ctx, path, data, metadata)
	if err != nil {
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.StoreVersion",
			Err:  err,
		}
	}
	m.enforceRetention(ctx, path)

	if m.logger != nil {
		m.logger.WithFields(map[string]interface{}{
			"path":    path,
			"version": version,
		}).Info("Secret stored")
	}

	return version, nil
}

// StoreVersionIfCurrent stores a new version only while expected is the
// secret's current, undeleted record (ConditionalVersionedBackend). A stale
// expectation is ErrWriteConflict; a backend that cannot condition its write
// refuses with ErrConditionalWriteUnsupported rather than writing blind.
// A conflict also matches ErrVersionConflict. The write runs under the
// per-path write lock every StoreVersion takes, so no versioned write
// through a Manager sharing the lock lands between the check and the store.
func (m *Manager) StoreVersionIfCurrent(ctx context.Context, path string, expected ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	if err := m.requireAtRestEncryption("Manager.StoreVersionIfCurrent"); err != nil {
		return 0, err
	}
	if err := validateStoreArgs(ctx, "Manager.StoreVersionIfCurrent", path, data); err != nil {
		return 0, err
	}
	release, err := m.acquireWriteLock(ctx, path)
	if err != nil {
		return 0, &errors.QBError{Code: errors.ErrUnavailable, Op: "Manager.StoreVersionIfCurrent", Err: err}
	}
	defer release()

	backend, ok := m.backend.(ConditionalVersionedBackend)
	if !ok {
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.StoreVersionIfCurrent",
			Err:  ErrConditionalWriteUnsupported,
		}
	}
	version, err := backend.StoreVersionIfCurrent(ctx, path, expected, data, metadata)
	if err != nil {
		// A stale expectation is a conflict the caller lost, not an
		// internal fault; the chain keeps errors.Is(err, ErrWriteConflict).
		code := errors.ErrInternal
		if stderrors.Is(err, ErrWriteConflict) {
			code = errors.ErrConflict
			err = fmt.Errorf("%w: %w", ErrVersionConflict, err)
		}
		return 0, &errors.QBError{
			Code: code,
			Op:   "Manager.StoreVersionIfCurrent",
			Err:  err,
		}
	}
	m.enforceRetention(ctx, path)

	if m.logger != nil {
		m.logger.WithFields(map[string]interface{}{
			"path":     path,
			"version":  version,
			"replaced": expected.Version,
		}).Info("Secret stored")
	}

	return version, nil
}

// StoreVersionIfAbsent stores a secret only while path has no current,
// undeleted record, and returns the version the backend assigned. A path that
// holds one is refused with an error that is both ErrVersionConflict and
// ErrWriteConflict, and nothing is stored.
func (m *Manager) StoreVersionIfAbsent(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	const op = "Manager.StoreVersionIfAbsent"
	if err := m.requireAtRestEncryption(op); err != nil {
		return 0, err
	}
	if err := validateStoreArgs(ctx, op, path, data); err != nil {
		return 0, err
	}
	release, err := m.acquireWriteLock(ctx, path)
	if err != nil {
		return 0, &errors.QBError{Code: errors.ErrUnavailable, Op: op, Err: err}
	}
	defer release()

	backend, ok := m.backend.(AbsentConditionalBackend)
	if !ok {
		return 0, &errors.QBError{Code: errors.ErrInternal, Op: op, Err: ErrConditionalWriteUnsupported}
	}
	version, err := backend.StoreVersionIfAbsent(ctx, path, data, metadata)
	if err != nil {
		code := errors.ErrInternal
		if stderrors.Is(err, ErrWriteConflict) {
			code = errors.ErrConflict
			err = fmt.Errorf("%w: %w", ErrVersionConflict, err)
		}
		return 0, &errors.QBError{Code: code, Op: op, Err: err}
	}
	m.enforceRetention(ctx, path)
	return version, nil
}

// StoreVersionWithOptions saves a secret as StoreWithOptions does and
// returns the version the backend assigned to this write. A backend that
// applies options (BackendWithOptions) cannot report that version, so it
// fails with ErrVersionNotReported rather than storing a write it cannot
// name; every other backend ignores the options, as StoreWithOptions'
// fallback does.
func (m *Manager) StoreVersionWithOptions(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, _ *interfaces.StoreOptions) (int, error) {
	if err := m.requireAtRestEncryption("Manager.StoreVersionWithOptions"); err != nil {
		return 0, err
	}
	if _, ok := m.backend.(BackendWithOptions); ok {
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.StoreVersionWithOptions",
			Err:  ErrVersionNotReported,
		}
	}
	return m.StoreVersion(ctx, path, data, metadata)
}

// validateStoreArgs refuses a write the backend must never see: an empty
// path, no data, or a context already done.
func validateStoreArgs(ctx context.Context, op, path string, data map[string][]byte) error {
	if path == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   op,
			Err:  ErrInvalidPath,
		}
	}

	if len(data) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   op,
			Err:  ErrEmptyData,
		}
	}

	if ctx.Err() != nil {
		return &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   op,
			Err:  ctx.Err(),
		}
	}
	return nil
}

// CurrentLifetime returns path's current lifetime (LifetimeReader), or ""
// when the path holds no record or the backend names no lifetimes. A
// conditional writer reads it before the record it acts on and carries it
// in ReadVersion.Lifetime.
func (m *Manager) CurrentLifetime(ctx context.Context, path string) (string, error) {
	if path == "" {
		return "", &errors.QBError{Code: errors.ErrInvalidInput, Op: "Manager.CurrentLifetime", Err: ErrInvalidPath}
	}
	if ctx.Err() != nil {
		return "", &errors.QBError{Code: errors.ErrTimeout, Op: "Manager.CurrentLifetime", Err: ctx.Err()}
	}
	reader, ok := m.backend.(LifetimeReader)
	if !ok {
		return "", nil
	}
	lifetime, err := reader.CurrentLifetime(ctx, path)
	if err != nil {
		return "", &errors.QBError{Code: errors.ErrInternal, Op: "Manager.CurrentLifetime", Err: err}
	}
	return lifetime, nil
}

// Get retrieves a secret from the specified path.
func (m *Manager) Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error) {
	if err := m.requireAtRestEncryption("Manager.Get"); err != nil {
		return nil, nil, err
	}
	if path == "" {
		return nil, nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.Get",
			Err:  ErrInvalidPath,
		}
	}

	if ctx.Err() != nil {
		return nil, nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.Get",
			Err:  ctx.Err(),
		}
	}

	data, metadata, err := m.backend.Get(ctx, path)
	if err != nil {
		if stderrors.Is(err, ErrSecretNotFound) {
			return nil, nil, &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   "Manager.Get",
				Err:  err,
			}
		}
		if stderrors.Is(err, ErrSecretDeleted) {
			return nil, nil, &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   "Manager.Get",
				Err:  err,
			}
		}
		return nil, nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.Get",
			Err:  err,
		}
	}

	return data, metadata, nil
}

// UseSecret exposes the value stored under key at path to fn for the duration
// of the call, and wipes every byte this call fetched — the requested value
// and its sibling fields alike — before returning, whether fn succeeds,
// fails, or panics.
//
// This is the GUARDED-USE read for credential material: the caller never
// receives the bytes, only a borrowed view whose lifetime is fn's call frame.
// fn MUST NOT retain value or any slice aliasing it beyond its own return —
// copy nothing out; after UseSecret returns, the backing array is zeroed.
// The wipe is safe because every Backend returns caller-owned copies from Get
// (deep-copied or freshly decoded), never live references to stored state.
//
// An absent path reports exactly as Get does (errors.Is ErrSecretNotFound); a
// record present without a nonempty value under key fails closed with
// ErrSecretKeyAbsent, and fn is never called. This wipes only this call's
// copies: custody of secret material across the rest of its lifetime (mint
// responses, transport headers) is the go-quicbaas#97 secure-buffer work.
func (m *Manager) UseSecret(ctx context.Context, path, key string, fn func(value []byte) error) error {
	if err := m.requireAtRestEncryption("Manager.UseSecret"); err != nil {
		return err
	}
	// VALIDATED BEFORE THE BACKEND IS TOUCHED (review 982): a nil callback
	// is malformed input on a credential-handling surface — a typed
	// refusal, never a fetch-wipe-panic.
	if fn == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.UseSecret",
			Err:  ErrNilCallback,
		}
	}
	data, _, err := m.Get(ctx, path)
	if err != nil {
		return err
	}
	defer func() {
		for _, v := range data {
			for i := range v {
				v[i] = 0
			}
		}
	}()
	value, ok := data[key]
	if !ok || len(value) == 0 {
		return &errors.QBError{
			Code: errors.ErrNotFound,
			Op:   "Manager.UseSecret",
			Err:  ErrSecretKeyAbsent,
		}
	}
	return fn(value)
}

// GetVersion retrieves a specific version of a secret.
func (m *Manager) GetVersion(ctx context.Context, path string, version int) (map[string][]byte, map[string]string, error) {
	if err := m.requireAtRestEncryption("Manager.GetVersion"); err != nil {
		return nil, nil, err
	}
	if path == "" {
		return nil, nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.GetVersion",
			Err:  ErrInvalidPath,
		}
	}

	if version < 1 {
		return nil, nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.GetVersion",
			Err:  ErrVersionMustBePositive,
		}
	}

	if ctx.Err() != nil {
		return nil, nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.GetVersion",
			Err:  ctx.Err(),
		}
	}

	data, metadata, err := m.backend.GetVersion(ctx, path, version)
	if err != nil {
		if stderrors.Is(err, ErrSecretNotFound) || stderrors.Is(err, ErrVersionNotFound) || stderrors.Is(err, ErrVersionDestroyed) {
			return nil, nil, &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   "Manager.GetVersion",
				Err:  err,
			}
		}
		return nil, nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.GetVersion",
			Err:  err,
		}
	}

	return data, metadata, nil
}

// List returns all secret paths matching the prefix.
func (m *Manager) List(ctx context.Context, prefix string) ([]string, error) {
	if err := m.requireAtRestEncryption("Manager.List"); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.List",
			Err:  ctx.Err(),
		}
	}

	paths, err := m.backend.List(ctx, prefix)
	if err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.List",
			Err:  err,
		}
	}

	return paths, nil
}

// Delete removes a secret (soft delete, keeps versions).
func (m *Manager) Delete(ctx context.Context, path string) error {
	if path == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.Delete",
			Err:  ErrInvalidPath,
		}
	}

	if ctx.Err() != nil {
		return &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.Delete",
			Err:  ctx.Err(),
		}
	}

	if err := m.backend.Delete(ctx, path); err != nil {
		if stderrors.Is(err, ErrSecretNotFound) {
			return &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   "Manager.Delete",
				Err:  err,
			}
		}
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.Delete",
			Err:  err,
		}
	}

	if m.logger != nil {
		m.logger.WithField("path", path).Info("Secret deleted")
	}

	return nil
}

// Destroy permanently removes all versions of a secret.
func (m *Manager) Destroy(ctx context.Context, path string) error {
	if path == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.Destroy",
			Err:  ErrInvalidPath,
		}
	}

	if ctx.Err() != nil {
		return &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.Destroy",
			Err:  ctx.Err(),
		}
	}

	if err := m.backend.Destroy(ctx, path); err != nil {
		if stderrors.Is(err, ErrSecretNotFound) {
			return &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   "Manager.Destroy",
				Err:  err,
			}
		}
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.Destroy",
			Err:  err,
		}
	}

	if m.logger != nil {
		m.logger.WithField("path", path).Info("Secret destroyed")
	}

	return nil
}

// ListVersions returns metadata for all versions of a secret.
func (m *Manager) ListVersions(ctx context.Context, path string) ([]*interfaces.SecretVersionMetadata, error) {
	if path == "" {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.ListVersions",
			Err:  ErrInvalidPath,
		}
	}

	if ctx.Err() != nil {
		return nil, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.ListVersions",
			Err:  ctx.Err(),
		}
	}

	versions, err := m.backend.ListVersions(ctx, path)
	if err != nil {
		if stderrors.Is(err, ErrSecretNotFound) {
			return nil, &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   "Manager.ListVersions",
				Err:  err,
			}
		}
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.ListVersions",
			Err:  err,
		}
	}

	// Convert from backend VersionMetadata to interfaces.SecretVersionMetadata
	result := make([]*interfaces.SecretVersionMetadata, len(versions))
	for i, v := range versions {
		result[i] = &interfaces.SecretVersionMetadata{
			Version:   v.Version,
			CreatedAt: v.CreatedAt,
			CreatedBy: v.CreatedBy,
			Deleted:   v.Deleted,
			DeletedAt: v.DeletedAt,
			Pruned:    v.Pruned,
		}
	}

	return result, nil
}

// RollbackVersion returns the version it stored. It restores a previous version as the current version.
func (m *Manager) RollbackVersion(ctx context.Context, path string, version int) (int, error) {
	if err := m.requireAtRestEncryption("Manager.Rollback"); err != nil {
		return 0, err
	}
	if path == "" {
		return 0, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.Rollback",
			Err:  ErrInvalidPath,
		}
	}

	if version < 1 {
		return 0, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.Rollback",
			Err:  ErrVersionMustBePositive,
		}
	}

	if ctx.Err() != nil {
		return 0, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.Rollback",
			Err:  ctx.Err(),
		}
	}

	backend, ok := m.backend.(RollbackVersioner)
	if !ok {
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.Rollback",
			Err:  ErrVersionNotReported,
		}
	}
	newVersion, err := backend.RollbackVersion(ctx, path, version)
	if err != nil {
		if stderrors.Is(err, ErrSecretNotFound) || stderrors.Is(err, ErrVersionNotFound) || stderrors.Is(err, ErrVersionDestroyed) {
			return 0, &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   "Manager.Rollback",
				Err:  err,
			}
		}
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.Rollback",
			Err:  err,
		}
	}

	if m.logger != nil {
		m.logger.WithFields(map[string]interface{}{
			"path":    path,
			"version": version,
			"stored":  newVersion,
		}).Info("Secret rolled back")
	}
	m.enforceRetention(ctx, path)

	return newVersion, nil
}

// Rollback restores a previous version as RollbackVersion does.
func (m *Manager) Rollback(ctx context.Context, path string, version int) error {
	_, err := m.RollbackVersion(ctx, path, version)
	return err
}

// PruneVersions removes every version of path older than the newest keep
// versions and reports how many it removed. It fails with
// ErrPruneUnsupported when the backend does not implement VersionPruner.
func (m *Manager) PruneVersions(ctx context.Context, path string, keep int) (int, error) {
	pruner, ok := m.backend.(VersionPruner)
	if !ok {
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.PruneVersions",
			Err:  ErrPruneUnsupported,
		}
	}
	removed, err := pruner.PruneVersions(ctx, path, keep)
	if err != nil {
		code := errors.ErrInternal
		switch {
		case stderrors.Is(err, ErrSecretNotFound):
			code = errors.ErrNotFound
		case stderrors.Is(err, ErrInvalidPath), stderrors.Is(err, ErrVersionMustBePositive):
			code = errors.ErrInvalidInput
		}
		return 0, &errors.QBError{Code: code, Op: "Manager.PruneVersions", Err: err}
	}
	if removed > 0 && m.logger != nil {
		m.logger.WithFields(map[string]interface{}{
			"path":    path,
			"removed": removed,
			"kept":    keep,
		}).Info("Secret versions pruned")
	}
	return removed, nil
}

// PruneVersionsIfCurrent prunes as PruneVersions does only while path's
// current record is expected (see ConditionalVersionPruner). A backend that
// cannot check that within its prune fails with ErrPruneUnsupported, so
// retention is never applied over a write it did not read.
func (m *Manager) PruneVersionsIfCurrent(ctx context.Context, path string, expected ReadVersion, keep int) (int, error) {
	pruner, ok := m.backend.(ConditionalVersionPruner)
	if !ok {
		return 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.PruneVersionsIfCurrent",
			Err:  ErrPruneUnsupported,
		}
	}
	removed, err := pruner.PruneVersionsIfCurrent(ctx, path, expected, keep)
	if err != nil {
		code := errors.ErrInternal
		switch {
		case stderrors.Is(err, ErrWriteConflict):
			code = errors.ErrConflict
		case stderrors.Is(err, ErrSecretNotFound):
			code = errors.ErrNotFound
		case stderrors.Is(err, ErrInvalidPath), stderrors.Is(err, ErrVersionMustBePositive):
			code = errors.ErrInvalidInput
		}
		return 0, &errors.QBError{Code: code, Op: "Manager.PruneVersionsIfCurrent", Err: err}
	}
	if removed > 0 && m.logger != nil {
		m.logger.WithFields(map[string]interface{}{
			"path":    path,
			"removed": removed,
			"kept":    keep,
		}).Info("Secret versions pruned")
	}
	return removed, nil
}

// enforceRetention prunes path to the configured MaxVersions after a
// successful write. The write already succeeded, so a failed prune is
// logged and retried by the next write rather than reported.
func (m *Manager) enforceRetention(ctx context.Context, path string) {
	if m.maxVersions <= 0 {
		return
	}
	if _, ok := m.backend.(VersionPruner); !ok {
		return
	}
	// A backing store that cannot arbitrate a prune (ErrPruneUnsupported)
	// keeps its history: retention is not enforceable there, not failing.
	if _, err := m.PruneVersions(ctx, path, m.maxVersions); err != nil && m.logger != nil && !stderrors.Is(err, ErrPruneUnsupported) {
		m.logger.WithFields(map[string]interface{}{
			"path":  path,
			"error": err.Error(),
		}).Warn("Secret version retention not enforced")
	}
}

// GetBackendType returns the backend type.
func (m *Manager) GetBackendType() string {
	return m.backend.Type()
}

// Close releases any resources held by the secrets manager.
func (m *Manager) Close() error {
	if m.logger != nil {
		m.logger.WithField("backend", m.backend.Type()).Info("Closing Secrets Manager")
	}

	if err := m.backend.Close(); err != nil {
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.Close",
			Err:  &SecretsSentinelCauseError{Sentinel: ErrCloseBackendFailed, Cause: err},
		}
	}

	return nil
}

// enrichOptionsFromContext auto-populates StoreOptions fields from context.
// If TenantID is not explicitly set in opts, it will be extracted from the context.
// This enables transparent multi-tenant encryption without requiring callers
// to manually specify the tenant ID.
func (m *Manager) enrichOptionsFromContext(ctx context.Context, opts *interfaces.StoreOptions) *interfaces.StoreOptions {
	// If opts is nil, create a new one
	if opts == nil {
		opts = &interfaces.StoreOptions{}
	}

	// Auto-populate TenantID from context if not explicitly set
	if opts.TenantID == "" {
		if tenantID, ok := tenantctx.Lookup(ctx); ok {
			opts.TenantID = tenantID
			if m.logger != nil {
				m.logger.WithField("tenant_id", tenantID).Debug("Auto-populated TenantID from context")
			}
		}
	}

	return opts
}

// TenantIDFromContext extracts the tenant ID from the context.
// This is a convenience method for callers who need the tenant ID.
func (m *Manager) TenantIDFromContext(ctx context.Context) string {
	tenantID, _ := tenantctx.Lookup(ctx) // comma-ok: "" reports that no tenant is bound
	return tenantID
}

// EnsureSecret returns the bytes stored at path, generating and
// persisting a fresh value on the FIRST call if no secret exists there.
// Subsequent calls return the same stable bytes. Concurrent callers
// racing on the same path are serialized via the distributed lock
// service so only one call actually generates — the others block until
// the first caller commits, then read the already-stored value.
//
// The generated return value reports whether THIS call produced the
// fresh value (true) or read an already-stored value (false). Exactly
// one caller in a racing set will see generated=true; the others see
// false. The flag is computed INSIDE the lock-held critical section so
// the reading is atomic with respect to the Get/Generate/Store
// transition — a caller who saw generated=true definitively wrote
// the bytes that every subsequent caller will read.
//
// This is the Vault-style generate-on-first-access primitive that the
// old AutoGenResolver pretended to provide but never did: the previous
// code generated fresh random bytes per call and returned different
// values every boot, leaving no way to bind a persistent secret to a
// configuration field. EnsureSecret is the real fix.
//
// Spec enforcement:
//
//   - First call ever at path: spec.Validate() → spec.Generate() → Store
//     with spec captured in metadata. Returns the generated bytes.
//
//   - Subsequent call with matching spec: Get → return stored bytes.
//     The spec comparison uses SecretSpec.Equal (length + encoding).
//
//   - Subsequent call with DIFFERENT spec: returns ErrSecretSpecMismatch
//     with no rotation. Caller must reconcile explicitly — this
//     prevents accidental secret rotation driven by a careless config
//     edit. To intentionally rotate, the operator Store()s a new value
//     (bumping the version) or Delete()s the secret first.
//
//   - Path previously populated by operator Store (no auto_generated
//     metadata marker): returns the stored bytes under
//     EnsureSecretDataKey if present, otherwise returns
//     ErrSecretNotFound-wrapped error indicating EnsureSecret cannot
//     adopt an operator-written secret with an unknown shape. Callers
//     should not mix paths between Store() and EnsureSecret().
//
// Distributed locking:
//
// When ManagerOptions.Locker was non-nil at construction, EnsureSecret
// acquires lock.LockOptions{Key: "secrets/ensure/"+path, TTL: 10s}
// before the read-or-generate critical section and releases on return.
// The key is scoped so unrelated paths do not contend. The lock works
// identically on standalone Pebble and Raft clusters because the qrdb
// lock service is composed of primitives both backends implement.
//
// When ManagerOptions.Locker was nil, EnsureSecret falls back to a
// process-local sync.Mutex keyed by path. This is ONLY safe in embedded
// single-process deployments. Cluster deployments without a configured
// Locker will produce undefined behavior on concurrent first-ever
// calls for the same path.
//
// The returned []byte is the raw value as the caller should consume
// it (for base64/hex/numeric encodings these are printable ASCII; for
// raw encoding these are binary bytes).
func (m *Manager) EnsureSecret(ctx context.Context, path string, spec *SecretSpec) (data []byte, generated bool, err error) {
	var version int
	return m.ensureSecret(ctx, path, spec, &version)
}

// EnsureSecretVersion is EnsureSecret that also returns the version of the
// value it returns, taken from the same backend read (or write) that
// supplied the bytes, so a concurrent rotation cannot pair the bytes of one
// version with the number of another. A backend that does not report the
// version of its write yields 0 for a generated value.
func (m *Manager) EnsureSecretVersion(ctx context.Context, path string, spec *SecretSpec) (data []byte, version int, generated bool, err error) {
	data, generated, err = m.ensureSecret(ctx, path, spec, &version)
	return data, version, generated, err
}

// ensureSecret is EnsureSecret, recording in *version the version of the
// value it returns.
// ensureSecretAttempts bounds how often EnsureSecret re-reads after losing
// its first write to a concurrent ensure (or any writer) on the same path.
const ensureSecretAttempts = 3

func (m *Manager) ensureSecret(ctx context.Context, path string, spec *SecretSpec, version *int) (data []byte, generated bool, err error) {
	if err := m.requireAtRestEncryption("Manager.EnsureSecret"); err != nil {
		return nil, false, err
	}
	if path == "" {
		return nil, false, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.EnsureSecret",
			Err:  ErrInvalidPath,
		}
	}
	if specErr := spec.Validate(); specErr != nil {
		return nil, false, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Manager.EnsureSecret",
			Err:  specErr,
		}
	}
	if ctx.Err() != nil {
		return nil, false, &errors.QBError{
			Code: errors.ErrTimeout,
			Op:   "Manager.EnsureSecret",
			Err:  ctx.Err(),
		}
	}

	// Acquire the lock. The distributed locker is preferred; the
	// local mutex is a last-resort fallback for embedded callers.
	release, lockErr := m.acquireEnsureLock(ctx, path)
	if lockErr != nil {
		return nil, false, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.EnsureSecret",
			Err:  lockErr,
		}
	}
	defer release()

	absent, ok := m.backend.(AbsentConditionalBackend)
	if !ok {
		return nil, false, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "Manager.EnsureSecret",
			Err:  fmt.Errorf("secrets: ensure %s: backend cannot condition its first write on the path's absence: %w", path, ErrConditionalWriteUnsupported),
		}
	}
	for attempt := 0; ; attempt++ {
		// Critical section (locked): try to read an existing value. A
		// stored secret with a matching spec is returned immediately
		// with generated=false. A stored secret with a DIFFERENT spec
		// is a hard error. A not-found error triggers the generate
		// path which returns generated=true.
		storedData, metadata, getErr := m.backend.Get(ctx, path)
		if getErr == nil {
			storedSpec, metaErr := specFromMetadata(metadata)
			if metaErr != nil {
				return nil, false, &errors.QBError{
					Code: errors.ErrInternal,
					Op:   "Manager.EnsureSecret",
					Err:  metaErr,
				}
			}
			if storedSpec == nil {
				return nil, false, &errors.QBError{
					Code: errors.ErrInvalidInput,
					Op:   "Manager.EnsureSecret",
					Err: stderrors.New(
						"secrets: path is populated by a non-auto-generated secret; " +
							"EnsureSecret will not adopt operator-managed values — " +
							"use Get() directly or choose a different path"),
				}
			}
			if !storedSpec.Equal(spec) {
				return nil, false, &errors.QBError{
					Code: errors.ErrInvalidInput,
					Op:   "Manager.EnsureSecret",
					Err: stderrors.Join(
						ErrSecretSpecMismatch,
						stderrors.New("stored spec length/encoding does not match caller's requested spec"),
					),
				}
			}
			value, ok := storedData[EnsureSecretDataKey]
			if !ok {
				return nil, false, &errors.QBError{
					Code: errors.ErrInternal,
					Op:   "Manager.EnsureSecret",
					Err: stderrors.New(
						"secrets: auto-generated secret is missing the canonical value key; " +
							"storage is corrupt for this path"),
				}
			}
			read, verErr := strconv.Atoi(metadata["version"])
			if verErr != nil || read < 1 {
				return nil, false, &errors.QBError{
					Code: errors.ErrInternal,
					Op:   "Manager.EnsureSecret",
					Err:  fmt.Errorf("secrets: ensured secret at %s reports no valid version %q: %w", path, metadata["version"], ErrVersionNotReported),
				}
			}
			*version = read
			if m.logger != nil {
				m.logger.WithField("path", path).Debug("Secret ensured (cache hit)")
			}
			return value, false, nil
		}

		// Any error other than NotFound / Deleted is fatal.
		if !stderrors.Is(getErr, ErrSecretNotFound) && !stderrors.Is(getErr, ErrSecretDeleted) {
			return nil, false, &errors.QBError{
				Code: errors.ErrInternal,
				Op:   "Manager.EnsureSecret",
				Err:  getErr,
			}
		}

		// Generate a fresh value per spec and persist. MaxSpecLength bounds
		// only a rotation's generation, not this provisioning.
		freshBytes, genErr := spec.Generate()
		if genErr != nil {
			return nil, false, &errors.QBError{
				Code: errors.ErrInternal,
				Op:   "Manager.EnsureSecret",
				Err:  genErr,
			}
		}

		newData := map[string][]byte{EnsureSecretDataKey: freshBytes}
		newMeta := specToMetadata(spec, nil)

		// The first value is published only while the path is still absent:
		// the lock above does not span nodes, and a concurrent ensure on
		// another node that published first must win, not be overwritten by
		// a second value. The loser reads and validates the winner's value.
		var storeErr error
		*version, storeErr = absent.StoreVersionIfAbsent(ctx, path, newData, newMeta)
		if storeErr != nil && stderrors.Is(storeErr, ErrWriteConflict) && attempt+1 < ensureSecretAttempts {
			clear(freshBytes)
			continue
		}
		if storeErr != nil {
			// Best-effort: zero the generated bytes on store failure so
			// we do not leak entropy up the stack as a misleading
			// success.
			for i := range freshBytes {
				freshBytes[i] = 0
			}
			return nil, false, &errors.QBError{
				Code: errors.ErrInternal,
				Op:   "Manager.EnsureSecret",
				Err:  storeErr,
			}
		}
		// A regeneration after a soft delete appends a version: max_versions
		// covers this write like every other Manager write.
		m.enforceRetention(ctx, path)

		if m.logger != nil {
			m.logger.WithField("path", path).
				WithField("encoding", spec.Encoding).
				WithField("length", spec.Length).
				Info("Secret ensured (generated + stored)")
		}

		return freshBytes, true, nil
	}
}

// acquireEnsureLock obtains the per-path serialization lock used by
// EnsureSecret. It prefers the configured distributed Locker and falls
// back to a process-local sync.Mutex only when no Locker was provided.
// The returned release function is always safe to call exactly once;
// it never returns an error because there is nothing the caller can do
// to recover a lost lock at that point.
func (m *Manager) acquireEnsureLock(ctx context.Context, path string) (func(), error) {
	if m.locker != nil {
		lockKey := "secrets/ensure/" + path
		acquired, err := m.locker.Lock(ctx, qrdbsdk.LockOptions{
			Key: lockKey,
			TTL: ensureLockTTL,
		})
		if err != nil {
			return nil, err
		}
		return func() {
			// Release using the acquired fencing token so any
			// concurrent TryLock caller that raced on the same
			// key sees the correct transition.
			if unlockErr := m.locker.Unlock(context.Background(), lockKey, acquired.FencingToken); unlockErr != nil {
				if m.logger != nil {
					m.logger.WithField("path", path).
						WithField("error", unlockErr.Error()).
						Warn("EnsureSecret: failed to release distributed lock")
				}
			}
		}, nil
	}

	// No distributed locker: fall back to a process-local mutex
	// keyed by path. This path is OK for single-process embedded
	// deployments (unit tests, embedded BaaS). Multi-process or
	// cluster deployments must pass a Locker via ManagerOptions.
	mu := m.processLocalMutexFor(path)
	mu.Lock()
	return func() { mu.Unlock() }, nil
}

// writeLockTTL is the lease of the per-path write lock every versioned
// write takes (acquireWriteLock). The lock is held for one read of the
// current version and one backend write, so the lease is sized to that, not
// to EnsureSecret's generate-and-store critical section. The backend write
// carries no fencing token (no Backend accepts one): a write that outlives
// the lease is no longer serialized against the next lock holder, and the
// lease is long enough that only a stalled backend reaches it.
const writeLockTTL = 30 * time.Second

// acquireWriteLock obtains the per-path lock that serializes versioned
// writes (StoreVersion and StoreVersionIfCurrent, so Store, Rotate,
// Rollback and status updates through them). Like acquireEnsureLock it
// prefers the distributed Locker, whose Lock blocks until the lock is free
// or ctx ends, and falls back to a process-local mutex. A Locker that fails
// fails the write (the caller reports ErrUnavailable) rather than writing
// unserialized. Its keys never collide with EnsureSecret's, which writes
// under its own lock.
func (m *Manager) acquireWriteLock(ctx context.Context, path string) (func(), error) {
	if m.locker != nil {
		lockKey := "secrets/write/" + path
		acquired, err := m.locker.Lock(ctx, qrdbsdk.LockOptions{
			Key: lockKey,
			TTL: writeLockTTL,
		})
		if err != nil {
			return nil, err
		}
		return func() {
			if unlockErr := m.locker.Unlock(context.Background(), lockKey, acquired.FencingToken); unlockErr != nil && m.logger != nil {
				m.logger.WithField("path", path).
					WithField("error", unlockErr.Error()).
					Warn("StoreVersion: failed to release distributed write lock")
			}
		}, nil
	}
	mu := m.processLocalMutexFor("write\x00" + path)
	mu.Lock()
	return func() { mu.Unlock() }, nil
}

// processLocalMutexFor returns the sync.Mutex associated with a given
// path in the process-local ensureMu map, creating one on first use.
// Each unique path gets its own mutex so EnsureSecret calls for
// unrelated paths do not block each other.
func (m *Manager) processLocalMutexFor(path string) *sync.Mutex {
	if v, ok := m.ensureMu.Load(path); ok {
		mu, ok := v.(*sync.Mutex)
		if !ok {
			panic("orchestration: ensureMu contains non-*sync.Mutex value")
		}
		return mu
	}
	fresh := &sync.Mutex{}
	actual, _ := m.ensureMu.LoadOrStore(path, fresh)
	mu, ok := actual.(*sync.Mutex)
	if !ok {
		panic("secrets: ensureMu LoadOrStore returned non-*sync.Mutex value")
	}
	return mu
}
