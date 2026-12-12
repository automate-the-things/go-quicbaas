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

// Package objectstore is the object store QuicBaaS writes through: one
// interface, Store, and one adapter, QrdbStore, over go-qrdb's
// object-storage engine. Backup, the storage catalog and the key store all
// use it.
package objectstore

import (
	"bytes"
	"context"
	"io"
	"time"

	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// Store is an object store addressed by string keys. Production stores are
// provided by go-qrdb's object-storage engine (see New); keys are object
// keys verbatim.
//
// The go-qrdb store checks the context before each storage call, and Put
// checks it again after reading its input. The pinned engine's calls take no
// context, so a call already in progress runs to completion.
type Store interface {
	PutWithContext(ctx context.Context, key string, data io.Reader) error
	GetWithContext(ctx context.Context, key string) (io.ReadCloser, error)
	DeleteWithContext(ctx context.Context, key string) error
	ListWithContext(ctx context.Context, prefix string) ([]string, error)
}

// Metadata describes a stored object: its size in bytes and the time it was
// last written.
type Metadata struct {
	Size         int64
	LastModified time.Time
}

// MetadataReader is implemented by a Store that can report an object's
// metadata. It is optional: QrdbStore does not implement it, because the
// go-qrdb object-storage engine records no modification time. A caller that
// needs an object's age must treat a Store without it as one whose age cannot
// be read.
type MetadataReader interface {
	GetMetadata(ctx context.Context, key string) (*Metadata, error)
}

// QrdbStore adapts a go-qrdb storage engine to Store.
type QrdbStore struct {
	store qrdbstorage.Storage
}

var _ Store = (*QrdbStore)(nil)

// New opens a go-qrdb object-storage engine for provider (local and memory
// always; s3, gcs, azure and minio only when built with their storage tag)
// with the provider's settings. An untagged provider returns
// *qrdbstorage.ObjStoreUnsupportedProviderError; the error is returned unwrapped.
// opts carry the engine options, such as the object-store credential files.
func New(provider string, settings map[string]string, opts ...qrdbstorage.ObjStoreOption) (*QrdbStore, error) {
	engine, err := qrdbstorage.NewObjStoreStorage(provider, settings, opts...)
	if err != nil {
		return nil, err
	}
	return &QrdbStore{store: engine}, nil
}

// PutWithContext writes data as one object under key.
func (s *QrdbStore) PutWithContext(ctx context.Context, key string, data io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := io.ReadAll(data)
	if err != nil {
		return api.NewReadError("objectstore.QrdbStore.Put", "data", err)
	}
	// The read may outlast the caller's deadline or cancellation: do not
	// start the write then.
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.store.Set([]byte(key), b)
}

// GetWithContext returns the object under key, or a not-found error.
func (s *QrdbStore) GetWithContext(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := s.store.Get([]byte(key))
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, api.NewNotFoundError("key", key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// DeleteWithContext removes the object under key. A missing key is not an error.
func (s *QrdbStore) DeleteWithContext(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.store.Delete([]byte(key))
}

// ListWithContext returns the full keys that start with prefix.
func (s *QrdbStore) ListWithContext(ctx context.Context, prefix string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	keys, err := s.store.List([]byte(prefix))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, string(k))
	}
	return out, nil
}

// Close releases the underlying storage engine.
func (s *QrdbStore) Close() error {
	return s.store.Close()
}
