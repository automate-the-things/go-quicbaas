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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
)

// MemoryBackend is an in-memory secrets backend for development and testing.
// It supports versioning, soft deletes, and rollback operations.
// Note: This backend does NOT persist data - use for testing only.
type MemoryBackend struct {
	secrets map[string]*secretStore
	mu      sync.RWMutex
}

// secretStore holds all versions of a secret.
type secretStore struct {
	versions []*SecretEntry
	deleted  bool
	// latest is the last version number issued in this lifetime. Pruning
	// drops versions from versions, so a version number is not a slice
	// position.
	latest int
	// lifetime names this store (LifetimeReader): drawn when the path is
	// first written, gone with the store when Destroy removes it.
	lifetime string
}

// find returns the entry numbered version, or nil when it was dropped.
func (s *secretStore) find(version int) *SecretEntry {
	for _, e := range s.versions {
		if e.Version == version {
			return e
		}
	}
	return nil
}

// isMemoryTombstone reports whether e is a pruned version: destroyed and
// holding no payload.
func isMemoryTombstone(e *SecretEntry) bool {
	return e.Deleted && e.Data == nil && e.Metadata == nil
}

// NewMemoryBackend creates a new in-memory secrets backend.
func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{
		secrets: make(map[string]*secretStore),
	}
}

// Store saves a secret at the specified path.
func (mb *MemoryBackend) Store(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) error {
	_, err := mb.StoreVersion(ctx, path, data, metadata)
	return err
}

// StoreVersion saves a secret as Store does and returns the version it
// assigned.
func (mb *MemoryBackend) StoreVersion(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	return mb.storeVersion(ctx, path, nil, data, metadata)
}

// StoreVersionIfCurrent stores a new version only while expected is the
// path's current, undeleted version; otherwise it stores nothing and returns
// ErrWriteConflict wrapping a *StaleVersionError.
func (mb *MemoryBackend) StoreVersionIfCurrent(ctx context.Context, path string, expected ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	if expected.Version <= 0 {
		return 0, staleReadError(expected, 0, false, false)
	}
	return mb.storeVersion(ctx, path, &expected, data, metadata)
}

// StoreVersionIfAbsent stores a new version only while path has no current,
// undeleted record; otherwise it stores nothing and returns ErrWriteConflict.
func (mb *MemoryBackend) StoreVersionIfAbsent(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	return mb.storeVersion(ctx, path, absentRead(), data, metadata)
}

// storeVersion is StoreVersion, conditional on the current version when
// expected is positive.
func (mb *MemoryBackend) storeVersion(ctx context.Context, path string, expected *ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	if path == "" {
		return 0, ErrInvalidPath
	}
	if len(data) == 0 {
		return 0, ErrEmptyData
	}

	mb.mu.Lock()
	defer mb.mu.Unlock()

	if expected != nil && expected.absent {
		if s, ok := mb.secrets[path]; ok && !s.deleted {
			return 0, staleReadError(*expected, s.latest, false, true)
		}
	} else if expected != nil {
		current, deleted := 0, false
		s, ok := mb.secrets[path]
		if ok {
			current, deleted = s.latest, s.deleted
		}
		if current != expected.Version || deleted {
			return 0, staleReadError(*expected, current, deleted, false)
		}
		if s.lifetime != expected.Lifetime {
			return 0, staleReadError(*expected, current, false, true)
		}
		// Destroy restarts the count: the record at the number must be the
		// one read, not a recreation's.
		if last := s.versions[len(s.versions)-1]; last.Deleted || !expected.holds(last.Data, last.Metadata) {
			return 0, staleReadError(*expected, current, false, true)
		}
	}

	// Create deep copy of data
	dataCopy := make(map[string][]byte, len(data))
	for k, v := range data {
		vCopy := make([]byte, len(v))
		copy(vCopy, v)
		dataCopy[k] = vCopy
	}

	// Create metadata copy
	var metadataCopy map[string]string
	if metadata != nil {
		metadataCopy = make(map[string]string, len(metadata))
		for k, v := range metadata {
			metadataCopy[k] = v
		}
	}

	now := time.Now()
	store, exists := mb.secrets[path]
	if !exists {
		lifetime, err := newLifetime()
		if err != nil {
			return 0, err
		}
		store = &secretStore{
			versions: make([]*SecretEntry, 0, 1),
			lifetime: lifetime,
		}
		mb.secrets[path] = store
	}

	// Create new version
	newVersion := store.latest + 1
	entry := &SecretEntry{
		Path:      path,
		Data:      dataCopy,
		Metadata:  metadataCopy,
		Version:   newVersion,
		Deleted:   false,
		CreatedAt: now,
		UpdatedAt: now,
		CreatedBy: auth.PrincipalFromContext(ctx),
	}

	store.versions = append(store.versions, entry)
	store.latest = newVersion
	store.deleted = false

	return newVersion, nil
}

// CurrentLifetime returns the lifetime of path's store (LifetimeReader), or
// "" when the path has none.
func (mb *MemoryBackend) CurrentLifetime(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if path == "" {
		return "", ErrInvalidPath
	}
	mb.mu.RLock()
	defer mb.mu.RUnlock()
	if store, ok := mb.secrets[path]; ok {
		return store.lifetime, nil
	}
	return "", nil
}

// PruneVersions destroys every version of path except the newest keep
// versions that can be rolled back to, plus the latest entry. The earliest
// version is kept as a tombstone (data and metadata dropped, CreatedAt kept)
// so the secret's creation time survives; every other pruned version is
// removed, so the history stays at keep live versions plus the latest entry
// and that tombstone. The store tracks the latest version number
// separately, so numbering continues past the removed versions.
func (mb *MemoryBackend) PruneVersions(ctx context.Context, path string, keep int) (int, error) {
	return mb.pruneVersions(ctx, path, keep, nil)
}

// PruneVersionsIfCurrent prunes as PruneVersions does only while the path's
// current record is expected; otherwise it removes nothing and returns
// ErrWriteConflict.
func (mb *MemoryBackend) PruneVersionsIfCurrent(ctx context.Context, path string, expected ReadVersion, keep int) (int, error) {
	return mb.pruneVersions(ctx, path, keep, &expected)
}

func (mb *MemoryBackend) pruneVersions(ctx context.Context, path string, keep int, expected *ReadVersion) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if path == "" {
		return 0, ErrInvalidPath
	}
	if keep < 1 {
		return 0, ErrVersionMustBePositive
	}

	mb.mu.Lock()
	defer mb.mu.Unlock()

	store, exists := mb.secrets[path]
	if !exists || len(store.versions) == 0 {
		return 0, ErrSecretNotFound
	}
	if expected != nil {
		last := store.versions[len(store.versions)-1]
		if store.latest != expected.Version || store.deleted {
			return 0, staleReadError(*expected, store.latest, store.deleted, false)
		}
		if store.lifetime != expected.Lifetime {
			return 0, staleReadError(*expected, store.latest, false, true)
		}
		if last.Deleted || !expected.holds(last.Data, last.Metadata) {
			return 0, staleReadError(*expected, store.latest, false, true)
		}
	}
	// Retained: the newest keep entries that can be rolled back to, and the
	// latest entry. A soft-deleted entry keeps its payload, but GetVersion and
	// Rollback refuse it, so it never counts toward keep. The earliest entry,
	// when not retained, becomes the creation tombstone; every other entry is
	// dropped, so the history stays at keep live versions plus the latest
	// entry and that tombstone.
	all := store.versions
	last := len(all) - 1
	retain := make([]bool, len(all))
	retain[last] = true
	for i, live := last, 0; i >= 0 && live < keep; i-- {
		if !all[i].Deleted {
			retain[i] = true
			live++
		}
	}
	pruned, dropped := 0, 0
	now := time.Now()
	first := all[0]
	if !retain[0] && !isMemoryTombstone(first) {
		first.Deleted = true
		first.Data = nil
		first.Metadata = nil
		first.UpdatedAt = now
		if first.DeletedAt == nil {
			deletedAt := now
			first.DeletedAt = &deletedAt
		}
		pruned++
	}
	kept := make([]*SecretEntry, 0, len(all))
	kept = append(kept, first)
	for i := 1; i < len(all); i++ {
		if retain[i] {
			kept = append(kept, all[i])
			continue
		}
		dropped++
		if !isMemoryTombstone(all[i]) {
			pruned++
		}
	}
	if pruned == 0 && dropped == 0 {
		return 0, nil
	}
	store.versions = kept
	return pruned, nil
}

// Get retrieves a secret from the specified path (current version).
func (mb *MemoryBackend) Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	if path == "" {
		return nil, nil, ErrInvalidPath
	}

	mb.mu.RLock()
	defer mb.mu.RUnlock()

	store, exists := mb.secrets[path]
	if !exists || len(store.versions) == 0 {
		return nil, nil, ErrSecretNotFound
	}

	if store.deleted {
		return nil, nil, ErrSecretDeleted
	}

	// Get the latest version
	entry := store.versions[len(store.versions)-1]
	if entry.Deleted {
		return nil, nil, ErrSecretDeleted
	}

	// Return deep copies, including version in metadata
	metadata := copyMetadata(entry.Metadata)
	if metadata == nil {
		metadata = make(map[string]string)
	}
	metadata["version"] = strconv.Itoa(entry.Version)
	return copyData(entry.Data), metadata, nil
}

// GetVersion retrieves a specific version of a secret.
func (mb *MemoryBackend) GetVersion(ctx context.Context, path string, version int) (map[string][]byte, map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	if path == "" {
		return nil, nil, ErrInvalidPath
	}

	mb.mu.RLock()
	defer mb.mu.RUnlock()

	store, exists := mb.secrets[path]
	if !exists || len(store.versions) == 0 {
		return nil, nil, ErrSecretNotFound
	}

	if version < 1 || version > store.latest {
		return nil, nil, ErrVersionNotFound
	}

	entry := store.find(version)
	if entry == nil || entry.Deleted {
		return nil, nil, ErrVersionDestroyed
	}

	// Return deep copies, including version in metadata
	metadata := copyMetadata(entry.Metadata)
	if metadata == nil {
		metadata = make(map[string]string)
	}
	metadata["version"] = strconv.Itoa(entry.Version)
	return copyData(entry.Data), metadata, nil
}

// List returns all secret paths matching the prefix.
func (mb *MemoryBackend) List(ctx context.Context, prefix string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	mb.mu.RLock()
	defer mb.mu.RUnlock()

	var paths []string
	for path, store := range mb.secrets {
		if !store.deleted && (prefix == "" || strings.HasPrefix(path, prefix)) {
			paths = append(paths, path)
		}
	}

	return paths, nil
}

// Delete removes a secret (soft delete, keeps versions).
func (mb *MemoryBackend) Delete(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if path == "" {
		return ErrInvalidPath
	}

	mb.mu.Lock()
	defer mb.mu.Unlock()

	store, exists := mb.secrets[path]
	if !exists || len(store.versions) == 0 {
		return ErrSecretNotFound
	}

	if store.deleted {
		return ErrSecretDeleted
	}

	now := time.Now()
	store.deleted = true

	// Mark latest version as deleted
	latest := store.versions[len(store.versions)-1]
	latest.Deleted = true
	latest.DeletedAt = &now

	return nil
}

// Destroy permanently removes all versions of a secret.
func (mb *MemoryBackend) Destroy(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if path == "" {
		return ErrInvalidPath
	}

	mb.mu.Lock()
	defer mb.mu.Unlock()

	_, exists := mb.secrets[path]
	if !exists {
		return ErrSecretNotFound
	}

	delete(mb.secrets, path)
	return nil
}

// ListVersions returns metadata for all versions of a secret.
func (mb *MemoryBackend) ListVersions(ctx context.Context, path string) ([]*VersionMetadata, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if path == "" {
		return nil, ErrInvalidPath
	}

	mb.mu.RLock()
	defer mb.mu.RUnlock()

	store, exists := mb.secrets[path]
	if !exists || len(store.versions) == 0 {
		return nil, ErrSecretNotFound
	}

	versions := make([]*VersionMetadata, len(store.versions))
	for i, entry := range store.versions {
		versions[i] = &VersionMetadata{
			Version:   entry.Version,
			CreatedAt: entry.CreatedAt,
			CreatedBy: entry.CreatedBy,
			Deleted:   entry.Deleted,
			DeletedAt: entry.DeletedAt,
			Pruned:    isMemoryTombstone(entry),
		}
	}

	return versions, nil
}

// RollbackVersion returns the version it stored. It restores a previous version as the current version.
func (mb *MemoryBackend) RollbackVersion(ctx context.Context, path string, version int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	if path == "" {
		return 0, ErrInvalidPath
	}

	mb.mu.Lock()
	defer mb.mu.Unlock()

	store, exists := mb.secrets[path]
	if !exists || len(store.versions) == 0 {
		return 0, ErrSecretNotFound
	}

	if version < 1 || version > store.latest {
		return 0, ErrVersionNotFound
	}

	oldEntry := store.find(version)
	if oldEntry == nil || oldEntry.Deleted {
		return 0, ErrVersionDestroyed
	}

	// Create a new version with the old entry's data
	now := time.Now()
	newVersion := store.latest + 1
	newEntry := &SecretEntry{
		Path:      path,
		Data:      copyData(oldEntry.Data),
		Metadata:  copyMetadata(oldEntry.Metadata),
		Version:   newVersion,
		Deleted:   false,
		CreatedAt: now,
		UpdatedAt: now,
		CreatedBy: auth.PrincipalFromContext(ctx),
	}

	store.versions = append(store.versions, newEntry)
	store.latest = newVersion
	store.deleted = false

	return newVersion, nil
}

// Rollback restores a previous version as RollbackVersion does.
func (mb *MemoryBackend) Rollback(ctx context.Context, path string, version int) error {
	_, err := mb.RollbackVersion(ctx, path, version)
	return err
}

// Type returns the backend type identifier.
func (mb *MemoryBackend) Type() string {
	return "memory"
}

// Close releases resources (no-op for memory backend).
func (mb *MemoryBackend) Close() error {
	mb.mu.Lock()
	defer mb.mu.Unlock()

	// Clear all secrets
	mb.secrets = make(map[string]*secretStore)
	return nil
}

// Helper functions

func copyData(data map[string][]byte) map[string][]byte {
	if data == nil {
		return nil
	}
	result := make(map[string][]byte, len(data))
	for k, v := range data {
		vCopy := make([]byte, len(v))
		copy(vCopy, v)
		result[k] = vCopy
	}
	return result
}

func copyMetadata(metadata map[string]string) map[string]string {
	if metadata == nil {
		return nil
	}
	result := make(map[string]string, len(metadata))
	for k, v := range metadata {
		result[k] = v
	}
	return result
}
