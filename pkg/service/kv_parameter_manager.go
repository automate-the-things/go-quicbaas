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
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// parameterEntityType is the DAO entity type parameters are stored under.
const parameterEntityType = "service_parameter"

// kvParameterManager implements interfaces.ParameterManager over a go-qrdb
// GenericDAO on the SDK client's store.
type kvParameterManager struct {
	clientProvider QRDBClientProvider
	shardID        uint64
	logger         interfaces.Logger
	closed         atomic.Bool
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

// newKVParameterManager creates a new parameter manager backed by the qrdb SDK client.
func newKVParameterManager(clientProvider QRDBClientProvider, shardID uint64, logger interfaces.Logger) *kvParameterManager {
	return &kvParameterManager{
		clientProvider: clientProvider,
		shardID:        shardID,
		logger:         logger,
	}
}

// records opens the parameter records on the configured shard's client.
func (m *kvParameterManager) records(op string) (*kvstore.NamedDAO[*parameterRecord], error) {
	client, err := m.clientProvider.ForShard(m.shardID)
	if err != nil {
		return nil, parameterOpError(op, "get client", err)
	}
	d, err := kvstore.NewNamedDAO(kvstore.NewClientStore(client), parameterEntityType,
		func() *parameterRecord { return &parameterRecord{} })
	if err != nil {
		return nil, parameterOpError(op, "open parameter records", err)
	}
	return d, nil
}

// parameterOpError reports a storage step that failed as an internal error.
func parameterOpError(op, step string, cause error) error {
	return &errors.QBError{
		Code: errors.ErrInternal,
		Op:   "kvParameterManager." + op,
		Err:  &api.OperationFailedError{Operation: step, Cause: cause},
	}
}

// Store saves a parameter at the specified path.
func (m *kvParameterManager) Store(ctx context.Context, path string, value []byte, metadata *interfaces.ParameterMetadata, overwrite bool) error {
	return m.StoreWithOptions(ctx, path, value, metadata, overwrite, nil)
}

// StoreWithOptions saves a parameter with custom encryption options.
func (m *kvParameterManager) StoreWithOptions(ctx context.Context, path string, value []byte, metadata *interfaces.ParameterMetadata, overwrite bool, opts *interfaces.StoreOptions) error {
	records, record, err := m.prepareStore(path, value, metadata)
	if err != nil {
		return err
	}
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
		return parameterOpError("StoreWithOptions", "store parameter", err)
	}

	m.logStored(path)
	return nil
}

// logStored records that the parameter at path was stored.
func (m *kvParameterManager) logStored(path string) {
	if m.logger != nil {
		m.logger.WithField("path", path).Debug("Parameter stored")
	}
}

// prepareStore opens the parameter records and builds the record a store of
// path writes. It writes nothing.
func (m *kvParameterManager) prepareStore(path string, value []byte, metadata *interfaces.ParameterMetadata) (*kvstore.NamedDAO[*parameterRecord], *parameterRecord, error) {
	if m.closed.Load() {
		return nil, nil, api.NewServiceClosedError("kvParameterManager.StoreWithOptions", "parameter manager")
	}

	if path == "" {
		return nil, nil, errors.NewParameterNotFoundError("")
	}

	records, err := m.records("StoreWithOptions")
	if err != nil {
		return nil, nil, err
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

	return records, &parameterRecord{Path: path, Value: value, Metadata: metadata}, nil
}

// Get retrieves a parameter from the specified path.
func (m *kvParameterManager) Get(ctx context.Context, path string, withDecryption bool) ([]byte, *interfaces.ParameterMetadata, error) {
	if m.closed.Load() {
		return nil, nil, api.NewServiceClosedError("kvParameterManager.Get", "parameter manager")
	}

	records, err := m.records("Get")
	if err != nil {
		return nil, nil, err
	}
	stored, found, err := records.Get(ctx, path)
	if err != nil {
		return nil, nil, parameterOpError("Get", "read parameter", err)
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

	records, err := m.records("Delete")
	if err != nil {
		return err
	}
	_, found, err := records.Get(ctx, path)
	if err != nil {
		return parameterOpError("Delete", "read parameter", err)
	}
	if !found {
		return errors.NewParameterNotFoundError(path)
	}
	if err := records.Delete(ctx, path); err != nil {
		return parameterOpError("Delete", "delete parameter", err)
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

	all, err := m.listRecords(ctx, "List", prefix)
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

// listRecords returns the records whose path starts with prefix. A record that
// cannot be decoded is logged and left out, so that one damaged record does not
// stop every tenant's listing; any other failure is returned.
func (m *kvParameterManager) listRecords(ctx context.Context, op, prefix string) ([]*parameterRecord, error) {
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
		return nil, parameterOpError(op, "list parameters", err)
	}
	var matching []*parameterRecord
	for _, record := range all {
		if strings.HasPrefix(record.Path, prefix) {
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
// parameter by position: stored, failed, unconfirmed, or not tried.
func (m *kvParameterManager) StoreBatch(ctx context.Context, params []*interfaces.ParameterEntry, overwrite bool, opts *interfaces.StoreOptions) ([]interfaces.StoreBatchOutcome, error) {
	outcomes := make([]interfaces.StoreBatchOutcome, len(params))
	for i, p := range params {
		outcomes[i] = m.storeBatchEntry(ctx, p, overwrite)
		if err := outcomes[i].Err; err != nil {
			return outcomes, err
		}
	}
	return outcomes, nil
}

// storeBatchEntry stores one parameter of a batch. The store's conditional
// create decides whether the parameter is created; only when the store holds
// one already does a second write replace it.
func (m *kvParameterManager) storeBatchEntry(ctx context.Context, p *interfaces.ParameterEntry, overwrite bool) interfaces.StoreBatchOutcome {
	failed := func(err error) interfaces.StoreBatchOutcome {
		return interfaces.StoreBatchOutcome{Status: interfaces.StoreBatchFailed, Err: err}
	}
	records, record, err := m.prepareStore(p.Path, p.Value, p.Metadata)
	if err != nil {
		return failed(err)
	}
	created, err := records.Create(ctx, record)
	if err == nil && !created {
		if !overwrite {
			return failed(errors.NewParameterExistsError(p.Path))
		}
		err = records.Put(ctx, record)
	}
	if err != nil {
		outcome := failed(parameterOpError("StoreBatch", "store parameter", err))
		if !provesNotStored(err) {
			outcome.Status = interfaces.StoreBatchUnconfirmed
		}
		return outcome
	}
	m.logStored(p.Path)
	return interfaces.StoreBatchOutcome{Status: interfaces.StoreBatchStored, Created: created}
}

// provesNotStored reports whether an error of a write proves that the store
// does not hold the value: the store marks it so, another name holds the
// record, or its class refuses the request before any write. Every other
// error, a deadline, a cancellation, a transport or storage failure, can
// come after the store applied the write.
func provesNotStored(err error) bool {
	if stderrors.Is(err, qrdbservice.ErrNotStored) ||
		stderrors.Is(err, qkvstore.ErrNotApplied) ||
		stderrors.Is(err, kvstore.ErrNameCollision) {
		return true
	}
	if stderrors.Is(err, qrdbservice.ErrOutcomeUnknown) {
		return false
	}
	var qbErr *errors.QBError
	if !stderrors.As(err, &qbErr) {
		return false
	}
	switch qbErr.Code {
	case errors.ErrInvalidInput, errors.ErrValidation, errors.ErrUnauthorized,
		errors.ErrForbidden, errors.ErrNotAllowed, errors.ErrCrossTenantAccess,
		errors.ErrAlreadyExists:
		return true
	default:
		return false
	}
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

	all, err := m.listRecords(ctx, "SearchByTags", prefix)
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
