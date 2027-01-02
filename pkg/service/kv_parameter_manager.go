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

package service

import (
	"context"
	stderrors "errors"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	qkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// parameterEntityType is the DAO entity type parameters are stored under.
const parameterEntityType = "service_parameter"

// parameterKeyRoot is the root of every parameter's record name. The tenant follows it,
// because tenants without a barrier of their own share one store.
const parameterKeyRoot = "_qb/parameters/"

// parameterKeySeparator ends the tenant in a record name. No tenant ID can
// contain it, so one tenant's root is never a prefix of another's.
const parameterKeySeparator = "/"

// ParameterKVStore is the store the parameters are kept in. Each operation
// reaches the store of the tenant bound to its context, and is refused when
// that store cannot be opened. PutIfAbsent is decided by the store itself, so
// of two writers only one creates a key.
type ParameterKVStore interface {
	interfaces.KVStore
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
}

// parameterDAOStore is a ParameterKVStore as the store of a go-qrdb DAO. A
// missing key is an absent value there, not an error. Parameters declare no
// index and the DAO makes no conditional edit, so those verbs are unsupported.
type parameterDAOStore struct {
	ParameterKVStore
}

// Get returns the value at key, or nil when there is none. Every failure but a
// not-found answer is returned.
func (s *parameterDAOStore) Get(ctx context.Context, key string) ([]byte, error) {
	value, err := s.ParameterKVStore.Get(ctx, key)
	if err != nil && errors.IsNotFound(err) {
		return nil, nil
	}
	return value, err
}

// CompareAndDelete is not supported.
func (s *parameterDAOStore) CompareAndDelete(context.Context, string, []byte) (bool, error) {
	return false, qkvstore.ErrAtomicWriteUnsupported
}

// CompareAndSwap is not supported.
func (s *parameterDAOStore) CompareAndSwap(context.Context, string, []byte, []byte) (bool, error) {
	return false, qkvstore.ErrAtomicWriteUnsupported
}

// RegisterEntityIndexes is not supported.
func (s *parameterDAOStore) RegisterEntityIndexes(string, []qkvstore.EntityIndex) error {
	return qkvstore.ErrIndexUnsupported
}

// QueryIndex is not supported.
func (s *parameterDAOStore) QueryIndex(context.Context, string, []byte) ([][]byte, error) {
	return nil, qkvstore.ErrIndexUnsupported
}

// ScanIndex is not supported.
func (s *parameterDAOStore) ScanIndex(context.Context, string, []byte, []byte) (map[string][][]byte, error) {
	return nil, qkvstore.ErrIndexUnsupported
}

// QueryCompoundIndex is not supported.
func (s *parameterDAOStore) QueryCompoundIndex(context.Context, string, [][]byte) ([][]byte, error) {
	return nil, qkvstore.ErrIndexUnsupported
}

// ScanCompoundIndex is not supported.
func (s *parameterDAOStore) ScanCompoundIndex(context.Context, string, [][]byte, []byte, []byte) (map[string][][]byte, error) {
	return nil, qkvstore.ErrIndexUnsupported
}

// ParameterCallerRequiredError refuses a parameter operation whose context
// carries no authenticated caller and is not marked as the platform's own work.
type ParameterCallerRequiredError struct {
	Operation string
}

// Error implements the error interface.
func (e *ParameterCallerRequiredError) Error() string {
	return e.Operation + ": the call carries no authenticated caller"
}

// kvParameterManager implements interfaces.ParameterManager over a go-qrdb
// GenericDAO on the store of the tenant each call was authorized for.
type kvParameterManager struct {
	store  ParameterKVStore
	logger interfaces.Logger
	closed atomic.Bool
}

// parameterRecord is one stored parameter, named by its tenant-scoped path.
type parameterRecord struct {
	ID       uint64                        `json:"id"`
	Path     string                        `json:"path"`
	Value    []byte                        `json:"value"`
	Metadata *interfaces.ParameterMetadata `json:"metadata"`
}

// EntityID returns the record's DAO ID.
func (r *parameterRecord) EntityID() uint64 { return r.ID }

// SetEntityID sets the record's DAO ID.
func (r *parameterRecord) SetEntityID(id uint64) { r.ID = id }

// RecordName returns the path the record is stored under.
func (r *parameterRecord) RecordName() string { return r.Path }

// expired reports whether the parameter's lifetime ended before now.
func (r *parameterRecord) expired(now time.Time) bool {
	return r.Metadata != nil && r.Metadata.ExpiresAt != nil && now.After(*r.Metadata.ExpiresAt)
}

// hasTags reports whether the parameter carries every one of tags.
func (r *parameterRecord) hasTags(tags map[string]string) bool {
	for k, v := range tags {
		if r.Metadata == nil || r.Metadata.Tags[k] != v {
			return false
		}
	}
	return true
}

// newKVParameterManager creates a parameter manager over store.
func newKVParameterManager(store ParameterKVStore, logger interfaces.Logger) *kvParameterManager {
	return &kvParameterManager{store: store, logger: logger}
}

// tenantScope returns the context the call reaches the store with and the
// root of its tenant's record names. The tenant is the one the call was authorized
// for. A call with no caller or no tenant is refused here, before any store is
// opened.
func (m *kvParameterManager) tenantScope(ctx context.Context, op string) (context.Context, string, error) {
	if !CallerBound(ctx) {
		return nil, "", &errors.QBError{Code: errors.ErrUnauthorized, Op: op, Err: &ParameterCallerRequiredError{Operation: op}}
	}
	tenantID, err := tenantctx.FromContext(ctx, op)
	if err != nil {
		return nil, "", err
	}
	if !tenantctx.IsSystem(tenantID) {
		if err := validateTenantID(tenantID); err != nil {
			return nil, "", err
		}
	}
	return tenantctx.WithTenant(ctx, tenantID), parameterKeyRoot + tenantID + parameterKeySeparator, nil
}

// CallerBound reports whether ctx carries an authenticated caller or is marked
// as the platform's own work.
func CallerBound(ctx context.Context) bool {
	if qrdbsdk.IdentityFromContext(ctx) != nil || auth.IsSystemContext(ctx) {
		return true
	}
	subject, ok := auth.SubjectFromContext(ctx)
	return ok && subject.Authenticated
}

// nodeTaskContext marks work the node does for a tenant with no caller behind
// it, such as a webhook check or a background clone, as the platform's own. A
// context that carries a caller, or that has no tenant bound, is returned as
// it is.
func nodeTaskContext(ctx context.Context) context.Context {
	if _, bound := tenantctx.Lookup(ctx); !bound || CallerBound(ctx) {
		return ctx
	}
	return auth.NewSystemContext(ctx)
}

// records opens the parameter records on the manager's store.
func (m *kvParameterManager) records(op string) (*kvstore.NamedDAO[*parameterRecord], error) {
	d, err := kvstore.NewNamedDAO(&parameterDAOStore{ParameterKVStore: m.store}, parameterEntityType,
		func() *parameterRecord { return &parameterRecord{} })
	if err != nil {
		return nil, parameterStoreError(op, "open parameter records", err)
	}
	return d, nil
}

// parameterStoreError reports a failed store operation. It keeps the code of
// a typed cause; a sealed tenant is unavailable, and any other failure is
// internal.
func parameterStoreError(op, operation string, err error) error {
	code := errors.ErrInternal
	var typed *errors.QBError
	switch {
	case stderrors.Is(err, qrdbsdk.ErrTenantStoreSealed):
		code = errors.ErrUnavailable
	case stderrors.As(err, &typed):
		code = typed.Code
	}
	return &errors.QBError{Code: code, Op: op, Err: &api.OperationFailedError{Operation: operation, Cause: err}}
}

// Store saves a parameter at the specified path.
func (m *kvParameterManager) Store(ctx context.Context, path string, value []byte, metadata *interfaces.ParameterMetadata, overwrite bool) error {
	return m.StoreWithOptions(ctx, path, value, metadata, overwrite, nil)
}

// StoreWithOptions saves a parameter with custom encryption options.
func (m *kvParameterManager) StoreWithOptions(ctx context.Context, path string, value []byte, metadata *interfaces.ParameterMetadata, overwrite bool, opts *interfaces.StoreOptions) error {
	if m.closed.Load() {
		return api.NewServiceClosedError("kvParameterManager.StoreWithOptions", "parameter manager")
	}

	if path == "" {
		return errors.NewParameterNotFoundError("")
	}

	const op = "kvParameterManager.StoreWithOptions"
	ctx, root, err := m.tenantScope(ctx, op)
	if err != nil {
		return err
	}
	records, err := m.records(op)
	if err != nil {
		return err
	}

	// Prepare metadata
	now := time.Now()
	if metadata == nil {
		metadata = &interfaces.ParameterMetadata{
			Type:      "string",
			Tags:      make(map[string]string),
			CreatedAt: now,
			UpdatedAt: now,
		}
	} else {
		metadata.UpdatedAt = now
		if metadata.CreatedAt.IsZero() {
			metadata.CreatedAt = now
		}
		if metadata.Tags == nil {
			metadata.Tags = make(map[string]string)
		}
	}

	// Handle TTL
	if metadata.TTLSeconds > 0 && metadata.ExpiresAt == nil {
		expiresAt := now.Add(time.Duration(metadata.TTLSeconds) * time.Second)
		metadata.ExpiresAt = &expiresAt
	}

	record := &parameterRecord{Path: root + path, Value: value, Metadata: metadata}
	if overwrite {
		err = records.Put(ctx, record)
	} else {
		var created bool
		created, err = records.Create(ctx, record)
		if err == nil && !created {
			return errors.NewParameterExistsError(path)
		}
	}
	if err != nil {
		return parameterStoreError(op, "store parameter", err)
	}

	if m.logger != nil {
		m.logger.WithField("path", path).Debug("Parameter stored")
	}

	return nil
}

// Get retrieves a parameter from the specified path.
func (m *kvParameterManager) Get(ctx context.Context, path string, withDecryption bool) ([]byte, *interfaces.ParameterMetadata, error) {
	if m.closed.Load() {
		return nil, nil, api.NewServiceClosedError("kvParameterManager.Get", "parameter manager")
	}

	const op = "kvParameterManager.Get"
	ctx, root, err := m.tenantScope(ctx, op)
	if err != nil {
		return nil, nil, err
	}
	records, err := m.records(op)
	if err != nil {
		return nil, nil, err
	}
	stored, found, err := records.Get(ctx, root+path)
	if err != nil {
		return nil, nil, parameterStoreError(op, "read parameter", err)
	}
	if !found {
		return nil, nil, errors.NewParameterNotFoundError(path)
	}
	if stored.Metadata == nil {
		stored.Metadata = &interfaces.ParameterMetadata{}
	}
	if stored.expired(time.Now()) {
		return nil, nil, errors.NewParameterExpiredError(path, *stored.Metadata.ExpiresAt)
	}

	return stored.Value, stored.Metadata, nil
}

// Delete removes a parameter at the specified path.
func (m *kvParameterManager) Delete(ctx context.Context, path string) error {
	if m.closed.Load() {
		return api.NewServiceClosedError("kvParameterManager.Delete", "parameter manager")
	}

	const op = "kvParameterManager.Delete"
	ctx, root, err := m.tenantScope(ctx, op)
	if err != nil {
		return err
	}
	records, err := m.records(op)
	if err != nil {
		return err
	}
	_, found, err := records.Get(ctx, root+path)
	if err != nil {
		return parameterStoreError(op, "read parameter", err)
	}
	if !found {
		return errors.NewParameterNotFoundError(path)
	}
	if err := records.Delete(ctx, root+path); err != nil {
		return parameterStoreError(op, "delete parameter", err)
	}

	if m.logger != nil {
		m.logger.WithField("path", path).Debug("Parameter deleted")
	}

	return nil
}

// List returns all parameter paths matching the prefix.
func (m *kvParameterManager) List(ctx context.Context, prefix string, recursive bool, limit int, cursor string) ([]string, string, error) {
	if m.closed.Load() {
		return nil, "", api.NewServiceClosedError("kvParameterManager.List", "parameter manager")
	}

	all, err := m.listRecords(ctx, "kvParameterManager.List", prefix)
	if err != nil {
		return nil, "", err
	}

	var paths []string
	for _, record := range all {
		// If not recursive, only include direct children
		if !recursive && prefix != "" {
			rel := strings.TrimPrefix(record.Path, prefix)
			rel = strings.TrimPrefix(rel, "/")
			if strings.Contains(rel, "/") {
				continue
			}
		}
		paths = append(paths, record.Path)
	}
	page, nextCursor := pageOfPaths(paths, limit, cursor)
	return page, nextCursor, nil
}

// listRecords returns the records of the call's tenant whose path starts with
// prefix, each with its path inside the tenant. A record that cannot be decoded
// is logged and left out, so that one damaged record does not stop the listing;
// any other failure is returned.
func (m *kvParameterManager) listRecords(ctx context.Context, op, prefix string) ([]*parameterRecord, error) {
	ctx, root, err := m.tenantScope(ctx, op)
	if err != nil {
		return nil, err
	}
	records, err := m.records(op)
	if err != nil {
		return nil, err
	}
	all, err := records.List(ctx)
	if stderrors.Is(err, kvstore.ErrRecordsUnreadable) {
		if m.logger != nil {
			m.logger.Warnf("Parameter listing is incomplete: %v", err)
		}
	} else if err != nil {
		return nil, parameterStoreError(op, "list parameters", err)
	}
	var matching []*parameterRecord
	for _, record := range all {
		path, own := strings.CutPrefix(record.Path, root)
		if own && strings.HasPrefix(path, prefix) {
			record.Path = path
			matching = append(matching, record)
		}
	}
	return matching, nil
}

// pageOfPaths sorts paths and returns up to limit of those after cursor (all
// of them when limit is not positive), with the cursor of the next page.
func pageOfPaths(paths []string, limit int, cursor string) ([]string, string) {
	sort.Strings(paths)
	if cursor != "" {
		paths = paths[sort.Search(len(paths), func(i int) bool { return paths[i] > cursor }):]
	}
	if limit > 0 && len(paths) > limit {
		return paths[:limit], paths[limit-1]
	}
	return paths, ""
}

// GetBatch retrieves multiple parameters by paths.
func (m *kvParameterManager) GetBatch(ctx context.Context, paths []string, withDecryption bool) (map[string]*interfaces.ParameterResult, map[string]error, error) {
	results := make(map[string]*interfaces.ParameterResult)
	errs := make(map[string]error)

	for _, path := range paths {
		value, metadata, err := m.Get(ctx, path, withDecryption)
		if err != nil {
			errs[path] = err
		} else {
			results[path] = &interfaces.ParameterResult{
				Value:    value,
				Metadata: metadata,
			}
		}
	}

	return results, errs, nil
}

// StoreBatch stores multiple parameters one at a time; it stops at the first
// failure and leaves the ones before it stored. It reports the outcome of each
// parameter by position: stored, failed, or not tried.
func (m *kvParameterManager) StoreBatch(ctx context.Context, params []*interfaces.ParameterEntry, overwrite bool, opts *interfaces.StoreOptions) ([]interfaces.StoreBatchOutcome, error) {
	outcomes := make([]interfaces.StoreBatchOutcome, len(params))
	for i, p := range params {
		if err := m.StoreWithOptions(ctx, p.Path, p.Value, p.Metadata, overwrite, opts); err != nil {
			outcomes[i] = interfaces.StoreBatchOutcome{Status: interfaces.StoreBatchFailed, Err: err}
			return outcomes, err
		}
		outcomes[i].Status = interfaces.StoreBatchStored
	}
	return outcomes, nil
}

// DeleteBatch removes multiple parameters.
func (m *kvParameterManager) DeleteBatch(ctx context.Context, paths []string) (map[string]bool, map[string]error, error) {
	results := make(map[string]bool)
	errs := make(map[string]error)

	for _, path := range paths {
		err := m.Delete(ctx, path)
		if err != nil {
			results[path] = false
			errs[path] = err
		} else {
			results[path] = true
		}
	}

	return results, errs, nil
}

// SearchByTags finds parameters matching all specified tags.
func (m *kvParameterManager) SearchByTags(ctx context.Context, tags map[string]string, prefix string, limit int, cursor string) ([]string, string, error) {
	if m.closed.Load() {
		return nil, "", api.NewServiceClosedError("kvParameterManager.SearchByTags", "parameter manager")
	}

	all, err := m.listRecords(ctx, "kvParameterManager.SearchByTags", prefix)
	if err != nil {
		return nil, "", err
	}

	now := time.Now()
	var paths []string
	for _, record := range all {
		if record.hasTags(tags) && !record.expired(now) {
			paths = append(paths, record.Path)
		}
	}
	page, nextCursor := pageOfPaths(paths, limit, cursor)
	return page, nextCursor, nil
}

// GetBackendType returns the backend type.
func (m *kvParameterManager) GetBackendType() string {
	return "kv"
}

// Close releases any resources held by the parameter manager.
func (m *kvParameterManager) Close() error {
	m.closed.Store(true)
	if m.logger != nil {
		m.logger.Info("Parameter manager closed")
	}
	return nil
}
