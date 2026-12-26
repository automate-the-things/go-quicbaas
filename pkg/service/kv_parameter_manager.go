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
	"encoding/json"
	stderrors "errors"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// parameterKeyRoot is the root of every parameter key. The tenant follows it,
// because tenants without a barrier of their own share one store.
const parameterKeyRoot = "_qb/parameters/"

// parameterKeySeparator ends the tenant in a parameter key. No tenant ID can
// contain it, so one tenant's keys are never a prefix of another's.
const parameterKeySeparator = "/"

// ParameterKVStore is the store the parameters are kept in. Each operation
// reaches the store of the tenant bound to its context, and is refused when
// that store cannot be opened. PutIfAbsent is decided by the store itself, so
// of two writers only one creates a key.
type ParameterKVStore interface {
	interfaces.KVStore
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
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

// kvParameterManager implements interfaces.ParameterManager over the store of
// the tenant each call was authorized for.
type kvParameterManager struct {
	store  ParameterKVStore
	logger interfaces.Logger
	closed atomic.Bool
}

// storedParameter is the serialized format for parameters in the KV store.
type storedParameter struct {
	Value    []byte                        `json:"value"`
	Metadata *interfaces.ParameterMetadata `json:"metadata"`
}

// newKVParameterManager creates a parameter manager over store.
func newKVParameterManager(store ParameterKVStore, logger interfaces.Logger) *kvParameterManager {
	return &kvParameterManager{store: store, logger: logger}
}

// tenantScope returns the context the call reaches the store with and the
// root of its tenant's keys. The tenant is the one the call was authorized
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

// read returns the stored bytes at key and whether there are any. Only a
// not-found answer means absent; every other failure is returned.
func (m *kvParameterManager) read(ctx context.Context, op, key string) ([]byte, bool, error) {
	data, err := m.store.Get(ctx, key)
	switch {
	case err != nil && errors.IsNotFound(err), err == nil && data == nil:
		return nil, false, nil
	case err != nil:
		return nil, false, parameterStoreError(op, "read parameter", err)
	}
	return data, true, nil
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
	key := root + path

	if !overwrite {
		_, found, err := m.read(ctx, op, key)
		if err != nil {
			return err
		}
		if found {
			return errors.NewParameterExistsError(path)
		}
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

	// Serialize the parameter
	stored := &storedParameter{
		Value:    value,
		Metadata: metadata,
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "kvParameterManager.StoreWithOptions",
			Err:  &api.OperationFailedError{Operation: "serialize parameter", Cause: err},
		}
	}

	if overwrite {
		if err := m.store.Put(ctx, key, data); err != nil {
			return parameterStoreError(op, "store parameter", err)
		}
	} else {
		// The store decides the create, so a writer that created the path
		// since the read above wins and this one is refused.
		created, err := m.store.PutIfAbsent(ctx, key, data)
		if err != nil {
			return parameterStoreError(op, "store parameter", err)
		}
		if !created {
			return errors.NewParameterExistsError(path)
		}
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
	data, found, err := m.read(ctx, op, root+path)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, errors.NewParameterNotFoundError(path)
	}

	// Deserialize
	var stored storedParameter
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "kvParameterManager.Get",
			Err:  &api.OperationFailedError{Operation: "deserialize parameter", Cause: err},
		}
	}

	// Check expiration
	if stored.Metadata.ExpiresAt != nil && time.Now().After(*stored.Metadata.ExpiresAt) {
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
	key := root + path
	_, found, err := m.read(ctx, op, key)
	if err != nil {
		return err
	}
	if !found {
		return errors.NewParameterNotFoundError(path)
	}
	if err := m.store.Delete(ctx, key); err != nil {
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

	const op = "kvParameterManager.List"
	ctx, root, err := m.tenantScope(ctx, op)
	if err != nil {
		return nil, "", err
	}
	keys, err := m.store.List(ctx, root+prefix)
	if err != nil {
		return nil, "", parameterStoreError(op, "list parameters", err)
	}

	// Filter and extract paths
	var paths []string
	for _, key := range keys {
		path, own := strings.CutPrefix(key, root)
		if !own || !strings.HasPrefix(path, prefix) {
			continue
		}

		// If not recursive, only include direct children
		if !recursive && prefix != "" {
			rel := strings.TrimPrefix(path, prefix)
			rel = strings.TrimPrefix(rel, "/")
			if strings.Contains(rel, "/") {
				continue
			}
		}

		paths = append(paths, path)
	}

	// Sort for consistent ordering
	sort.Strings(paths)

	// Apply cursor
	if cursor != "" {
		var filtered []string
		for _, p := range paths {
			if p > cursor {
				filtered = append(filtered, p)
			}
		}
		paths = filtered
	}

	// Apply limit
	var nextCursor string
	if limit > 0 && len(paths) > limit {
		nextCursor = paths[limit-1]
		paths = paths[:limit]
	}

	return paths, nextCursor, nil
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

// StoreBatch stores multiple parameters atomically.
func (m *kvParameterManager) StoreBatch(ctx context.Context, params []*interfaces.ParameterEntry, overwrite bool, opts *interfaces.StoreOptions) error {
	// Note: For true atomicity, this would need transaction support
	// For now, we store each parameter individually
	for _, p := range params {
		if err := m.StoreWithOptions(ctx, p.Path, p.Value, p.Metadata, overwrite, opts); err != nil {
			return err
		}
	}
	return nil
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

	// First get all parameters with the prefix
	allPaths, _, err := m.List(ctx, prefix, true, 0, "")
	if err != nil {
		return nil, "", err
	}

	// Filter by tags
	var matchingPaths []string
	for _, path := range allPaths {
		_, metadata, err := m.Get(ctx, path, false)
		if err != nil {
			// Deleted since the list, or expired: not a match.
			if errors.IsNotFound(err) {
				continue
			}
			return nil, "", err
		}

		// Check if all tags match
		matches := true
		for k, v := range tags {
			if metadata.Tags[k] != v {
				matches = false
				break
			}
		}

		if matches {
			matchingPaths = append(matchingPaths, path)
		}
	}

	// Sort
	sort.Strings(matchingPaths)

	// Apply cursor
	if cursor != "" {
		var filtered []string
		for _, p := range matchingPaths {
			if p > cursor {
				filtered = append(filtered, p)
			}
		}
		matchingPaths = filtered
	}

	// Apply limit
	var nextCursor string
	if limit > 0 && len(matchingPaths) > limit {
		nextCursor = matchingPaths[limit-1]
		matchingPaths = matchingPaths[:limit]
	}

	return matchingPaths, nextCursor, nil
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
