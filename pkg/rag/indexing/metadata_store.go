//go:build rag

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

package indexing

import (
	"context"
	"errors"
	"hash/fnv"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// fileEntityType is the DAO entity type of the file records.
const fileEntityType = "rag_indexed_file"

// ErrFileRecordCollision reports that two files map to one record ID.
var ErrFileRecordCollision = errors.New("another file holds this record's ID")

// FileRecord tracks the indexing state of a single file.
type FileRecord struct {
	// ID is derived from the namespace and the file path; the store sets it.
	ID uint64 `json:"id"`

	// Namespace scopes the record to a project or tenant.
	Namespace string `json:"namespace" index:"true"`

	// FilePath is the absolute or project-relative path to the file.
	FilePath string `json:"file_path"`

	// Checksum is the SHA-256 hex digest of the file content.
	Checksum string `json:"checksum"`

	// ChunkIDs lists the vector IDs produced from this file.
	ChunkIDs []string `json:"chunk_ids"`

	// IndexedAt is the Unix timestamp (seconds) when the file was last indexed.
	IndexedAt int64 `json:"indexed_at"`

	// Size is the file size in bytes at the time of indexing.
	Size int64 `json:"size"`

	// Language is the detected programming language name.
	Language string `json:"language"`
}

// MetadataStore provides CRUD operations for file indexing records.
type MetadataStore interface {
	// GetFileRecord retrieves a file record by namespace and file path.
	GetFileRecord(ctx context.Context, namespace, filePath string) (*FileRecord, error)

	// PutFileRecord stores or updates a file record.
	PutFileRecord(ctx context.Context, record *FileRecord) error

	// DeleteFileRecord removes a file record by namespace and file path.
	DeleteFileRecord(ctx context.Context, namespace, filePath string) error

	// ListFileRecords returns all file records for a namespace.
	ListFileRecords(ctx context.Context, namespace string) ([]*FileRecord, error)
}

// EntityID implements the DAO entity contract.
func (r *FileRecord) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *FileRecord) SetEntityID(id uint64) { r.ID = id }

// describes reports whether r is the record of the given file.
func (r *FileRecord) describes(namespace, filePath string) bool {
	return r.Namespace == namespace && r.FilePath == filePath
}

// fileRecordID maps a file to its record's entity ID: FNV-1a 64 of the
// namespace and the path, never 0 (the DAO reads 0 as "not yet persisted").
func fileRecordID(namespace, filePath string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(namespace))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(filePath))
	if id := h.Sum64(); id != 0 {
		return id
	}
	return 1
}

// daoMetadataStore implements MetadataStore over go-qrdb's GenericDAO.
type daoMetadataStore struct {
	dao qrdbsdk.GenericDAO[*FileRecord]
}

// NewMetadataStore opens the file records of store. A namespace is listed
// through a secondary index, so over a store that keeps none ListFileRecords
// fails instead of returning nothing.
func NewMetadataStore(store qrdbsdk.KVStore) (MetadataStore, error) {
	d, err := qrdbsdk.NewDAO(store, fileEntityType, func() *FileRecord { return &FileRecord{} })
	if err != nil {
		return nil, &MetadataStoreError{Operation: "open", Key: fileEntityType, Cause: err}
	}
	return &daoMetadataStore{dao: d}, nil
}

// fileError names the file a failed operation was about.
func fileError(op, namespace, filePath string, cause error) error {
	return &MetadataStoreError{Operation: op, Key: namespace + ":" + filePath, Cause: cause}
}

// GetFileRecord returns the file's record, or nil when it has none.
func (s *daoMetadataStore) GetFileRecord(ctx context.Context, namespace, filePath string) (*FileRecord, error) {
	record, err := s.dao.Get(ctx, fileRecordID(namespace, filePath))
	if qrdbsdk.IsDAONotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fileError("get", namespace, filePath, err)
	}
	if !record.describes(namespace, filePath) {
		return nil, nil
	}
	return record, nil
}

// PutFileRecord creates or replaces the file's record. It refuses with
// ErrFileRecordCollision when another file holds the record's ID.
func (s *daoMetadataStore) PutFileRecord(ctx context.Context, record *FileRecord) error {
	next := *record
	next.ID = fileRecordID(record.Namespace, record.FilePath)
	created, err := s.dao.SaveIfAbsent(ctx, &next)
	if err != nil {
		return fileError("put", record.Namespace, record.FilePath, err)
	}
	if created {
		return nil
	}
	held, err := s.dao.Get(ctx, next.ID)
	if err != nil && !qrdbsdk.IsDAONotFound(err) {
		return fileError("put", record.Namespace, record.FilePath, err)
	}
	if err == nil && !held.describes(record.Namespace, record.FilePath) {
		return fileError("put", record.Namespace, record.FilePath, ErrFileRecordCollision)
	}
	if err := s.dao.Save(ctx, &next); err != nil {
		return fileError("put", record.Namespace, record.FilePath, err)
	}
	return nil
}

// DeleteFileRecord removes the file's record. A file with none is not an error.
func (s *daoMetadataStore) DeleteFileRecord(ctx context.Context, namespace, filePath string) error {
	held, err := s.dao.Get(ctx, fileRecordID(namespace, filePath))
	if qrdbsdk.IsDAONotFound(err) {
		return nil
	}
	if err != nil {
		return fileError("delete", namespace, filePath, err)
	}
	if !held.describes(namespace, filePath) {
		return nil
	}
	if err := s.dao.Delete(ctx, held); err != nil {
		return fileError("delete", namespace, filePath, err)
	}
	return nil
}

// ListFileRecords returns every record of the namespace. A record it cannot
// read is an error, never a shorter list.
func (s *daoMetadataStore) ListFileRecords(ctx context.Context, namespace string) ([]*FileRecord, error) {
	records, err := s.dao.QueryByIndex(ctx, "Namespace", namespace)
	if err != nil {
		return nil, &MetadataStoreError{Operation: "list", Key: namespace, Cause: err}
	}
	return records, nil
}
