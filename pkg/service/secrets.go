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

// Package service provides the unified service facade for QuicBaaS.
// This file implements the SecretsService interface with multi-tenant isolation.
// When a tenantID is present in the request context, all operations are scoped
// to that tenant's namespace. When tenantID is empty, the system operates in
// single-tenant mode with no behavioral changes (full backward compatibility).
package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"strconv"
	"time"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/conv"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/metrics"
)

// secretsEnsurer is the narrow interface that secretsService.EnsureSecret
// type-asserts on the underlying SecretsManager when a caller requests
// a Vault-style generate-on-first-access operation. The canonical
// implementation lives on *secrets.Manager; any alternative backend
// (vault, k8s, file, memory) that wants to support EnsureSecret must
// implement the same method signature.
//
// The type is narrow on purpose: it is NOT added to interfaces.SecretsManager
// so that unrelated backends do not need stub implementations. Callers
// that only implement Store/Get will receive ErrEnsureSecretUnsupported
// from secretsService.EnsureSecret.
type secretsEnsurer interface {
	// EnsureSecretVersion returns the value with the version of the same
	// read or write that supplied it.
	EnsureSecretVersion(ctx context.Context, path string, spec *secrets.SecretSpec) (data []byte, version int, generated bool, err error)
}

// secretValue returns a stored secret's value: the "data" field StoreSecret
// writes, or the field EnsureSecret writes (secretValueFields), so the read
// APIs return an ensured secret and the versions its rotations write.
func secretValue(data map[string][]byte) ([]byte, bool) {
	for _, f := range secretValueFields {
		if v, ok := data[f]; ok {
			return v, true
		}
	}
	return nil, false
}

// ErrEnsureSecretUnsupported is returned by secretsService.EnsureSecret
// when the configured SecretsManager backend does not implement the
// optional EnsureSecret method.
var ErrEnsureSecretUnsupported = stderrors.New("secrets: EnsureSecret is not supported by the configured backend")

// secretsService is the concrete implementation of SecretsService.
// It orchestrates secret storage, versioning, and rotation through the SecretsManager.
// secretsVersionedStorer is the write half of the secrets manager's version
// contract, kept by secrets.Manager: a store reports the version the backend
// assigned to it. The service tells a writer that version and never predicts
// one — a count of the history is wrong once a version is pruned, and two
// concurrent writers predict the same number (go-quicbaas#179).
type secretsVersionedStorer interface {
	StoreVersion(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error)
	StoreVersionWithOptions(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, opts *interfaces.StoreOptions) (int, error)
}

// secretVersionKey is the metadata key a read reports its version under.
const secretVersionKey = "version"

// secretCurrentReadAttempts bounds how often GetSecret re-reads the current
// version when a concurrent retention prune removed the one it read.
const secretCurrentReadAttempts = 4

type secretsService struct {
	secretsManager interfaces.SecretsManager
	logger         interfaces.Logger
	metrics        *secretsMetrics
	// rotationUnscheduled is set when no scheduler performs rotation
	// policies: enabling one is refused rather than stored and never run.
	rotationUnscheduled bool
}

// rotationPolicyWriteAttempts bounds how often a rotation policy is
// re-applied over a write that landed between its read and its write.
const rotationPolicyWriteAttempts = 5

// manualRotationWriteAttempts bounds how often a manual rotation re-reads
// and re-applies its value over a write that landed between its read and
// its write. Every conflict means another writer committed, so this many
// concurrent rotators of one secret all finish.
const manualRotationWriteAttempts = 16

// secretsMetrics holds Prometheus metrics for secrets operations.
type secretsMetrics struct {
	secretsStoredTotal    *metrics.Counter
	secretsRetrievedTotal *metrics.Counter
	secretsRotatedTotal   *metrics.Counter
	secretsDeletedTotal   *metrics.Counter
	operationDuration     *metrics.HistogramVec
	operationErrors       *metrics.CounterVec
}

// newSecretsService creates a new secrets service.
func newSecretsService(secretsManager interfaces.SecretsManager, logger interfaces.Logger) *secretsService {
	svc := &secretsService{
		secretsManager: secretsManager,
		logger:         logger,
	}

	// Initialize metrics
	svc.initMetrics()

	return svc
}

// initMetrics initializes Prometheus metrics for the secrets service.
func (s *secretsService) initMetrics() {
	s.metrics = &secretsMetrics{
		secretsStoredTotal: metrics.NewCounter(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "secrets",
			Name:      "stored_total",
			Help:      "Total number of secrets stored",
		}),

		secretsRetrievedTotal: metrics.NewCounter(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "secrets",
			Name:      "retrieved_total",
			Help:      "Total number of secrets retrieved",
		}),

		secretsRotatedTotal: metrics.NewCounter(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "secrets",
			Name:      "rotated_total",
			Help:      "Total number of secrets rotated",
		}),

		secretsDeletedTotal: metrics.NewCounter(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "secrets",
			Name:      "deleted_total",
			Help:      "Total number of secrets deleted",
		}),

		operationDuration: metrics.NewHistogramVec(metrics.HistogramOpts{
			Namespace: "quicbaas",
			Subsystem: "secrets",
			Name:      "operation_duration_seconds",
			Help:      "Duration of secrets operations in seconds",
			Buckets:   []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
		}, []string{"operation"}),

		operationErrors: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "secrets",
			Name:      "operation_errors_total",
			Help:      "Total errors by operation type",
		}, []string{"operation", "error_type"}),
	}
}

// =============================================================================
// SecretsService Implementation
// =============================================================================

// StoreSecret stores a secret with optional metadata and encryption.
func (s *secretsService) StoreSecret(ctx context.Context, req *StoreSecretRequest) (*StoreSecretResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("store").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateStoreSecretRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("store", "invalid_input").Inc()
		}
		return nil, err
	}

	// Resolve the tenant namespace this write addresses. req.TenantID is
	// reconciled with the context tenant here rather than being applied to
	// the DEK alone, so the write lands in the namespace GetSecret reads
	// and a request naming another tenant is refused (go-quicbaas#534).
	tenantID, err := secretsScopedTenant(ctx, req.TenantID, "StoreSecret")
	if err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id":   req.SecretID,
			"secret_name": req.Name,
			"has_data":    len(req.Data) > 0,
			"tenant_id":   tenantID,
		}).Debug("Storing secret")
	}

	// Prepare secret data map
	secretData := map[string][]byte{
		"data": req.Data,
	}

	// Prepare metadata
	metadata := make(map[string]string)
	if req.Description != "" {
		metadata["description"] = req.Description
	}
	if req.ExpiresAt != nil {
		metadata["expires_at"] = req.ExpiresAt.Format(time.RFC3339)
	}
	for k, v := range req.Metadata {
		metadata[k] = v
	}
	for k, v := range req.Tags {
		metadata["tag:"+k] = v
	}

	// An expiry the reads cannot parse would make the secret unreadable, so
	// one set through the metadata is refused here.
	if raw := metadata[secretExpiresAtKey]; raw != "" {
		if _, parseErr := time.Parse(time.RFC3339, raw); parseErr != nil {
			return nil, &errors.QBError{
				Code: errors.ErrInvalidInput,
				Op:   "secrets.StoreSecret",
				Err:  &api.InvalidInputError{Message: "expires_at is not an RFC 3339 time"},
			}
		}
	}

	// Determine path and scope by tenant
	path := req.SecretID
	if path == "" {
		path = req.Name
	}
	scopedPath := secretsTenantScopedID(tenantID, path)
	if err := s.enforceServiceBinding(ctx, tenantID, path, "StoreSecret", true); err != nil {
		return nil, err
	}

	// Build StoreOptions if encryption options are specified
	var opts *interfaces.StoreOptions
	if req.TenantID != "" || req.KeyID != "" || req.Algorithm != "" {
		opts = &interfaces.StoreOptions{
			TenantID:      req.TenantID,
			KeyIdentifier: req.KeyID,
			Algorithm:     req.Algorithm,
		}

		// Store encryption metadata for retrieval
		if req.Algorithm != "" {
			metadata["encryption_algorithm"] = req.Algorithm
		}
		if req.KeyID != "" {
			metadata["encryption_key_id"] = req.KeyID
		}
		if req.TenantID != "" {
			metadata["encryption_tenant_id"] = req.TenantID
		}
	}

	// Store the secret; the backend assigns its version.
	version, err := s.storeSecretKeepingPolicy(ctx, path, scopedPath, secretData, metadata, opts)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("store", "store_failed").Inc()
		}
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"secret_id": scopedPath,
				"error":     err.Error(),
			}).Error("Failed to store secret")
		}
		code := secretFailureCode(err)
		if stderrors.Is(err, secrets.ErrWriteConflict) {
			code = errors.ErrConflict
		}
		return nil, &errors.QBError{
			Code: code,
			Op:   "secrets.StoreSecret",
			Err:  &api.OperationFailedError{Operation: "store secret", Cause: err},
		}
	}

	// Increment metrics
	if s.metrics != nil {
		s.metrics.secretsStoredTotal.Inc()
	}

	// Log success
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": scopedPath,
		}).Info("Secret stored successfully")
	}

	// Return the original (unscoped) path to callers
	return &StoreSecretResponse{
		SecretID:  path,
		Version:   version,
		Timestamp: time.Now(),
	}, nil
}

// GetSecret retrieves the latest version of a secret.
func (s *secretsService) GetSecret(ctx context.Context, req *GetSecretRequest) (*GetSecretResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("get").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateGetSecretRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get", "invalid_input").Inc()
		}
		return nil, err
	}

	// Resolve the tenant namespace this read addresses. GetSecretRequest
	// carries no tenant of its own, so this is the context tenant — routed
	// through the same resolver StoreSecret uses so the read and the write
	// can never compute different namespaces (go-quicbaas#534).
	tenantID, err := secretsScopedTenant(ctx, "", "GetSecret")
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "GetSecret"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "GetSecret", secretsWriteVerbs["GetSecret"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
			"version":   req.Version,
			"tenant_id": tenantID,
		}).Debug("Retrieving secret")
	}

	var requested int
	if req.Version > 0 {
		v, versionErr := secretVersionArg("secrets.GetSecret", req.Version)
		if versionErr != nil {
			if s.metrics != nil {
				s.metrics.operationErrors.With("get", "invalid_input").Inc()
			}
			return nil, versionErr
		}
		requested = v
	}

	// Retrieve the secret, its reported version and that version's write
	// time. A latest-version read is a pointer read, a version read and a
	// history read; a concurrent write's retention prune can remove the
	// version between them (ErrVersionNotFound or ErrVersionDestroyed from
	// the read, or a history without its write time). That is not an error
	// for the caller: the secret exists, so the whole current read is
	// retried and returns the version that replaced it. A requested version
	// that is gone is gone: one pruned before the read, or pruned between
	// the read and the history read, is not found.
	var (
		data      map[string][]byte
		metadata  map[string]string
		version   uint64
		createdAt time.Time
	)
	for attempt := 1; ; attempt++ {
		retry := req.Version == 0 && attempt < secretCurrentReadAttempts
		if requested > 0 {
			data, metadata, err = s.secretsManager.GetVersion(ctx, scopedID, requested)
		} else {
			data, metadata, err = s.secretsManager.Get(ctx, scopedID)
		}
		if err != nil && retry && (stderrors.Is(err, secrets.ErrVersionNotFound) || stderrors.Is(err, secrets.ErrVersionDestroyed)) {
			continue
		}
		if err != nil {
			break
		}
		// Every backend reports the version it returned, so the write-time
		// lookup below names the returned data's version even when a write
		// lands after the read (go-quicbaas#179).
		version, err = reportedSecretVersion(req.SecretID, metadata)
		if err != nil {
			return nil, &errors.QBError{Code: errors.ErrInternal, Op: "secrets.GetSecret", Err: err}
		}
		// created_at is when the returned version was written, as the store
		// recorded it — never the time of this read (go-quicbaas#179).
		times, timesErr := s.loadSecretWriteTimes(ctx, scopedID)
		if timesErr != nil {
			if s.metrics != nil {
				s.metrics.operationErrors.With("get", "write_times").Inc()
			}
			return nil, &errors.QBError{
				Code: secretLookupCode(timesErr),
				Op:   "secrets.GetSecret",
				Err:  &api.OperationFailedError{Operation: "read secret write times", Cause: timesErr},
			}
		}
		backendVersion, versionErr := secretVersionArg("secrets.GetSecret", version)
		if versionErr != nil {
			return nil, versionErr
		}
		var recorded bool
		createdAt, recorded = times.byVersion[backendVersion]
		if recorded {
			break
		}
		if retry {
			continue
		}
		if requested > 0 {
			// A write's retention prune between the version read and the
			// history read removed the requested version: recheck it, and
			// report a version that is now gone as not found.
			if _, _, recheckErr := s.secretsManager.GetVersion(ctx, scopedID, requested); recheckErr != nil && secretLookupCode(recheckErr) == errors.ErrNotFound {
				err = recheckErr
				break
			}
		}
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "secrets.GetSecret",
			Err:  &api.NotFoundError{Resource: "secret version write time", ID: req.SecretID},
		}
	}

	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("get", "not_found").Inc()
		}
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"secret_id": req.SecretID,
				"error":     err.Error(),
			}).Warn("Secret not found")
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.GetSecret",
			Err:  &api.OperationFailedError{Operation: "find secret", Cause: err},
		}
	}

	// Check if secret is disabled: a disabled secret refuses every version,
	// not only the latest one that records the disabled status.
	disabled := metadata["status"] == string(SecretStatusDisabled)
	if !disabled && req.Version > 0 {
		disabled, err = s.secretDisabled(ctx, scopedID, metadata)
	}
	if err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get", "status_failed").Inc()
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.GetSecret",
			Err:  &api.OperationFailedError{Operation: "read secret status", Cause: err},
		}
	}
	if disabled {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get", "disabled").Inc()
		}
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"secret_id": req.SecretID,
			}).Warn("Secret is disabled")
		}
		return nil, &errors.QBError{
			Code: errors.ErrForbidden,
			Op:   "secrets.GetSecret",
			Err:  &api.InvalidInputError{Message: "secret is disabled"},
		}
	}

	if err := s.refuseExpired(ctx, "secrets.GetSecret", req.SecretID, scopedID, metadata, req.Version == 0); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get", "expired").Inc()
		}
		return nil, err
	}

	// Extract secret data
	secretData, ok := secretValue(data)
	if !ok {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get", "invalid_data").Inc()
		}
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "secrets.GetSecret",
			Err:  &api.NotFoundError{Resource: "secret data field", ID: req.SecretID},
		}
	}

	// Increment metrics
	if s.metrics != nil {
		s.metrics.secretsRetrievedTotal.Inc()
	}

	// Parse metadata
	respMetadata := make(map[string]string)
	for k, v := range metadata {
		if k != "description" && k != "expires_at" && (len(k) < 4 || k[:4] != "tag:") {
			respMetadata[k] = v
		}
	}

	// Extract encryption info from metadata
	algorithm := metadata["encryption_algorithm"]
	keyIdentifier := metadata["encryption_key_id"]
	if keyIdentifier == "" {
		keyIdentifier = metadata["encryption_tenant_id"]
	}

	// Return the original (unscoped) secret ID to callers
	return &GetSecretResponse{
		SecretID:      req.SecretID,
		Version:       version,
		Data:          secretData,
		Metadata:      respMetadata,
		CreatedAt:     createdAt,
		Timestamp:     time.Now(),
		Algorithm:     algorithm,
		KeyIdentifier: keyIdentifier,
	}, nil
}

// ListSecrets returns all secrets accessible to the authenticated user.
func (s *secretsService) ListSecrets(ctx context.Context, req *ListSecretsRequest) (*ListSecretsResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("list").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if req == nil {
		req = &ListSecretsRequest{}
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the list prefix by tenant
	prefix := listSecretsPrefix(req)
	scopedPrefix := secretsTenantListPrefix(tenantID) + prefix

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"prefix":    prefix,
			"limit":     req.Limit,
			"cursor":    req.Cursor,
			"tenant_id": tenantID,
		}).Debug("Listing secrets")
	}

	// List secrets from secrets manager with tenant-scoped prefix
	paths, err := s.secretsManager.List(ctx, scopedPrefix)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("list", "list_failed").Inc()
		}
		return nil, &errors.QBError{
			Code: secretFailureCode(err),
			Op:   "secrets.ListSecrets",
			Err:  &api.OperationFailedError{Operation: "list secrets", Cause: err},
		}
	}

	// Convert paths to Secret objects, stripping tenant prefix from results
	visible := make(map[string]*Secret, len(paths))
	visiblePaths := make([]string, 0, len(paths))
	now := time.Now()
	for _, path := range paths {
		// Filter: only include secrets that belong to this tenant
		if !secretsTenantBelongsTo(tenantID, path) || !s.serviceBindingListable(ctx, tenantID, path) {
			continue
		}

		// Get metadata for each secret
		_, metadata, err := s.secretsManager.Get(ctx, path)
		if err != nil {
			if sealRefusal(err) {
				return nil, err
			}
			continue // Skip secrets we can't read
		}
		if secretExpired(metadata, now) {
			continue
		}

		// The stored write times, never the time of this listing
		// (go-quicbaas#179). A secret whose history cannot be read is
		// skipped like one whose data cannot be read.
		times, err := s.loadSecretWriteTimes(ctx, path)
		if err != nil {
			continue
		}
		currentVersion, err := backendSecretVersion("secrets.ListSecrets", times.latest)
		if err != nil {
			continue
		}

		// Strip tenant prefix for the response
		strippedPath := secretsTenantStripID(tenantID, path)

		secret := &Secret{
			SecretID:       strippedPath,
			Name:           strippedPath,
			Description:    metadata["description"],
			CurrentVersion: currentVersion,
			CreatedAt:      times.created,
			UpdatedAt:      times.updated,
		}

		// Parse tags from metadata
		tags := make(map[string]string)
		for k, v := range metadata {
			if len(k) > 4 && k[:4] == "tag:" {
				tags[k[4:]] = v
			}
		}
		if len(tags) > 0 {
			secret.Tags = tags
		}

		visible[strippedPath] = secret
		visiblePaths = append(visiblePaths, strippedPath)
	}

	// Page what the caller may see, never the paths left out above.
	total := len(visiblePaths)
	page, nextCursor, err := secretsPage("secrets.ListSecrets", visiblePaths, req.Limit, req.Cursor)
	if err != nil {
		return nil, err
	}
	paginatedSecrets := make([]*Secret, 0, len(page))
	for _, path := range page {
		paginatedSecrets = append(paginatedSecrets, visible[path])
	}

	return &ListSecretsResponse{
		Secrets:    paginatedSecrets,
		NextCursor: nextCursor,
		HasMore:    nextCursor != "",
		TotalCount: total,
		Timestamp:  time.Now(),
	}, nil
}

// DeleteSecret permanently removes a secret and all its versions.
func (s *secretsService) DeleteSecret(ctx context.Context, req *DeleteSecretRequest) (*DeleteSecretResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("delete").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateDeleteSecretRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("delete", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "DeleteSecret"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "DeleteSecret", secretsWriteVerbs["DeleteSecret"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id":          req.SecretID,
			"permanently_delete": req.PermanentlyDelete,
			"tenant_id":          tenantID,
		}).Debug("Deleting secret")
	}

	// Delete secret using tenant-scoped ID
	if req.PermanentlyDelete {
		err = s.secretsManager.Destroy(ctx, scopedID)
	} else {
		err = s.secretsManager.Delete(ctx, scopedID)
	}

	if err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("delete", "delete_failed").Inc()
		}
		// A path absent from the caller's namespace — including one that
		// exists only in another tenant's — is not_found, as on every
		// other verb, not an internal failure (go-quicbaas#281).
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.DeleteSecret",
			Err:  &api.OperationFailedError{Operation: "delete secret", Cause: err},
		}
	}

	// Increment metrics
	if s.metrics != nil {
		s.metrics.secretsDeletedTotal.Inc()
	}

	// Log success
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
		}).Info("Secret deleted successfully")
	}

	// Return the original (unscoped) secret ID to callers
	return &DeleteSecretResponse{
		SecretID:  req.SecretID,
		Deleted:   true,
		Timestamp: time.Now(),
	}, nil
}

// GetSecretVersion retrieves a specific version of a secret.
func (s *secretsService) GetSecretVersion(ctx context.Context, req *GetSecretVersionRequest) (*GetSecretVersionResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("get_version").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateGetSecretVersionRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_version", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "GetSecretVersion"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "GetSecretVersion", secretsWriteVerbs["GetSecretVersion"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
			"version":   req.Version,
			"tenant_id": tenantID,
		}).Debug("Retrieving secret version")
	}

	// Get secret version from secrets manager using tenant-scoped ID
	versionNumber, err := secretVersionArg("secrets.GetSecretVersion", req.Version)
	if err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_version", "invalid_input").Inc()
		}
		return nil, err
	}
	data, metadata, err := s.secretsManager.GetVersion(ctx, scopedID, versionNumber)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_version", "not_found").Inc()
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.GetSecretVersion",
			Err:  &api.OperationFailedError{Operation: "find secret version", Cause: err},
		}
	}

	// A disabled secret is refused as GetSecret refuses it: no version's
	// payload leaves the service. The secret's status is that of its latest
	// version, so an older version written while it was enabled is refused
	// too.
	disabled, err := s.secretDisabled(ctx, scopedID, metadata)
	if err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_version", "status_failed").Inc()
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.GetSecretVersion",
			Err:  &api.OperationFailedError{Operation: "read secret status", Cause: err},
		}
	}
	if disabled {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_version", "disabled").Inc()
		}
		return nil, &errors.QBError{
			Code: errors.ErrForbidden,
			Op:   "secrets.GetSecretVersion",
			Err:  &api.InvalidInputError{Message: "secret is disabled"},
		}
	}

	if err := s.refuseExpired(ctx, "secrets.GetSecretVersion", req.SecretID, scopedID, metadata, false); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_version", "expired").Inc()
		}
		return nil, err
	}

	// Extract secret data
	secretData, ok := secretValue(data)
	if !ok {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "secrets.GetSecretVersion",
			Err:  &api.NotFoundError{Resource: "secret data field", ID: req.SecretID},
		}
	}

	// The version's author lives in the backend's per-version record, which
	// GetVersion does not return. An outage reading it fails the call rather
	// than answering with an empty created_by that reads as "nobody" (#862).
	// A version pruned between the two reads is reported not-found.
	record, err := s.secretVersionRecord(ctx, scopedID, versionNumber)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_version", "list_failed").Inc()
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.GetSecretVersion",
			Err:  &api.OperationFailedError{Operation: "read secret version author", Cause: err},
		}
	}

	// Build version response with original (unscoped) secret ID
	version := &SecretVersion{
		SecretID:  req.SecretID,
		Version:   req.Version,
		Data:      secretData,
		Metadata:  metadata,
		CreatedAt: record.CreatedAt,
		CreatedBy: record.CreatedBy,
	}

	return &GetSecretVersionResponse{
		Version:   version,
		Timestamp: time.Now(),
	}, nil
}

// secretDisabled reports whether the secret at scopedID is disabled. A read
// of version N carries version N's metadata, but the secret's status is the
// one its latest version records: UpdateSecretStatus writes a new version and
// leaves the earlier ones as they were. metadata, the metadata of the version
// read, answers when it is disabled itself; otherwise the latest version's
// status is read, and an error reading it fails closed.
func (s *secretsService) secretDisabled(ctx context.Context, scopedID string, metadata map[string]string) (bool, error) {
	if metadata["status"] == string(SecretStatusDisabled) {
		return true, nil
	}
	_, latest, err := s.secretsManager.Get(ctx, scopedID)
	if err != nil {
		return false, err
	}
	return latest["status"] == string(SecretStatusDisabled), nil
}

// secretVersionRecord returns the backend's record of one version of the
// secret at scopedID: its author and write time. A version the listing shows
// deleted, or no longer lists, was pruned or deleted after the caller read
// it: it is read again, and a version that is now gone returns that read's
// error, so the caller reports it not-found rather than answering with a
// record for a version that no longer exists. A version still readable that
// the backend lists no record for yields a record carrying only the version
// number.
func (s *secretsService) secretVersionRecord(ctx context.Context, scopedID string, version int) (*interfaces.SecretVersionMetadata, error) {
	versions, err := s.secretsManager.ListVersions(ctx, scopedID)
	if err != nil {
		return nil, err
	}
	var entry *interfaces.SecretVersionMetadata
	for _, vm := range versions {
		if vm != nil && vm.Version == version {
			entry = vm
			break
		}
	}
	if entry == nil || entry.Deleted {
		if _, _, recheckErr := s.secretsManager.GetVersion(ctx, scopedID, version); recheckErr != nil {
			return nil, recheckErr
		}
	}
	if entry == nil {
		return &interfaces.SecretVersionMetadata{Version: version}, nil
	}
	return entry, nil
}

// secretWriteTimes is what the store records about when each version of a
// secret was written.
type secretWriteTimes struct {
	// created is the earliest recorded version write: the secret's creation.
	created time.Time
	// updated is when the latest version was written: the last write.
	updated time.Time
	// latest is the highest recorded version number.
	latest int
	// byVersion maps each recorded version to its write time.
	byVersion map[int]time.Time
}

// loadSecretWriteTimes reads the per-version write times the store keeps
// for scopedID. Destroyed versions still count: their write time is history.
func (s *secretsService) loadSecretWriteTimes(ctx context.Context, scopedID string) (*secretWriteTimes, error) {
	versions, err := s.secretsManager.ListVersions(ctx, scopedID)
	if err != nil {
		return nil, err
	}
	times := &secretWriteTimes{byVersion: make(map[int]time.Time, len(versions))}
	for _, vm := range versions {
		if vm == nil {
			continue
		}
		// A destroyed or pruned version keeps its write time as history (the
		// secret's created_at can be its tombstone's), but it holds no data:
		// a read that returned its payload raced the prune, and must find
		// no write time for it so the read is retried.
		if !vm.Deleted {
			times.byVersion[vm.Version] = vm.CreatedAt
		}
		if times.created.IsZero() || vm.CreatedAt.Before(times.created) {
			times.created = vm.CreatedAt
		}
		if vm.Version > times.latest {
			times.latest = vm.Version
			times.updated = vm.CreatedAt
		}
	}
	return times, nil
}

// secretVersionArg converts a requested secret version to the int the
// secrets manager takes. A version beyond int is invalid input.
func secretVersionArg(op string, version uint64) (int, error) {
	v, err := conv.SafeUint64ToInt(version)
	if err != nil {
		return 0, &errors.QBError{Code: errors.ErrInvalidInput, Op: op, Err: err}
	}
	return v, nil
}

// backendSecretVersion converts a version reported by the secrets manager
// to the API's unsigned version. A negative version means the backend's
// metadata is corrupt.
func backendSecretVersion(op string, version int) (uint64, error) {
	v, err := conv.SafeIntToUint64(version)
	if err != nil {
		return 0, &errors.QBError{Code: errors.ErrInternal, Op: op, Err: err}
	}
	return v, nil
}

// storeSecretVersion writes a new version of the secret at scopedID and
// returns the version the backend assigned to this write. The version key is
// dropped from metadata first: a read reports it, so a value carried over
// from an earlier read, or supplied by a caller, would name another version.
func (s *secretsService) storeSecretVersion(ctx context.Context, secretID, scopedID string, data map[string][]byte, metadata map[string]string, opts *interfaces.StoreOptions) (uint64, error) {
	storer, ok := s.secretsManager.(secretsVersionedStorer)
	if !ok {
		return 0, &SecretVersionNotReportedError{Operation: "write", SecretID: secretID}
	}
	delete(metadata, secretVersionKey)

	var version int
	var err error
	if opts != nil {
		version, err = storer.StoreVersionWithOptions(ctx, scopedID, data, metadata, opts)
	} else {
		version, err = storer.StoreVersion(ctx, scopedID, data, metadata)
	}
	if err != nil {
		return 0, err
	}
	if version <= 0 {
		return 0, &SecretVersionNotReportedError{Operation: "write", SecretID: secretID}
	}
	return uint64(version), nil
}

// reportedSecretVersion is the version a read's metadata names. Every
// backend reports it, so a read without one breaks the manager's contract.
func reportedSecretVersion(secretID string, metadata map[string]string) (uint64, error) {
	version, err := strconv.ParseUint(metadata[secretVersionKey], 10, 64)
	if err != nil || version == 0 {
		return 0, &SecretVersionNotReportedError{Operation: "read", SecretID: secretID}
	}
	return version, nil
}

// ListSecretVersions returns all versions of a secret.
func (s *secretsService) ListSecretVersions(ctx context.Context, req *ListSecretVersionsRequest) (*ListSecretVersionsResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("list_versions").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateListSecretVersionsRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("list_versions", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "ListSecretVersions"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "ListSecretVersions", secretsWriteVerbs["ListSecretVersions"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
			"tenant_id": tenantID,
		}).Debug("Listing secret versions")
	}

	// List versions from secrets manager using tenant-scoped ID
	versionMetadata, err := s.secretsManager.ListVersions(ctx, scopedID)
	if err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("list_versions", "list_failed").Inc()
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.ListSecretVersions",
			Err:  &api.OperationFailedError{Operation: "list secret versions", Cause: err},
		}
	}

	// Convert to SecretVersion objects using actual metadata from backend
	// Return the original (unscoped) secret ID in each version
	versions := make([]*SecretVersion, 0, len(versionMetadata))
	for _, vm := range versionMetadata {
		// A pruned version (the creation-time tombstone retention keeps)
		// reads and rolls back as not-found, so it is not listed.
		if vm.Pruned {
			continue
		}
		versionNumber, err := backendSecretVersion("secrets.ListSecretVersions", vm.Version)
		if err != nil {
			if s.metrics != nil {
				s.metrics.operationErrors.With("list_versions", "list_failed").Inc()
			}
			return nil, err
		}
		version := &SecretVersion{
			SecretID:  req.SecretID,
			Version:   versionNumber,
			CreatedAt: vm.CreatedAt,
			CreatedBy: vm.CreatedBy,
		}
		// A destroyed version is listed as history, marked deleted: its
		// write time stays, its data is gone.
		if vm.Deleted {
			version.DeletedAt = vm.DeletedAt
		}
		versions = append(versions, version)
	}

	return &ListSecretVersionsResponse{
		Versions:   versions,
		NextCursor: "",
		HasMore:    false,
		Timestamp:  time.Now(),
	}, nil
}

// RollbackSecret rolls back to a previous version of a secret.
func (s *secretsService) RollbackSecret(ctx context.Context, req *RollbackSecretRequest) (*RollbackSecretResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("rollback").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateRollbackSecretRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("rollback", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "RollbackSecret"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "RollbackSecret", secretsWriteVerbs["RollbackSecret"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id":      req.SecretID,
			"target_version": req.TargetVersion,
			"tenant_id":      tenantID,
		}).Debug("Rolling back secret")
	}

	// Rollback through secrets manager using tenant-scoped ID
	targetVersion, err := secretVersionArg("secrets.RollbackSecret", req.TargetVersion)
	if err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("rollback", "invalid_input").Inc()
		}
		return nil, err
	}
	rollbacker, ok := s.secretsManager.(secretsVersionRollbacker)
	if !ok {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "secrets.RollbackSecret",
			Err:  &SecretVersionNotReportedError{Operation: "rollback", SecretID: req.SecretID},
		}
	}
	stored, err := rollbacker.RollbackVersion(ctx, scopedID, targetVersion)
	newVersion, err := checkedStoredVersion(req.SecretID, stored, err)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("rollback", "rollback_failed").Inc()
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.RollbackSecret",
			Err:  &api.OperationFailedError{Operation: "rollback secret", Cause: err},
		}
	}

	// Log success
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
		}).Info("Secret rolled back successfully")
	}

	// Return the original (unscoped) secret ID to callers
	return &RollbackSecretResponse{
		SecretID:   req.SecretID,
		NewVersion: newVersion,
		Timestamp:  time.Now(),
	}, nil
}

// RotateSecret manually rotates a secret to a new value.
func (s *secretsService) RotateSecret(ctx context.Context, req *RotateSecretRequest) (*RotateSecretResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("rotate").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateRotateSecretRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("rotate", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "RotateSecret"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "RotateSecret", secretsWriteVerbs["RotateSecret"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
			"tenant_id": tenantID,
		}).Debug("Rotating secret")
	}

	// The new value is written conditionally on the read it replaces, so a
	// write committed in between (a scheduled rotation advancing the
	// deadline, a policy change) is never overwritten with the stale
	// metadata: the rotation re-reads and merges again, a bounded number of
	// times, and the old version it reports is the one it replaced.
	oldVersion, newVersion, err := s.rotateSecretIfCurrent(ctx, req, scopedID)
	if err != nil {
		return nil, err
	}

	// Increment metrics
	if s.metrics != nil {
		s.metrics.secretsRotatedTotal.Inc()
	}

	// Log success
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id":   req.SecretID,
			"old_version": oldVersion,
			"new_version": newVersion,
		}).Info("Secret rotated successfully")
	}

	// Return the original (unscoped) secret ID to callers
	return &RotateSecretResponse{
		SecretID:   req.SecretID,
		OldVersion: oldVersion,
		NewVersion: newVersion,
		Timestamp:  time.Now(),
	}, nil
}

// rotateSecretIfCurrent stores req.NewData as the secret's next version,
// merged over the metadata of the read it replaces, and conditional on that
// read still being current. On a write conflict it re-reads and merges again
// up to manualRotationWriteAttempts times; a manager that cannot condition
// its write is refused rather than writing blind.
func (s *secretsService) rotateSecretIfCurrent(ctx context.Context, req *RotateSecretRequest, scopedID string) (uint64, uint64, error) {
	const op = "secrets.RotateSecret"
	storer, ok := s.secretsManager.(secretsConditionalStorer)
	if !ok {
		return 0, 0, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   op,
			Err:  &SecretVersionNotReportedError{Operation: "rotate write", SecretID: req.SecretID},
		}
	}
	for attempt := 0; attempt < manualRotationWriteAttempts; attempt++ {
		data, metadata, lifetime, err := s.readSecretForWrite(ctx, scopedID)
		if err != nil {
			if sealRefusal(err) {
				return 0, 0, err
			}
			if s.metrics != nil {
				s.metrics.operationErrors.With("rotate", "not_found").Inc()
			}
			return 0, 0, &errors.QBError{
				Code: secretLookupCode(err),
				Op:   op,
				Err:  &api.OperationFailedError{Operation: "find secret", Cause: err},
			}
		}
		// The version being replaced is the one the read reported.
		oldVersion, err := reportedSecretVersion(req.SecretID, metadata)
		if err != nil {
			return 0, 0, &errors.QBError{Code: errors.ErrInternal, Op: op, Err: err}
		}
		newMetadata := make(map[string]string, len(metadata)+len(req.Metadata))
		for k, v := range metadata {
			newMetadata[k] = v
		}
		for k, v := range req.Metadata {
			newMetadata[k] = v
		}
		delete(newMetadata, secretVersionKey)
		// The new version keeps the expiry, so a value stored under one that
		// has passed could never be read.
		if secretExpired(newMetadata, time.Now()) {
			return 0, 0, &errors.QBError{
				Code: errors.ErrNotFound,
				Op:   op,
				Err:  &SecretExpiredError{SecretID: req.SecretID, ExpiresAt: newMetadata[secretExpiresAtKey]},
			}
		}

		expected := secrets.ReadVersion{Version: int(oldVersion), Data: data, Metadata: metadata, Lifetime: lifetime}
		version, err := storer.StoreVersionIfCurrent(ctx, scopedID, expected, map[string][]byte{"data": req.NewData}, newMetadata)
		if err != nil && stderrors.Is(err, secrets.ErrWriteConflict) {
			continue
		}
		if err == nil && version <= 0 {
			err = &SecretVersionNotReportedError{Operation: "write", SecretID: req.SecretID}
		}
		if err != nil {
			if sealRefusal(err) {
				return 0, 0, err
			}
			if s.metrics != nil {
				s.metrics.operationErrors.With("rotate", "store_failed").Inc()
			}
			return 0, 0, &errors.QBError{
				Code: secretFailureCode(err),
				Op:   op,
				Err:  &api.OperationFailedError{Operation: "rotate secret", Cause: err},
			}
		}
		return oldVersion, uint64(version), nil
	}
	if s.metrics != nil {
		s.metrics.operationErrors.With("rotate", "conflict").Inc()
	}
	return 0, 0, &errors.QBError{
		Code: errors.ErrConflict,
		Op:   op,
		Err:  &api.OperationFailedError{Operation: "rotate secret", Cause: secrets.ErrWriteConflict},
	}
}

// SetRotationPolicy sets or updates the automatic rotation policy.
func (s *secretsService) SetRotationPolicy(ctx context.Context, req *SetRotationPolicyRequest) (*SetRotationPolicyResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("set_rotation_policy").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateSetRotationPolicyRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("set_rotation_policy", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "SetRotationPolicy"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "SetRotationPolicy", secretsWriteVerbs["SetRotationPolicy"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
			"enabled":   req.Policy.Enabled,
			"tenant_id": tenantID,
		}).Debug("Setting rotation policy")
	}

	if req.Policy.Enabled && s.rotationUnscheduled {
		if s.metrics != nil {
			s.metrics.operationErrors.With("set_rotation_policy", "no_scheduler").Inc()
		}
		return nil, &errors.QBError{
			Code: errors.ErrPreconditionFailed,
			Op:   "secrets.SetRotationPolicy",
			Err:  &SecretRotationNotScheduledError{SecretID: req.SecretID},
		}
	}
	stored, err := s.storeRotationPolicy(ctx, req, scopedID)
	if err != nil {
		return nil, err
	}

	// Return the original (unscoped) secret ID to callers
	return &SetRotationPolicyResponse{
		SecretID:  req.SecretID,
		Policy:    stored,
		Timestamp: time.Now(),
	}, nil
}

// storeRotationPolicy writes req's policy into the secret's metadata as a
// new version carrying the payload it was read with. The payload and
// metadata come from one read, and the write is conditional on that
// read's record: a write committed in between is never overwritten by
// the stale payload; the setter re-reads and applies the policy again on
// top of it, a bounded number of times. A manager that cannot condition
// its write refuses rather than writing blind.
//
// An enabled policy whose caller named no deadline (MCP declares none)
// keeps the stored deadline when the stored policy is already enabled at
// the same interval, so an edit of retention alone never moves the next
// rotation; otherwise the first deadline is one interval from now. The
// policy written is returned.
func (s *secretsService) storeRotationPolicy(ctx context.Context, req *SetRotationPolicyRequest, scopedID string) (*SecretRotationPolicy, error) {
	const op = "secrets.SetRotationPolicy"
	storer, ok := s.secretsManager.(secretsConditionalStorer)
	if !ok {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   op,
			Err:  &SecretVersionNotReportedError{Operation: "rotation policy write", SecretID: req.SecretID},
		}
	}
	for attempt := 0; attempt < rotationPolicyWriteAttempts; attempt++ {
		data, metadata, lifetime, err := s.readSecretForWrite(ctx, scopedID)
		if err != nil {
			if sealRefusal(err) {
				return nil, err
			}
			if s.metrics != nil {
				s.metrics.operationErrors.With("set_rotation_policy", "not_found").Inc()
			}
			return nil, &errors.QBError{
				Code: secretLookupCode(err),
				Op:   op,
				Err:  &api.OperationFailedError{Operation: "find secret", Cause: err},
			}
		}
		read, perr := strconv.Atoi(metadata[secretVersionKey])
		if perr != nil || read <= 0 {
			return nil, &errors.QBError{
				Code: errors.ErrInternal,
				Op:   op,
				Err:  &SecretVersionNotReportedError{Operation: "rotation policy read", SecretID: req.SecretID},
			}
		}
		if req.Policy.Enabled {
			// An enabled policy promises a new value every interval: it is
			// accepted only for a secret that records how to make one.
			if _, _, rerr := secretRotationSpec(req.SecretID, data, metadata); rerr != nil {
				if s.metrics != nil {
					s.metrics.operationErrors.With("set_rotation_policy", "no_spec").Inc()
				}
				return nil, &errors.QBError{Code: errors.ErrPreconditionFailed, Op: op, Err: rerr}
			}
		}
		newMetadata := make(map[string]string, len(metadata)+5)
		for k, v := range metadata {
			newMetadata[k] = v
		}
		delete(newMetadata, secretVersionKey)
		policy := *req.Policy
		if policy.Enabled && policy.NextRotation.IsZero() {
			policy.NextRotation = rotationDeadlineToKeep(metadata, policy.Interval)
		}
		newMetadata["rotation_enabled"] = fmt.Sprintf("%t", policy.Enabled)
		newMetadata["rotation_interval"] = policy.Interval.String()
		newMetadata["rotation_next"] = policy.NextRotation.Format(time.RFC3339Nano)
		newMetadata[secretRotationRetainKey] = strconv.Itoa(policy.RetainVersions)
		newMetadata["rotation_lambda"] = policy.RotationLambda

		expected := secrets.ReadVersion{Version: read, Data: data, Metadata: metadata, Lifetime: lifetime}
		_, err = storer.StoreVersionIfCurrent(ctx, scopedID, expected, data, newMetadata)
		if err != nil && stderrors.Is(err, secrets.ErrWriteConflict) {
			continue
		}
		if err != nil {
			if sealRefusal(err) {
				return nil, err
			}
			if s.metrics != nil {
				s.metrics.operationErrors.With("set_rotation_policy", "update_failed").Inc()
			}
			return nil, &errors.QBError{
				Code: secretFailureCode(err),
				Op:   op,
				Err:  &api.OperationFailedError{Operation: "set rotation policy", Cause: err},
			}
		}
		return &policy, nil
	}
	if s.metrics != nil {
		s.metrics.operationErrors.With("set_rotation_policy", "conflict").Inc()
	}
	return nil, &errors.QBError{
		Code: errors.ErrConflict,
		Op:   op,
		Err:  &api.OperationFailedError{Operation: "set rotation policy", Cause: secrets.ErrWriteConflict},
	}
}

// GetRotationPolicy retrieves the current rotation policy for a secret.
func (s *secretsService) GetRotationPolicy(ctx context.Context, req *GetRotationPolicyRequest) (*GetRotationPolicyResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("get_rotation_policy").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateGetRotationPolicyRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_rotation_policy", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "GetRotationPolicy"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "GetRotationPolicy", secretsWriteVerbs["GetRotationPolicy"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
			"tenant_id": tenantID,
		}).Debug("Getting rotation policy")
	}

	// Get secret metadata using tenant-scoped ID
	_, metadata, err := s.secretsManager.Get(ctx, scopedID)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_rotation_policy", "not_found").Inc()
		}
		return nil, &errors.QBError{
			Code: secretLookupCode(err),
			Op:   "secrets.GetRotationPolicy",
			Err:  &api.OperationFailedError{Operation: "find secret", Cause: err},
		}
	}

	// Parse rotation policy from metadata
	policy := &SecretRotationPolicy{
		Enabled: false,
	}

	if enabled, ok := metadata["rotation_enabled"]; ok && enabled == "true" {
		policy.Enabled = true
	}
	if interval, ok := metadata["rotation_interval"]; ok {
		if d, err := time.ParseDuration(interval); err == nil {
			policy.Interval = d
		}
	}
	if next, ok := metadata["rotation_next"]; ok {
		if t, err := time.Parse(time.RFC3339Nano, next); err == nil {
			policy.NextRotation = t
		}
	}
	if retain, ok := metadata[secretRotationRetainKey]; ok {
		if n, err := strconv.Atoi(retain); err == nil && n >= 0 {
			policy.RetainVersions = n
		}
	}
	policy.RotationLambda = metadata["rotation_lambda"]

	// Return the original (unscoped) secret ID to callers
	return &GetRotationPolicyResponse{
		SecretID:  req.SecretID,
		Policy:    policy,
		Timestamp: time.Now(),
	}, nil
}

// UpdateSecretStatus enables or disables a secret.
func (s *secretsService) UpdateSecretStatus(ctx context.Context, req *UpdateSecretStatusRequest) (*UpdateSecretStatusResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("update_status").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := s.validateUpdateSecretStatusRequest(req); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("update_status", "invalid_input").Inc()
		}
		return nil, err
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the secret ID by tenant
	scopedID := secretsTenantScopedID(tenantID, req.SecretID)

	// Enforce tenant access on the scoped ID
	if err := enforceSecretsTenantAccess(tenantID, scopedID, "UpdateSecretStatus"); err != nil {
		return nil, err
	}
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "UpdateSecretStatus", secretsWriteVerbs["UpdateSecretStatus"]); err != nil {
		return nil, err
	}

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id": req.SecretID,
			"status":    req.Status,
			"tenant_id": tenantID,
		}).Debug("Updating secret status")
	}

	oldStatus, err := s.storeSecretStatus(ctx, req, scopedID)
	if err != nil {
		return nil, err
	}

	// Log success
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"secret_id":  req.SecretID,
			"old_status": oldStatus,
			"new_status": req.Status,
		}).Info("Secret status updated successfully")
	}

	// Return the original (unscoped) secret ID to callers
	return &UpdateSecretStatusResponse{
		SecretID:  req.SecretID,
		OldStatus: oldStatus,
		NewStatus: req.Status,
		Timestamp: time.Now(),
	}, nil
}

// storeSecretStatus writes req's status over the record it read, only while
// that record is still the current one: a scheduled rotation or a policy
// change that lands between the read and the write is kept, and the status
// edit is retried over it, as storeRotationPolicy retries a policy. It
// returns the status the edited record carried.
func (s *secretsService) storeSecretStatus(ctx context.Context, req *UpdateSecretStatusRequest, scopedID string) (SecretStatus, error) {
	const op = "secrets.UpdateSecretStatus"
	storer, ok := s.secretsManager.(secretsConditionalStorer)
	if !ok {
		return "", &errors.QBError{
			Code: errors.ErrInternal,
			Op:   op,
			Err:  &SecretVersionNotReportedError{Operation: "status write", SecretID: req.SecretID},
		}
	}
	for attempt := 0; attempt < rotationPolicyWriteAttempts; attempt++ {
		data, metadata, lifetime, err := s.readSecretForWrite(ctx, scopedID)
		if err != nil {
			if sealRefusal(err) {
				return "", err
			}
			if s.metrics != nil {
				s.metrics.operationErrors.With("update_status", "not_found").Inc()
			}
			return "", &errors.QBError{
				Code: secretLookupCode(err),
				Op:   op,
				Err:  &api.OperationFailedError{Operation: "find secret", Cause: err},
			}
		}
		read, perr := strconv.Atoi(metadata[secretVersionKey])
		if perr != nil || read <= 0 {
			return "", &errors.QBError{
				Code: errors.ErrInternal,
				Op:   op,
				Err:  &SecretVersionNotReportedError{Operation: "status read", SecretID: req.SecretID},
			}
		}
		oldStatus := SecretStatusEnabled
		if statusStr, ok := metadata["status"]; ok {
			oldStatus = SecretStatus(statusStr)
		}
		newMetadata := make(map[string]string, len(metadata)+2)
		for k, v := range metadata {
			newMetadata[k] = v
		}
		delete(newMetadata, secretVersionKey)
		newMetadata["status"] = string(req.Status)
		newMetadata["status_updated_at"] = time.Now().Format(time.RFC3339)

		expected := secrets.ReadVersion{Version: read, Data: data, Metadata: metadata, Lifetime: lifetime}
		_, err = storer.StoreVersionIfCurrent(ctx, scopedID, expected, data, newMetadata)
		if err != nil && stderrors.Is(err, secrets.ErrWriteConflict) {
			continue
		}
		if err != nil {
			if sealRefusal(err) {
				return "", err
			}
			if s.metrics != nil {
				s.metrics.operationErrors.With("update_status", "update_failed").Inc()
			}
			return "", &errors.QBError{
				Code: secretFailureCode(err),
				Op:   op,
				Err:  &api.OperationFailedError{Operation: "update secret status", Cause: err},
			}
		}
		return oldStatus, nil
	}
	if s.metrics != nil {
		s.metrics.operationErrors.With("update_status", "conflict").Inc()
	}
	return "", &errors.QBError{
		Code: errors.ErrConflict,
		Op:   op,
		Err:  &api.OperationFailedError{Operation: "update secret status", Cause: secrets.ErrWriteConflict},
	}
}

// =============================================================================
// Validation Methods
// =============================================================================

// validateStoreSecretRequest validates the StoreSecretRequest.
func (s *secretsService) validateStoreSecretRequest(req *StoreSecretRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateStoreSecretRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.Name == "" && req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateStoreSecretRequest",
			Err:  &api.InvalidInputError{Message: "either name or secret_id must be provided"},
		}
	}

	if len(req.Data) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateStoreSecretRequest",
			Err:  &api.RequiredFieldError{Field: "secret data"},
		}
	}

	return nil
}

// validateGetSecretRequest validates the GetSecretRequest.
func (s *secretsService) validateGetSecretRequest(req *GetSecretRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateGetSecretRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateGetSecretRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	return nil
}

// validateDeleteSecretRequest validates the DeleteSecretRequest.
func (s *secretsService) validateDeleteSecretRequest(req *DeleteSecretRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateDeleteSecretRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateDeleteSecretRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	return nil
}

// validateGetSecretVersionRequest validates the GetSecretVersionRequest.
func (s *secretsService) validateGetSecretVersionRequest(req *GetSecretVersionRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateGetSecretVersionRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateGetSecretVersionRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	if req.Version == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateGetSecretVersionRequest",
			Err:  &api.InvalidInputError{Message: "version must be greater than 0"},
		}
	}

	return nil
}

// validateListSecretVersionsRequest validates the ListSecretVersionsRequest.
func (s *secretsService) validateListSecretVersionsRequest(req *ListSecretVersionsRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateListSecretVersionsRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateListSecretVersionsRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	return nil
}

// validateRollbackSecretRequest validates the RollbackSecretRequest.
func (s *secretsService) validateRollbackSecretRequest(req *RollbackSecretRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateRollbackSecretRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateRollbackSecretRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	if req.TargetVersion == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateRollbackSecretRequest",
			Err:  &api.InvalidInputError{Message: "target_version must be greater than 0"},
		}
	}

	return nil
}

// validateRotateSecretRequest validates the RotateSecretRequest.
func (s *secretsService) validateRotateSecretRequest(req *RotateSecretRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateRotateSecretRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateRotateSecretRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	if len(req.NewData) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateRotateSecretRequest",
			Err:  &api.RequiredFieldError{Field: "new_data"},
		}
	}

	return nil
}

// validateSetRotationPolicyRequest validates the SetRotationPolicyRequest.
func (s *secretsService) validateSetRotationPolicyRequest(req *SetRotationPolicyRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateSetRotationPolicyRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateSetRotationPolicyRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	if req.Policy == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateSetRotationPolicyRequest",
			Err:  &api.RequiredFieldError{Field: "policy"},
		}
	}

	if req.Policy.Enabled && req.Policy.Interval <= 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateSetRotationPolicyRequest",
			Err:  &api.InvalidInputError{Message: "interval must be positive when rotation is enabled"},
		}
	}

	// A retention count is a number of versions kept: a negative one has
	// no meaning, and readback would not return it.
	if req.Policy.RetainVersions < 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateSetRotationPolicyRequest",
			Err:  &api.InvalidInputError{Message: "retain_versions must not be negative"},
		}
	}

	// The scheduled rotation makes the new value from the secret's
	// recorded SecretSpec; it runs no
	// custom function. A policy that names one is refused rather than
	// stored and silently not performed.
	if req.Policy.RotationLambda != "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateSetRotationPolicyRequest",
			Err:  &api.InvalidInputError{Message: "rotation_lambda is not supported: scheduled rotation runs no custom rotation function"},
		}
	}

	return nil
}

// validateGetRotationPolicyRequest validates the GetRotationPolicyRequest.
func (s *secretsService) validateGetRotationPolicyRequest(req *GetRotationPolicyRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateGetRotationPolicyRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateGetRotationPolicyRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	return nil
}

// validateUpdateSecretStatusRequest validates the UpdateSecretStatusRequest.
func (s *secretsService) validateUpdateSecretStatusRequest(req *UpdateSecretStatusRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateUpdateSecretStatusRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.SecretID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateUpdateSecretStatusRequest",
			Err:  &api.RequiredFieldError{Field: "secret_id"},
		}
	}

	// Validate status value
	switch req.Status {
	case SecretStatusEnabled, SecretStatusDisabled:
		// Valid status values
	default:
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.validateUpdateSecretStatusRequest",
			Err:  &api.InvalidInputError{Message: "invalid status: must be 'enabled' or 'disabled'"},
		}
	}

	return nil
}

// =============================================================================
// Application Secrets - Bulk Retrieval by Prefix
// =============================================================================

// GetSecretsByPrefix fetches all secrets matching a path prefix with their data.
func (s *secretsService) GetSecretsByPrefix(ctx context.Context, req *GetSecretsByPrefixRequest) (*GetSecretsByPrefixResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("get_by_prefix").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.GetSecretsByPrefix",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.Prefix == "" {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.GetSecretsByPrefix",
			Err:  &api.RequiredFieldError{Field: "prefix"},
		}
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the prefix by tenant
	scopedPrefix := secretsTenantListPrefix(tenantID) + req.Prefix

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"prefix":       req.Prefix,
			"include_data": req.IncludeData,
			"limit":        req.Limit,
			"tenant_id":    tenantID,
		}).Debug("Fetching secrets by prefix")
	}

	// The version is taken before the read, so a write that lands during it
	// is newer than the version this response reports.
	readAt := time.Now()

	// List secrets with tenant-scoped prefix
	paths, err := s.secretsManager.List(ctx, scopedPrefix)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.metrics != nil {
			s.metrics.operationErrors.With("get_by_prefix", "list_failed").Inc()
		}
		return nil, &errors.QBError{
			Code: secretFailureCode(err),
			Op:   "secrets.GetSecretsByPrefix",
			Err:  &api.OperationFailedError{Operation: "list secrets", Cause: err},
		}
	}

	// Fetch data for each secret, stripping tenant prefix from result keys
	secrets := make(map[string]map[string][]byte)
	metadata := make(map[string]map[string]string)
	visibleData := make(map[string]map[string][]byte)
	visibleMetadata := make(map[string]map[string]string)
	visiblePaths := make([]string, 0, len(paths))

	for _, path := range paths {
		// Filter: only include secrets that belong to this tenant
		if !secretsTenantBelongsTo(tenantID, path) || !s.serviceBindingListable(ctx, tenantID, path) {
			continue
		}

		data, meta, err := s.secretsManager.Get(ctx, path)
		if err != nil {
			if sealRefusal(err) {
				return nil, err
			}
			// Skip secrets we can't read
			if s.logger != nil {
				s.logger.WithFields(map[string]interface{}{
					"path":  path,
					"error": err.Error(),
				}).Warn("Failed to read secret during prefix fetch")
			}
			continue
		}

		// Check if secret is enabled
		if statusStr, ok := meta["status"]; ok && statusStr == string(SecretStatusDisabled) {
			continue
		}

		if secretExpired(meta, readAt) {
			continue
		}

		// Strip tenant prefix for the response
		strippedPath := secretsTenantStripID(tenantID, path)

		visibleData[strippedPath] = data
		visibleMetadata[strippedPath] = meta
		visiblePaths = append(visiblePaths, strippedPath)
	}

	// Page what the caller may see, never the paths left out above.
	total := len(visiblePaths)
	page, nextCursor, err := secretsPage("secrets.GetSecretsByPrefix", visiblePaths, req.Limit, req.Cursor)
	if err != nil {
		return nil, err
	}
	for _, path := range page {
		if req.IncludeData {
			secrets[path] = visibleData[path]
		}
		metadata[path] = visibleMetadata[path]
	}

	// Log success
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"prefix":       req.Prefix,
			"secret_count": len(metadata),
		}).Info("Fetched secrets by prefix")
	}

	return &GetSecretsByPrefixResponse{
		Secrets:    secrets,
		Metadata:   metadata,
		Version:    readAt.UnixNano(),
		NextCursor: nextCursor,
		HasMore:    nextCursor != "",
		TotalCount: total,
		Timestamp:  time.Now(),
	}, nil
}

// WatchSecretsByPrefix streams secret changes for a prefix.
func (s *secretsService) WatchSecretsByPrefix(ctx context.Context, req *WatchSecretsRequest) (<-chan *SecretChange, error) {
	// Validate request
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.WatchSecretsByPrefix",
			Err:  &api.NilInputError{Name: "request"},
		}
	}

	if req.Prefix == "" {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.WatchSecretsByPrefix",
			Err:  &api.RequiredFieldError{Field: "prefix"},
		}
	}

	// The store keeps no log of changes, so a past change (a delete above
	// all) cannot be replayed: a start version is refused, not ignored.
	if req.StartVersion != 0 {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.WatchSecretsByPrefix",
			Err:  &api.InvalidInputError{Message: "start_version is not supported: a watch starts from the current state"},
		}
	}

	// Extract tenant context for multi-tenant isolation
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, err
	}

	// Scope the prefix by tenant
	scopedPrefix := secretsTenantListPrefix(tenantID) + req.Prefix

	// Log operation
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"prefix":        req.Prefix,
			"start_version": req.StartVersion,
			"tenant_id":     tenantID,
		}).Debug("Starting watch on secrets prefix")
	}

	// Create the change channel
	changes := make(chan *SecretChange, 100)

	// Get initial list of secrets for comparison using tenant-scoped prefix.
	// It is read before the watch starts, so that a refusal reaches the caller.
	initialPaths, err := s.secretsManager.List(ctx, scopedPrefix)
	if err != nil {
		if sealRefusal(err) {
			return nil, err
		}
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"prefix": req.Prefix,
				"error":  err.Error(),
			}).Error("Failed to get initial secrets for watch")
		}
		close(changes)
		return changes, nil
	}

	// Start a goroutine to watch for changes
	go func() {
		defer close(changes)

		// Track known secrets and their versions
		knownSecrets := make(map[string]string) // path -> version
		// unresolved holds paths whose binding could not be read for the
		// snapshot: they existed before the watch, so when the binding is
		// readable again they join knownSecrets without a create event.
		unresolved := make(map[string]bool)
		for _, path := range initialPaths {
			if !secretsTenantBelongsTo(tenantID, path) {
				continue
			}
			visible, lookupErr := s.serviceBindingVisible(ctx, tenantID, path)
			if sealRefusal(lookupErr) {
				return
			}
			if lookupErr != nil {
				unresolved[path] = true
				continue
			}
			if !visible {
				continue
			}
			_, meta, err := s.secretsManager.Get(ctx, path)
			if sealRefusal(err) {
				return
			}
			if err == nil && !secretExpired(meta, time.Now()) {
				knownSecrets[path] = meta["version"]
			}
		}

		// Poll for changes (in a real implementation, this would use the watch API)
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Check for new/updated/deleted secrets using tenant-scoped prefix
				currentPaths, err := s.secretsManager.List(ctx, scopedPrefix)
				if sealRefusal(err) {
					return
				}
				if err != nil {
					continue
				}

				// Check for new and updated secrets
				currentPathsSet := make(map[string]bool)
				for _, path := range currentPaths {
					if !secretsTenantBelongsTo(tenantID, path) {
						continue
					}
					visible, lookupErr := s.serviceBindingVisible(ctx, tenantID, path)
					if sealRefusal(lookupErr) {
						return
					}
					if lookupErr != nil {
						// The binding could not be read this tick: keep
						// the path at its known version and emit nothing.
						currentPathsSet[path] = true
						continue
					}
					if !visible {
						delete(unresolved, path)
						continue
					}
					currentPathsSet[path] = true

					data, meta, err := s.secretsManager.Get(ctx, path)
					if sealRefusal(err) {
						return
					}
					if err != nil {
						continue
					}
					if secretExpired(meta, time.Now()) {
						// An expired secret is gone for a reader: a
						// watcher that knew it is told it was deleted.
						delete(currentPathsSet, path)
						delete(unresolved, path)
						continue
					}
					if unresolved[path] {
						delete(unresolved, path)
						if _, exists := knownSecrets[path]; !exists {
							knownSecrets[path] = meta["version"]
							continue
						}
					}

					// Strip tenant prefix for change events
					strippedPath := secretsTenantStripID(tenantID, path)

					currentVersion := meta["version"]
					if oldVersion, exists := knownSecrets[path]; !exists {
						// New secret
						select {
						case changes <- &SecretChange{
							Path:       strippedPath,
							ChangeType: SecretChangeCreated,
							Data:       data,
							Metadata:   meta,
							Version:    time.Now().UnixNano(),
							Timestamp:  time.Now(),
						}:
						case <-ctx.Done():
							return
						}
						knownSecrets[path] = currentVersion
					} else if oldVersion != currentVersion {
						// Updated secret
						select {
						case changes <- &SecretChange{
							Path:       strippedPath,
							ChangeType: SecretChangeUpdated,
							Data:       data,
							Metadata:   meta,
							Version:    time.Now().UnixNano(),
							Timestamp:  time.Now(),
						}:
						case <-ctx.Done():
							return
						}
						knownSecrets[path] = currentVersion
					}
				}

				// Check for deleted secrets
				for path := range knownSecrets {
					if !currentPathsSet[path] {
						// Strip tenant prefix for change events
						strippedPath := secretsTenantStripID(tenantID, path)
						select {
						case changes <- &SecretChange{
							Path:       strippedPath,
							ChangeType: SecretChangeDeleted,
							Version:    time.Now().UnixNano(),
							Timestamp:  time.Now(),
						}:
						case <-ctx.Done():
							return
						}
						delete(knownSecrets, path)
					}
				}
			}
		}
	}()

	return changes, nil
}

// EnsureSecret implements the Vault-style generate-on-first-access
// primitive at the service layer. See SecretsService.EnsureSecret in
// pkg/service/secrets_service.go for the full contract.
//
// Implementation delegates to the underlying SecretsManager via the
// secretsEnsurer narrow interface. The concrete backing is
// *secrets.Manager which implements the distributed-lock-serialized
// generate-or-read logic. Callers whose backend does not implement
// secretsEnsurer receive ErrEnsureSecretUnsupported.
func (s *secretsService) EnsureSecret(ctx context.Context, req *EnsureSecretRequest) (*EnsureSecretResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.operationDuration.With("ensure").Observe(time.Since(start).Seconds())
		}
	}()

	if req == nil || req.SecretID == "" {
		if s.metrics != nil {
			s.metrics.operationErrors.With("ensure", "invalid_input").Inc()
		}
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.EnsureSecret",
			Err:  stderrors.New("secret_id (path) is required"),
		}
	}

	spec := &secrets.SecretSpec{Length: req.Length, Encoding: req.Encoding}
	if err := spec.Validate(); err != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("ensure", "invalid_input").Inc()
		}
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "secrets.EnsureSecret",
			Err:  err,
		}
	}

	// Type-assert the backend to the optional ensurer interface.
	// Unsupported backends fail fast with a clear error — no silent
	// fallback to a non-persistent generator.
	ensurer, ok := s.secretsManager.(secretsEnsurer)
	if !ok {
		if s.metrics != nil {
			s.metrics.operationErrors.With("ensure", "unsupported_backend").Inc()
		}
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "secrets.EnsureSecret",
			Err:  ErrEnsureSecretUnsupported,
		}
	}

	// Resolve the tenant namespace — the same resolver StoreSecret and
	// GetSecret use, so a generated secret lands where the tenant's other
	// verbs look for it. req.TenantID used to be applied unchecked here,
	// which let any caller steer a generate-and-store into another
	// tenant's namespace (go-quicbaas#534).
	tenantID, err := secretsScopedTenant(ctx, req.TenantID, "EnsureSecret")
	if err != nil {
		return nil, err
	}
	scopedPath := secretsTenantScopedID(tenantID, req.SecretID)
	if err := s.enforceServiceBinding(ctx, tenantID, req.SecretID, "EnsureSecret", true); err != nil {
		return nil, err
	}

	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"path":      scopedPath,
			"tenant_id": tenantID,
			"length":    spec.Length,
			"encoding":  spec.Encoding,
		}).Debug("EnsureSecret")
	}

	// Delegate to the Manager. The generated flag returned here is
	// authoritative: it is computed inside the Manager's locked
	// critical section, so exactly one caller in a concurrent race
	// on the same path sees generated=true and the rest see false.
	// No pre-check outside the lock — that introduces a race where
	// multiple callers report Generated=true based on stale reads.
	data, version, generated, ensureErr := ensurer.EnsureSecretVersion(ctx, scopedPath, spec)
	if ensureErr != nil {
		if s.metrics != nil {
			s.metrics.operationErrors.With("ensure", "backend_error").Inc()
		}
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"path":  scopedPath,
				"error": ensureErr.Error(),
			}).Error("EnsureSecret backend error")
		}
		if secretCallerRefused(ensureErr) {
			return nil, &errors.QBError{Code: errors.ErrUnauthorized, Op: "secrets.EnsureSecret", Err: ensureErr}
		}
		return nil, ensureErr
	}

	reported, convErr := conv.SafeIntToUint64(version)
	if convErr != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "secrets.EnsureSecret",
			Err:  fmt.Errorf("ensured secret %s reports version %d: %w", req.SecretID, version, convErr),
		}
	}

	if generated && s.metrics != nil {
		s.metrics.secretsStoredTotal.Inc()
	}
	if !generated && s.metrics != nil {
		s.metrics.secretsRetrievedTotal.Inc()
	}

	return &EnsureSecretResponse{
		SecretID:  req.SecretID,
		Data:      data,
		Generated: generated,
		Version:   reported,
		Timestamp: time.Now(),
	}, nil
}

// secretLookupCode classifies a secrets-manager read failure.
//
// ONLY A STORE THAT ANSWERED "ABSENT" IS NOT-FOUND. Every read here once
// reported any failure as ErrNotFound, so a sealed barrier or a failing
// backend told the caller that a secret it had named correctly did not exist
// — and a reference check on save then refused a correct reference. A
// failure that is not an absence keeps its own code, or is unavailable when
// it carries none. A version that retention pruned or that was destroyed
// (ErrVersionDestroyed) is absent too, so it is not-found.
func secretLookupCode(err error) errors.ErrorCode {
	switch {
	case secretCallerRefused(err):
		return errors.ErrUnauthorized
	case errors.IsNotFound(err),
		stderrors.Is(err, secrets.ErrSecretNotFound),
		stderrors.Is(err, secrets.ErrSecretDeleted),
		stderrors.Is(err, secrets.ErrVersionNotFound),
		stderrors.Is(err, secrets.ErrVersionDestroyed):
		return errors.ErrNotFound
	case errors.Code(err) != errors.ErrUnknown:
		return errors.Code(err)
	default:
		return errors.ErrUnavailable
	}
}

// secretFailureCode classifies a secrets-manager failure that is internal
// unless the store refused the call for want of a caller.
func secretFailureCode(err error) errors.ErrorCode {
	if secretCallerRefused(err) {
		return errors.ErrUnauthorized
	}
	return errors.ErrInternal
}

// secretCallerRefused reports whether the store refused the call because it
// carries no authenticated caller. The manager reports every failure of its
// store under a code of its own, so the codes below the outermost are read too.
func secretCallerRefused(err error) bool {
	var coded *errors.QBError
	for stderrors.As(err, &coded) {
		if coded.Code == errors.ErrUnauthorized {
			return true
		}
		err = coded.Err
	}
	return false
}

// sealRefusal reports a secrets Manager refusal for want of a configured seal; it is returned to the caller unchanged.
func sealRefusal(err error) bool {
	return stderrors.Is(err, secrets.ErrAtRestEncryptionRequired)
}
