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

package config

import (
	"context"
	"io"

	"github.com/jeremyhahn/go-objstore/pkg/common"
	"github.com/jeremyhahn/go-objstore/pkg/factory"
	"github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// ArchiveStorage is an archive-only backend (Glacier, Azure Archive) used as
// a write-only store: an object-storage archive target. Objects written to it
// cannot be read, listed or deleted back through this store, so it is not a
// backup store.
type ArchiveStorage struct {
	backend  string
	archiver common.Archiver
}

var _ common.Storage = (*ArchiveStorage)(nil)

// newArchiveStorage wraps an archiver as a write-only store for backend.
func newArchiveStorage(backend string, a common.Archiver) *ArchiveStorage {
	return &ArchiveStorage{backend: backend, archiver: a}
}

// archiveSwitches maps each archive-only backend to the build switch that
// registers it.
var archiveSwitches = map[string]string{
	"glacier":      "WITH_GLACIER=1 (or WITH_AWS=1)",
	"azurearchive": "WITH_AZURE_ARCHIVE=1 (or WITH_AZURE=1)",
}

// ArchiveBackendNotBuiltError reports an archive backend whose build switch
// was off, so its archiver is not registered in this binary.
type ArchiveBackendNotBuiltError struct {
	Backend string
	Switch  string
}

func (e *ArchiveBackendNotBuiltError) Error() string {
	return e.Backend + " archive backend is not in this build; build with " + e.Switch
}

// createArchiveStorage builds an archive-only backend as a write-only store.
func createArchiveStorage(backendType string, settings map[string]string) (common.Storage, error) {
	if !factory.IsArchiverRegistered(backendType) {
		return nil, api.NewOperationFailedError("create archive backend",
			&ArchiveBackendNotBuiltError{Backend: backendType, Switch: archiveSwitches[backendType]})
	}
	a, err := factory.NewArchiver(backendType, settings)
	if err != nil {
		return nil, api.NewOperationFailedError("create archive backend", err)
	}
	return newArchiveStorage(backendType, a), nil
}

func (s *ArchiveStorage) unsupported(method, operation string) error {
	return api.NewUnsupportedOperationError("config.ArchiveStorage."+method, operation, s.backend)
}

// Configure returns nil: the archiver is configured when it is created.
func (s *ArchiveStorage) Configure(_ map[string]string) error {
	return nil
}

// Put archives the object.
func (s *ArchiveStorage) Put(key string, data io.Reader) error {
	return s.archiver.Put(key, data)
}

// PutWithContext archives the object unless ctx is already done.
func (s *ArchiveStorage) PutWithContext(ctx context.Context, key string, data io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.archiver.Put(key, data)
}

// PutWithMetadata archives the object unless ctx is already done. Metadata
// is not stored by an archive backend.
func (s *ArchiveStorage) PutWithMetadata(ctx context.Context, key string, data io.Reader, _ *common.Metadata) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.archiver.Put(key, data)
}

// Get is not supported: an archive backend is write-only.
func (s *ArchiveStorage) Get(_ string) (io.ReadCloser, error) {
	return nil, s.unsupported("Get", "get")
}

// GetWithContext is not supported: an archive backend is write-only.
func (s *ArchiveStorage) GetWithContext(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, s.unsupported("GetWithContext", "get")
}

// GetMetadata is not supported: an archive backend is write-only.
func (s *ArchiveStorage) GetMetadata(_ context.Context, _ string) (*common.Metadata, error) {
	return nil, s.unsupported("GetMetadata", "get metadata")
}

// UpdateMetadata is not supported: an archive backend is write-only.
func (s *ArchiveStorage) UpdateMetadata(_ context.Context, _ string, _ *common.Metadata) error {
	return s.unsupported("UpdateMetadata", "update metadata")
}

// Delete is not supported: an archive backend is write-only.
func (s *ArchiveStorage) Delete(_ string) error {
	return s.unsupported("Delete", "delete")
}

// DeleteWithContext is not supported: an archive backend is write-only.
func (s *ArchiveStorage) DeleteWithContext(_ context.Context, _ string) error {
	return s.unsupported("DeleteWithContext", "delete")
}

// Exists is not supported: an archive backend is write-only.
func (s *ArchiveStorage) Exists(_ context.Context, _ string) (bool, error) {
	return false, s.unsupported("Exists", "exists")
}

// List is not supported: an archive backend is write-only.
func (s *ArchiveStorage) List(_ string) ([]string, error) {
	return nil, s.unsupported("List", "list")
}

// ListWithContext is not supported: an archive backend is write-only.
func (s *ArchiveStorage) ListWithContext(_ context.Context, _ string) ([]string, error) {
	return nil, s.unsupported("ListWithContext", "list")
}

// ListWithOptions is not supported: an archive backend is write-only.
func (s *ArchiveStorage) ListWithOptions(_ context.Context, _ *common.ListOptions) (*common.ListResult, error) {
	return nil, s.unsupported("ListWithOptions", "list")
}

// Archive is not supported: an archive backend is itself the archive.
func (s *ArchiveStorage) Archive(_ string, _ common.Archiver) error {
	return api.NewArchiveNotSupportedError("config.ArchiveStorage.Archive", s.backend)
}

// AddPolicy is not supported: an archive backend has no lifecycle policies.
func (s *ArchiveStorage) AddPolicy(_ common.LifecyclePolicy) error {
	return s.unsupported("AddPolicy", "add lifecycle policy")
}

// RemovePolicy is not supported: an archive backend has no lifecycle policies.
func (s *ArchiveStorage) RemovePolicy(_ string) error {
	return s.unsupported("RemovePolicy", "remove lifecycle policy")
}

// GetPolicies returns no policies.
func (s *ArchiveStorage) GetPolicies() ([]common.LifecyclePolicy, error) {
	return nil, nil
}

// Close returns nil: the store holds no resources of its own.
func (s *ArchiveStorage) Close() error {
	return nil
}
