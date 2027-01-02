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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/fnv"
	"io"
	"sync"
	"sync/atomic"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/metrics"
	"github.com/jeremyhahn/go-quicbaas/pkg/objectstore"
)

var (
	// objectStorageMetricsOnce ensures metrics are only registered once.
	objectStorageMetricsOnce sync.Once

	// sharedObjectStorageMetrics holds the singleton metrics instance.
	sharedObjectStorageMetrics *objectStorageMetrics
)

// objectStorageService implements ObjectStorageService.
type objectStorageService struct {
	catalogMgr     catalog.CatalogManager
	backendMgr     catalog.BackendManager
	configResolver config.ObjectStoreConfigResolver
	workerMgr      *catalog.WorkerManager
	logger         interfaces.Logger
	metrics        *objectStorageMetrics
	// overwriteAuthz decides whether a caller may replace an existing
	// object (WithObjectOverwriteAuthorizer).
	overwriteAuthz qrdbsdk.Authorizer
	closed         atomic.Bool
	mu             sync.RWMutex
	objectIDGen    atomic.Uint64
	// keyLocks guard each key (striped by key hash). Writers of a key hold
	// it exclusively from reading the entry they replace through removing
	// its backend copies; readers hold it shared from their catalog read
	// through their backend read, so an overwrite never removes an object
	// a reader has resolved, and another writer of the key waits for it.
	keyLocks [64]sync.RWMutex
}

// objectStorageMetrics holds Prometheus metrics for object storage operations.
type objectStorageMetrics struct {
	objectsPut        prometheus.Counter
	objectsGet        prometheus.Counter
	objectsDeleted    prometheus.Counter
	bytesWritten      prometheus.Counter
	bytesRead         prometheus.Counter
	operationDuration *prometheus.HistogramVec
	operationErrors   *prometheus.CounterVec
}

// NewObjectStorageService creates a new object storage service.
func NewObjectStorageService(
	catalogMgr catalog.CatalogManager,
	backendMgr catalog.BackendManager,
	configResolver config.ObjectStoreConfigResolver,
	workerMgr *catalog.WorkerManager,
	logger interfaces.Logger,
	opts ...ObjectStorageOption,
) (ObjectStorageService, error) {
	if catalogMgr == nil {
		return nil, api.NewNilFieldError("service.NewObjectStorageService", "catalog manager")
	}

	if backendMgr == nil {
		return nil, api.NewNilFieldError("service.NewObjectStorageService", "backend manager")
	}

	if configResolver == nil {
		return nil, api.NewNilFieldError("service.NewObjectStorageService", "config resolver")
	}

	if logger == nil {
		return nil, api.NewNilFieldError("service.NewObjectStorageService", "logger")
	}

	svc := &objectStorageService{
		catalogMgr:     catalogMgr,
		backendMgr:     backendMgr,
		configResolver: configResolver,
		workerMgr:      workerMgr,
		logger:         logger.WithField("component", "objectstorage_service"),
	}

	for _, opt := range opts {
		opt(svc)
	}

	// Initialize metrics (only once across all instances)
	svc.initMetrics()

	// Set initial object ID to current timestamp for uniqueness
	svc.objectIDGen.Store(uint64(time.Now().UnixNano())) // #nosec G115 -- UnixNano returns positive timestamp

	svc.logger.Info("object storage service initialized")

	return svc, nil
}

// initMetrics initializes Prometheus metrics for the object storage service.
// Uses sync.Once to ensure metrics are only registered once.
func (s *objectStorageService) initMetrics() {
	objectStorageMetricsOnce.Do(func() {
		sharedObjectStorageMetrics = &objectStorageMetrics{
			objectsPut: promauto.With(metrics.Registry).NewCounter(prometheus.CounterOpts{
				Namespace: "quicbaas",
				Subsystem: "objectstorage",
				Name:      "objects_put_total",
				Help:      "Total number of objects stored",
			}),

			objectsGet: promauto.With(metrics.Registry).NewCounter(prometheus.CounterOpts{
				Namespace: "quicbaas",
				Subsystem: "objectstorage",
				Name:      "objects_get_total",
				Help:      "Total number of objects retrieved",
			}),

			objectsDeleted: promauto.With(metrics.Registry).NewCounter(prometheus.CounterOpts{
				Namespace: "quicbaas",
				Subsystem: "objectstorage",
				Name:      "objects_deleted_total",
				Help:      "Total number of objects deleted",
			}),

			bytesWritten: promauto.With(metrics.Registry).NewCounter(prometheus.CounterOpts{
				Namespace: "quicbaas",
				Subsystem: "objectstorage",
				Name:      "bytes_written_total",
				Help:      "Total bytes written",
			}),

			bytesRead: promauto.With(metrics.Registry).NewCounter(prometheus.CounterOpts{
				Namespace: "quicbaas",
				Subsystem: "objectstorage",
				Name:      "bytes_read_total",
				Help:      "Total bytes read",
			}),

			operationDuration: promauto.With(metrics.Registry).NewHistogramVec(prometheus.HistogramOpts{
				Namespace: "quicbaas",
				Subsystem: "objectstorage",
				Name:      "operation_duration_seconds",
				Help:      "Duration of object storage operations in seconds",
				Buckets:   []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
			}, []string{"operation"}),

			operationErrors: promauto.With(metrics.Registry).NewCounterVec(prometheus.CounterOpts{
				Namespace: "quicbaas",
				Subsystem: "objectstorage",
				Name:      "operation_errors_total",
				Help:      "Total errors by operation type",
			}, []string{"operation", "error_type"}),
		}
	})

	// Assign the shared metrics to this instance
	s.metrics = sharedObjectStorageMetrics
}

// generateObjectRef generates a unique object reference for storage.
func (s *objectStorageService) generateObjectRef(key string) string {
	// Combine key with timestamp and object ID for uniqueness
	objectID := s.objectIDGen.Add(1)
	combined := fmt.Sprintf("%s:%d:%d", key, time.Now().UnixNano(), objectID)
	hash := sha256.Sum256([]byte(combined))
	return hex.EncodeToString(hash[:])
}

// checkClosed returns an error if the service is closed.
func (s *objectStorageService) checkClosed() error {
	if s.closed.Load() {
		return api.NewServiceClosedError("objectstorage.checkClosed", "object storage service")
	}
	return nil
}

// keyLock returns the stripe lock of key: writers take it exclusively,
// readers of the key's backend object take it shared.
func (s *objectStorageService) keyLock(key string) *sync.RWMutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &s.keyLocks[h.Sum32()%uint32(len(s.keyLocks))]
}

// deleteSuperseded removes the backend copies of previous, the entry a
// put of key has just replaced, except keep (the new object). A failure
// is logged: the new object is already stored and catalogued.
func (s *objectStorageService) deleteSuperseded(ctx context.Context, key string, previous *catalog.CatalogEntry, keep string) {
	for _, loc := range previous.GetAllLocations() {
		if loc.ObjectRef == "" || loc.ObjectRef == keep {
			continue
		}
		backend, err := s.backendMgr.GetBackend(loc.Store)
		if err != nil {
			s.logger.WithFields(map[string]interface{}{"key": key, "store": loc.Store, "error": err.Error()}).Warn("failed to get backend for superseded object")
			continue
		}
		if err := backend.DeleteWithContext(ctx, loc.ObjectRef); err != nil {
			s.logger.WithFields(map[string]interface{}{"key": key, "store": loc.Store, "error": err.Error()}).Warn("failed to delete superseded object from backend")
		}
	}
}

// =============================================================================
// Object CRUD Operations
// =============================================================================

// PutObject stores an object with specified metadata and policies.
// tenantMayAccess reports whether a request resolved to reqTenant may see
// or change an entry owned by entryTenant. An empty request tenant (the
// system scope) and an unowned entry are visible to everyone, except that
// registry-scoped entries are visible to the registry scope alone.
func tenantMayAccess(reqTenant, entryTenant string) bool {
	if entryTenant == objectscope.RegistryScope || reqTenant == objectscope.RegistryScope {
		// Registry objects are visible only to the registry's own client,
		// not even to the system scope; the registry sees nothing else, not
		// even unowned entries, which an ordinary writer could have planted.
		return reqTenant == entryTenant
	}
	// Otherwise a tenant reaches only its own entries (main's tenant-scoped
	// object storage): never another tenant's, nor an unowned one.
	return reqTenant == "" || entryTenant == reqTenant
}

// refuseRegistryKeys refuses a registry object key addressed by any caller
// but the registry scope, so an ordinary writer can neither read registry
// data nor claim a key the registry will create later.
func refuseRegistryKeys(tenantID, op string, keys ...string) error {
	if tenantID == objectscope.RegistryScope {
		return nil
	}
	for _, key := range keys {
		if objectscope.IsRegistryKey(key) {
			return api.NewCrossTenantAccessError(op)
		}
	}
	return nil
}

// refuseStateWrites refuses a write to the state keyspace from any request
// but the state backend's, so the tenant's object API cannot overwrite,
// delete, replicate, migrate or retire a state, under its lock or not. Reads stay open: a
// tenant reads its states back through the object API.
func refuseStateWrites(ctx context.Context, op string, keys ...string) error {
	if objectscope.IsStateScope(ctx) {
		return nil
	}
	for _, key := range keys {
		if objectscope.IsStateKey(key) {
			return &dberrors.QBError{Code: dberrors.ErrForbidden, Op: op, Err: errStateKeyReserved}
		}
	}
	return nil
}

// errStateKeyReserved is the cause of a refused write to the state keyspace.
var errStateKeyReserved = fmt.Errorf("keys under %q are written only by the state backend", objectscope.StateKeyspace)

func (s *objectStorageService) PutObject(ctx context.Context, req *PutObjectRequest) (*PutObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("put_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object", "invalid_input").Inc()
		}
		return nil, err
	}
	return s.putObject(ctx, req, nil, int64(len(req.Value)), nil)
}

// PutObjectStream stores the object req describes with its bytes read
// from req.Body as they arrive, so a caller never holds the whole object:
// the bytes go to the storage backend as they are read and the SHA-256
// checksum is taken on the way. The object is catalogued, and so visible,
// only once all req.Size bytes are written and match req.Checksum when it
// is set; a short or long body, or a checksum mismatch, leaves nothing.
func (s *objectStorageService) PutObjectStream(ctx context.Context, req *PutObjectStreamRequest) (*PutObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("put_object_stream").Observe(time.Since(start).Seconds())
		}
	}()
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object_stream", "invalid_input").Inc()
		}
		return nil, err
	}
	put := req.PutObjectRequest
	put.Value = nil
	return s.putObject(ctx, &put, req.Body, req.Size, req.Verify)
}

// putObject is PutObject and PutObjectStream after validation. body is
// nil for PutObject, whose bytes are req.Value; otherwise the object is
// size bytes read from body, refused when verify (if set) fails.
func (s *objectStorageService) putObject(ctx context.Context, req *PutObjectRequest, body io.Reader, size int64, verify func() error) (*PutObjectResponse, error) {
	tenantID, err := objectStorageTenant(ctx, "objectStorage.PutObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.PutObject", req.Key); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.PutObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	overwrite, err := s.mayOverwrite(ctx, "objectstorage.PutObject", req.TenantID)
	if err != nil {
		return nil, err
	}

	// The catalog key and the object ref live in the caller's tenant
	// namespace; the response carries the caller's unscoped key.
	catalogKey := osTenantScopedKey(req.TenantID, req.Key)

	// A streamed body is written and verified before the key's lock is
	// taken: its reader may itself read objects from this service (the
	// registry streams a blob from its staged chunks), and the write goes
	// to an object ref no other put names, so only cataloguing it needs
	// the lock.
	var streamed *streamedWrite
	if body != nil {
		w, err := s.writeStream(ctx, req, catalogKey, body, size, verify)
		if err != nil {
			return nil, err
		}
		streamed = w
	}
	// discardStreamed removes a streamed write the put then refuses.
	discardStreamed := func() {
		if streamed != nil {
			s.discardBackendObject(ctx, streamed.target.backend, streamed.objectRef, "failed to clean up refused streamed object")
		}
	}

	keyLock := s.keyLock(req.Key)
	keyLock.Lock()
	defer keyLock.Unlock()

	s.mu.RLock()
	defer s.mu.RUnlock()

	s.logger.WithFields(map[string]interface{}{
		"key":     req.Key,
		"size":    size,
		"tenant":  req.TenantID,
		"backend": req.TargetBackend,
	}).Debug("putting object")

	var target *putTarget
	var checksum [sha256.Size]byte
	if streamed != nil {
		target, checksum = streamed.target, streamed.checksum
	} else {
		t, err := s.resolvePutTarget(ctx, req, size)
		if err != nil {
			return nil, err
		}
		target = t
		checksum = sha256.Sum256(req.Value)
		if req.Checksum != nil {
			// Verify client-provided checksum matches
			if !bytes.Equal(checksum[:], req.Checksum) {
				if s.metrics != nil && s.metrics.operationErrors != nil {
					s.metrics.operationErrors.WithLabelValues("put_object", "checksum_mismatch").Inc()
				}
				return nil, api.NewChecksumMismatchError("objectstorage.PutObject")
			}
		}
	}
	cfg, backendName, backend := target.cfg, target.backendName, target.backend

	// The entry this put replaces, if any; its backend copies are removed
	// once the new entry is catalogued. Only a confirmed absence counts as
	// "no previous entry"; any other lookup failure aborts the put before
	// anything is written, and an entry owned by another tenant is refused.
	previous, prevErr := s.catalogMgr.Get(ctx, catalogKey)
	if prevErr != nil {
		if !catalog.IsNotFound(prevErr) {
			discardStreamed()
			if s.metrics != nil && s.metrics.operationErrors != nil {
				s.metrics.operationErrors.WithLabelValues("put_object", "storage_error").Inc()
			}
			return nil, api.NewStorageOperationError("objectstorage.PutObject", "read catalog entry", prevErr)
		}
		previous = nil
	}
	if previous != nil && !tenantMayAccess(req.TenantID, previous.TenantID) {
		discardStreamed()
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.PutObject")
	}
	if previous != nil && !overwrite {
		discardStreamed()
		return nil, s.refuseOverwrite("objectstorage.PutObject", req.Key)
	}

	var objectRef string
	if streamed != nil {
		objectRef = streamed.objectRef
	} else {
		objectRef = s.generateObjectRef(catalogKey)
		if err := backend.PutWithContext(ctx, objectRef, bytes.NewReader(req.Value)); err != nil {
			if s.metrics != nil && s.metrics.operationErrors != nil {
				s.metrics.operationErrors.WithLabelValues("put_object", "storage_error").Inc()
			}
			return nil, api.NewStorageOperationError("objectstorage.PutObject", "write to backend", err)
		}
	}

	// Generate object ID
	objectID := s.objectIDGen.Add(1)
	now := time.Now().UnixNano()

	// Create catalog entry
	entry := catalog.NewCatalogEntry(catalogKey, size, checksum[:])
	entry.ObjectID = objectID
	entry.ContentType = req.ContentType
	entry.TenantID = req.TenantID
	entry.ShardID = req.ShardID
	entry.Tags = req.Tags
	entry.PrimaryStore = catalog.StoreLocation{
		Store:      backendName,
		ObjectRef:  objectRef,
		StoredSize: size,
		Status:     catalog.LocationStatusActive,
		SyncedAt:   now,
	}

	// Apply policy overrides
	if req.ReplicationPolicy != nil {
		entry.ReplicationPolicy = req.ReplicationPolicy
	} else if cfg.Replication != nil && cfg.Replication.Enabled {
		entry.ReplicationPolicy = &catalog.ReplicationPolicy{
			Enabled:      cfg.Replication.Enabled,
			MinReplicas:  cfg.Replication.MinReplicas,
			TargetStores: cfg.Replication.TargetStores,
			Mode:         catalog.ReplicationMode(cfg.Replication.Mode),
			Priority:     cfg.Replication.Priority,
		}
	}

	if req.ArchivePolicy != nil {
		entry.ArchivePolicy = req.ArchivePolicy
	}

	if req.RetentionPolicy != nil {
		entry.RetentionPolicy = req.RetentionPolicy
	}

	// A caller's commit check (objectscope.WithCommitCheck) runs last,
	// after the blob is written: a failed check stores nothing.
	if err := objectscope.CommitCheck(ctx); err != nil {
		s.discardBackendObject(ctx, backend, objectRef, "failed to clean up object refused at commit")
		return nil, err
	}

	// Store catalog entry. The object exists once its entry commits, so a
	// caller that may not overwrite commits it only while the key is absent:
	// a writer on another node that was first keeps its object.
	commitCtx := ctx
	if !overwrite {
		commitCtx = catalog.WithCreateOnly(ctx)
	}
	if err := s.catalogMgr.Put(commitCtx, entry); err != nil {
		// The blob is discarded only when the catalog surely did not commit
		// the entry that references it: a transaction whose answer was lost
		// may have committed, and its blob is then the object's content.
		if catalogPutRejected(err) {
			s.discardBackendObject(ctx, backend, objectRef, "failed to clean up backend object after catalog error")
		} else {
			s.logger.WithError(err).WithField("object_ref", objectRef).Warn("catalog put outcome unknown: backend object kept")
		}
		if catalog.IsEntryExists(err) {
			return nil, s.refuseOverwrite("objectstorage.PutObject", req.Key)
		}
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object", "catalog_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.PutObject", "store catalog entry", err)
	}
	if previous != nil {
		s.deleteSuperseded(ctx, req.Key, previous, objectRef)
	}

	// Enqueue async replication if configured
	if entry.ReplicationPolicy != nil && entry.ReplicationPolicy.Enabled {
		if entry.ReplicationPolicy.Mode == "async" && len(entry.ReplicationPolicy.TargetStores) > 0 {
			if enqErr := s.catalogMgr.EnqueueReplication(ctx, osTenantScopedKey(req.TenantID, req.Key), entry.ReplicationPolicy.TargetStores, entry.ReplicationPolicy.Priority); enqErr != nil {
				s.logger.WithError(enqErr).WithField("key", req.Key).Warn("failed to enqueue async replication")
			}
		}
	}

	// Update metrics
	if s.metrics != nil {
		if s.metrics.objectsPut != nil {
			s.metrics.objectsPut.Inc()
		}
		if s.metrics.bytesWritten != nil {
			s.metrics.bytesWritten.Add(float64(size))
		}
	}

	s.logger.WithFields(map[string]interface{}{
		"key":       req.Key,
		"object_id": objectID,
		"size":      size,
		"backend":   backendName,
	}).Info("object stored successfully")

	return &PutObjectResponse{
		Key:       req.Key,
		ObjectID:  objectID,
		Checksum:  checksum[:],
		Size:      size,
		Backend:   backendName,
		Version:   entry.Version,
		CreatedAt: now,
	}, nil
}

// putTarget is where a put stores its object: the configuration resolved
// for the caller and the backend it selects.
type putTarget struct {
	cfg         *config.ResolvedObjectStoreConfig
	backendName string
	backend     objectstore.Store
}

// resolvePutTarget resolves the configuration of req's tenant and shard,
// checks the tenant's quota for size more bytes and selects the backend.
func (s *objectStorageService) resolvePutTarget(ctx context.Context, req *PutObjectRequest, size int64) (*putTarget, error) {
	// The registry scope is not a tenant: it resolves configuration and
	// quotas like the system scope.
	cfgTenant := req.TenantID
	if cfgTenant == objectscope.RegistryScope {
		cfgTenant = ""
	}
	cfg, err := s.configResolver.ResolveConfig(cfgTenant, req.ShardID)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object", "config_error").Inc()
		}
		return nil, api.NewOperationFailedError("resolve config", err)
	}

	// Check quotas if tenant is specified
	if cfgTenant != "" {
		usage, _ := s.catalogMgr.GetTenantUsage(ctx, req.TenantID)
		if usage == nil {
			usage = &catalog.TenantUsage{TenantID: req.TenantID}
		}
		tenantUsage := &config.TenantUsage{
			ObjectCount: usage.ObjectCount,
			TotalBytes:  usage.TotalSize,
		}
		if err := s.configResolver.CheckQuotas(req.TenantID, size, tenantUsage); err != nil {
			if s.metrics != nil && s.metrics.operationErrors != nil {
				s.metrics.operationErrors.WithLabelValues("put_object", "quota_exceeded").Inc()
			}
			return nil, &dberrors.QBError{
				Code: dberrors.ErrResourceExhausted,
				Op:   "objectstorage.PutObject",
				Err:  err,
			}
		}
	}

	// Select backend
	backendName := req.TargetBackend
	if backendName == "" {
		backendName = cfg.PrimaryBackend
	}
	backend, err := s.backendMgr.GetBackend(backendName)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object", "backend_not_found").Inc()
		}
		return nil, api.NewBackendUnavailableError("objectstorage.PutObject", err)
	}
	return &putTarget{cfg: cfg, backendName: backendName, backend: backend}, nil
}

// streamedWrite is a streamed body written to its backend and verified,
// not yet catalogued.
type streamedWrite struct {
	target    *putTarget
	objectRef string
	checksum  [sha256.Size]byte
}

// writeStream writes size bytes of body to a new object ref of the
// backend req selects, hashing them as they pass. A body that is not size
// bytes long, whose SHA-256 is not req.Checksum when that is set, or that
// verify (when set) refuses once the body is read, is deleted and
// refused. No lock of this service is held while body is read.
func (s *objectStorageService) writeStream(ctx context.Context, req *PutObjectRequest, catalogKey string, body io.Reader, size int64, verify func() error) (*streamedWrite, error) {
	s.mu.RLock()
	target, err := s.resolvePutTarget(ctx, req, size)
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	objectRef := s.generateObjectRef(catalogKey)
	// One byte past size is read, so a body longer than declared is
	// caught rather than silently cut.
	digest := &streamDigest{hash: sha256.New()}
	if err := target.backend.PutWithContext(ctx, objectRef, io.TeeReader(io.LimitReader(body, size+1), digest)); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object", "storage_error").Inc()
		}
		// A backend that failed part-way may hold a partial object.
		s.discardBackendObject(ctx, target.backend, objectRef, "failed to clean up partial streamed object")
		return nil, api.NewStorageOperationError("objectstorage.PutObject", "write to backend", err)
	}
	w := &streamedWrite{target: target, objectRef: objectRef}
	copy(w.checksum[:], digest.hash.Sum(nil))
	var refuse error
	switch {
	case digest.n != size:
		refuse = &dberrors.QBError{
			Code: dberrors.ErrInvalidInput,
			Op:   "objectstorage.PutObjectStream",
			Err:  &StreamSizeMismatchError{Declared: size, Read: digest.n},
		}
	case req.Checksum != nil && !bytes.Equal(w.checksum[:], req.Checksum):
		refuse = api.NewChecksumMismatchError("objectstorage.PutObject")
	case verify != nil:
		refuse = verify()
	}
	if refuse != nil {
		s.discardBackendObject(ctx, target.backend, objectRef, "failed to clean up refused streamed object")
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("put_object", "checksum_mismatch").Inc()
		}
		return nil, refuse
	}
	return w, nil
}

// discardTimeout bounds a blob discard that runs past the request's context.
const discardTimeout = 10 * time.Second

// catalogPutRejected reports whether a catalog Put that returned putErr
// surely committed nothing. Only a failed commit expectation and the refusal
// of a create-only put (catalog.WithCreateOnly) are. Any other error leaves the outcome open: a transaction whose
// answer was lost can still commit after the error, even after a read
// that sees no entry. The caller then keeps the blob, which at worst stays
// unreferenced.
func catalogPutRejected(putErr error) bool {
	return errors.Is(putErr, catalog.ErrCommitExpectationFailed) || catalog.IsEntryExists(putErr)
}

// discardBackendObject deletes objectRef from backend, logging a failure
// with msg. The delete runs on a context that outlives ctx, so a request
// refused because its context is done still removes its blob.
func (s *objectStorageService) discardBackendObject(ctx context.Context, backend objectstore.Store, objectRef, msg string) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discardTimeout)
	defer cancel()
	if err := backend.DeleteWithContext(dctx, objectRef); err != nil {
		s.logger.WithError(err).WithField("object_ref", objectRef).Warn(msg)
	}
}

// replicaCopyError reports why the copy of an object on one backend cannot
// be used.
type replicaCopyError struct {
	store  string
	reason string
}

// Error implements the error interface.
func (e *replicaCopyError) Error() string {
	return "backend " + e.store + ": " + e.reason
}

// noActiveCopy is the reason of a replicaCopyError when the catalog names no
// usable copy on the store.
const noActiveCopy = "the catalog has no active copy"

// replicationFailure returns nil when resp reports a successful copy to
// target, and otherwise an error for op with the target's reason:
// ReplicateObject itself reports a failed target only in its results.
func replicationFailure(op string, resp *ReplicateObjectResponse, target string) error {
	reason := "no result"
	if result := resp.Results[target]; result != nil {
		if result.Success {
			return nil
		}
		reason = result.Error
	}
	return api.NewStorageOperationError(op, "copy object", &replicaCopyError{store: target, reason: reason})
}

// archiveCopy returns a clone of the active copy of e on store, taken from
// the replicas or else from the archive store, or nil when there is none.
func archiveCopy(e *catalog.CatalogEntry, store string) *catalog.StoreLocation {
	for i := range e.Replicas {
		if e.Replicas[i].Store == store && e.Replicas[i].IsActive() {
			return e.Replicas[i].Clone()
		}
	}
	if e.ArchiveStore != nil && e.ArchiveStore.Store == store && e.ArchiveStore.IsActive() {
		return e.ArchiveStore.Clone()
	}
	return nil
}

// The service streams puts for callers that ask.
var _ PutObjectStreamer = (*objectStorageService)(nil)

// streamDigest hashes and counts the bytes a streamed put writes.
type streamDigest struct {
	hash hash.Hash
	n    int64
}

func (d *streamDigest) Write(p []byte) (int, error) {
	d.n += int64(len(p))
	return d.hash.Write(p)
}

// GetObject retrieves an object by key.
func (s *objectStorageService) GetObject(ctx context.Context, req *GetObjectRequest) (*GetObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("get_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.GetObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.GetObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Hold the key shared from the catalog read through the backend
	// read: an overwrite waits rather than removing the object read here.
	keyLock := s.keyLock(req.Key)
	keyLock.RLock()
	defer keyLock.RUnlock()

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Get catalog entry
	// Only a confirmed catalog miss is a missing object; any other lookup
	// failure is the catalog's, and a caller must not read it as absence.
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if !catalog.IsNotFound(err) {
			if s.metrics != nil && s.metrics.operationErrors != nil {
				s.metrics.operationErrors.WithLabelValues("get_object", "storage_error").Inc()
			}
			return nil, api.NewStorageOperationError("objectstorage.GetObject", "read catalog entry", err)
		}
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.GetObject", "object", err)
	}

	// Validate tenant access if specified
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.GetObject")
	}

	// Check if object is active
	if entry.Status != catalog.StatusActive && entry.Status != catalog.StatusArchived {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object", "not_available").Inc()
		}
		return nil, api.NewObjectNotAvailableError("objectstorage.GetObject", string(entry.Status))
	}

	// Get primary backend. The object is read by the reference of the
	// location actually selected: a replica holds its copy under its own
	// ObjectRef, not the primary's.
	// The response reports servedStore, the store the bytes come from.
	objectRef := entry.PrimaryStore.ObjectRef
	servedStore := entry.PrimaryStore.Store
	backend, err := s.backendMgr.GetBackend(entry.PrimaryStore.Store)
	if err != nil {
		// Try replicas if primary is unavailable
		for _, replica := range entry.Replicas {
			if replica.Status == catalog.LocationStatusActive {
				backend, err = s.backendMgr.GetBackend(replica.Store)
				if err == nil {
					objectRef = replica.ObjectRef
					servedStore = replica.Store
					break
				}
			}
		}
		if err != nil {
			if s.metrics != nil && s.metrics.operationErrors != nil {
				s.metrics.operationErrors.WithLabelValues("get_object", "backend_unavailable").Inc()
			}
			return nil, api.NewNoAvailableBackendError("objectstorage.GetObject", err)
		}
	}

	// Read from backend
	reader, err := backend.GetWithContext(ctx, objectRef)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object", "storage_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.GetObject", "read from backend", err)
	}
	defer reader.Close()

	// Read data
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(reader); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object", "read_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.GetObject", "read object data", err)
	}

	// Update access time (async). The update takes the key's write lock, so
	// it waits until this read releases its read lock and cannot interleave
	// with a PutObject or DeleteObject that replaces or removes the entry:
	// a stale read-modify-write could otherwise restore a superseded entry
	// whose backend object was already deleted.
	go func() {
		kl := s.keyLock(req.Key)
		kl.Lock()
		defer kl.Unlock()
		if accessErr := s.catalogMgr.UpdateAccessTime(context.WithoutCancel(ctx), osTenantScopedKey(req.TenantID, req.Key)); accessErr != nil {
			s.logger.WithError(accessErr).WithField("key", req.Key).Warn("failed to update access time")
		}
	}()

	// Update metrics
	if s.metrics != nil {
		if s.metrics.objectsGet != nil {
			s.metrics.objectsGet.Inc()
		}
		if s.metrics.bytesRead != nil {
			s.metrics.bytesRead.Add(float64(buf.Len()))
		}
	}

	resp := &GetObjectResponse{
		Key:         osTenantStripKey(req.TenantID, entry.Key),
		Value:       buf.Bytes(),
		ContentType: entry.ContentType,
		Size:        entry.Size,
		Checksum:    entry.Checksum,
		Version:     entry.Version,
		TenantID:    entry.TenantID,
		CreatedAt:   entry.CreatedAt,
		ModifiedAt:  entry.ModifiedAt,
		Backend:     servedStore,
	}

	if req.IncludeMetadata {
		resp.Tags = entry.Tags
	}

	return resp, nil
}

// DeleteObject removes an object from storage.
func (s *objectStorageService) DeleteObject(ctx context.Context, req *DeleteObjectRequest) (*DeleteObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("delete_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("delete_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.DeleteObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.DeleteObject", req.Key); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.DeleteObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Get catalog entry
	// Only a confirmed catalog miss is a missing object: a caller that
	// treats NotFound as already deleted must not see a failed lookup so.
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if !catalog.IsNotFound(err) {
			if s.metrics != nil && s.metrics.operationErrors != nil {
				s.metrics.operationErrors.WithLabelValues("delete_object", "storage_error").Inc()
			}
			return nil, api.NewStorageOperationError("objectstorage.DeleteObject", "read catalog entry", err)
		}
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("delete_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.DeleteObject", "object", err)
	}

	// Validate tenant access if specified
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("delete_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.DeleteObject")
	}

	// A caller's commit check (objectscope.WithCommitCheck) runs just
	// before the catalog entry is removed: a failed check removes nothing.
	if err := objectscope.CommitCheck(ctx); err != nil {
		return nil, err
	}

	// Delete the catalog entry first: a deadline or failure after it leaves
	// at most an unreferenced blob, never an entry pointing at a deleted one.
	entry, err = s.removeCatalogEntry(ctx, osTenantScopedKey(req.TenantID, req.Key), entry)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("delete_object", "catalog_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.DeleteObject", "delete catalog entry", err)
	}
	if entry == nil {
		// Another caller removed it after the read above.
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("delete_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.DeleteObject", "object", catalog.NewEntryNotFoundError(req.Key))
	}
	size := entry.Size

	// Delete from all backends
	permanent := true
	allLocations := entry.GetAllLocations()
	for _, loc := range allLocations {
		backend, err := s.backendMgr.GetBackend(loc.Store)
		if err != nil {
			permanent = false
			s.logger.WithFields(map[string]interface{}{
				"key":   req.Key,
				"store": loc.Store,
				"error": err.Error(),
			}).Warn("failed to get backend for deletion")
			continue
		}

		if err := backend.DeleteWithContext(ctx, loc.ObjectRef); err != nil {
			permanent = false
			s.logger.WithFields(map[string]interface{}{
				"key":   req.Key,
				"store": loc.Store,
				"error": err.Error(),
			}).Warn("failed to delete object from backend")
		}
	}

	// Update metrics
	if s.metrics != nil && s.metrics.objectsDeleted != nil {
		s.metrics.objectsDeleted.Inc()
	}

	s.logger.WithFields(map[string]interface{}{
		"key":  req.Key,
		"size": size,
	}).Info("object deleted successfully")

	return &DeleteObjectResponse{
		Key:       req.Key,
		Success:   true,
		Size:      size,
		Timestamp: time.Now().UnixNano(),
		Permanent: permanent,
	}, nil
}

// removeCatalogEntry removes the catalog entry under key and returns the
// entry it removed, nil when there was none. Another node may add a copy
// between the caller's read and the removal; the removed entry names it. A
// manager that does not return the removed entry leaves read, the caller's.
func (s *objectStorageService) removeCatalogEntry(ctx context.Context, key string, read *catalog.CatalogEntry) (*catalog.CatalogEntry, error) {
	if remover, ok := s.catalogMgr.(catalog.EntryRemover); ok {
		return remover.Remove(ctx, key)
	}
	if err := s.catalogMgr.Delete(ctx, key); err != nil {
		return nil, err
	}
	return read, nil
}

// HeadObject retrieves object metadata without the data.
func (s *objectStorageService) HeadObject(ctx context.Context, req *HeadObjectRequest) (*HeadObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("head_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("head_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.HeadObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.HeadObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Get catalog entry
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		// Return not found response instead of error for HEAD
		return &HeadObjectResponse{
			Key:    req.Key,
			Exists: false,
		}, nil
	}

	// Validate tenant access if specified
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		return &HeadObjectResponse{
			Key:    req.Key,
			Exists: false,
		}, nil
	}

	return &HeadObjectResponse{
		Key:          osTenantStripKey(req.TenantID, entry.Key),
		Exists:       true,
		ContentType:  entry.ContentType,
		Size:         entry.Size,
		Checksum:     entry.Checksum,
		Version:      entry.Version,
		Tags:         entry.Tags,
		TenantID:     entry.TenantID,
		Status:       string(entry.Status),
		CreatedAt:    entry.CreatedAt,
		ModifiedAt:   entry.ModifiedAt,
		LastAccessAt: entry.LastAccessAt,
		Backend:      entry.PrimaryStore.Store,
		ReplicaCount: len(entry.Replicas),
	}, nil
}

// =============================================================================
// Listing Operations
// =============================================================================

// ListObjects lists objects matching the specified criteria.
func (s *objectStorageService) ListObjects(ctx context.Context, req *ListObjectsRequest) (*ListObjectsResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("list_objects").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("list_objects", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.ListObjects", req.TenantID)
	if err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}

	// A tenant lists only its own namespace; keys come back unscoped. The
	// cursor is a catalog key in that namespace, and a prefix listing
	// resumes after the key it names.
	listPrefix := osTenantListPrefix(req.TenantID) + req.Prefix
	cursorAt := func(key string) string { return key }
	listPage := func(cursor string, n int) (*catalog.ListResult, error) {
		page, err := s.catalogMgr.ListByPrefix(ctx, listPrefix, &catalog.ListOptions{Limit: n, Cursor: cursor})
		if err != nil {
			return nil, api.NewStorageOperationError("objectstorage.ListObjects", "list objects", err)
		}
		return page, nil
	}
	result, err := s.catalogMgr.ListByPrefix(ctx, listPrefix, &catalog.ListOptions{Limit: limit + 1, Cursor: req.Cursor})
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("list_objects", "storage_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.ListObjects", "list objects", err)
	}

	// Convert to ObjectSummary. Only entries the caller may access count
	// toward the page, and the cursor is the catalog position of the last
	// returned entry, never of a key the tenant filter hid.
	objects := make([]*ObjectSummary, 0, limit)
	accept := func(key string, keep bool) (bool, error) {
		entry, err := s.catalogMgr.Get(ctx, key)
		if err != nil {
			if objectscope.IsStrictCatalogReads(ctx) && !catalog.IsNotFound(err) {
				if s.metrics != nil && s.metrics.operationErrors != nil {
					s.metrics.operationErrors.WithLabelValues("list_objects", "storage_error").Inc()
				}
				return false, api.NewStorageOperationError("objectstorage.ListObjects", "read catalog entry", err)
			}
			return false, nil
		}

		// Filter by tenant if specified
		if !tenantMayAccess(req.TenantID, entry.TenantID) {
			return false, nil
		}
		if !keep {
			return true, nil
		}

		summary := &ObjectSummary{
			Key:         osTenantStripKey(req.TenantID, entry.Key),
			Size:        entry.Size,
			ContentType: entry.ContentType,
			Version:     entry.Version,
			Status:      string(entry.Status),
			CreatedAt:   entry.CreatedAt,
			ModifiedAt:  entry.ModifiedAt,
		}

		if req.IncludeTags {
			summary.Tags = entry.Tags
		}

		objects = append(objects, summary)
		return true, nil
	}
	nextCursor, hasMore, err := pageAuthorized(listPage, cursorAt, limit, result, accept)
	if err != nil {
		return nil, err
	}

	return &ListObjectsResponse{
		Objects:    objects,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		TotalCount: result.Total,
		Timestamp:  time.Now().UnixNano(),
	}, nil
}

// ListByTag lists objects with a specific tag.
func (s *objectStorageService) ListByTag(ctx context.Context, req *ListByTagRequest) (*ListByTagResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("list_by_tag").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("list_by_tag", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.ListByTag", req.TenantID)
	if err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}

	result, err := s.catalogMgr.ListByTag(ctx, req.TagName, req.TagValue, &catalog.ListOptions{Limit: limit + 1, Cursor: req.Cursor})
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("list_by_tag", "storage_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.ListByTag", "list objects by tag", err)
	}

	cursorAt := tagListCursor(req.TagName, req.TagValue)
	listPage := func(cursor string, n int) (*catalog.ListResult, error) {
		page, err := s.catalogMgr.ListByTag(ctx, req.TagName, req.TagValue, &catalog.ListOptions{Limit: n, Cursor: cursor})
		if err != nil {
			return nil, api.NewStorageOperationError("objectstorage.ListByTag", "list objects by tag", err)
		}
		return page, nil
	}

	// Convert to ObjectSummary over the entries the caller may access only
	// (see pageAuthorized).
	objects := make([]*ObjectSummary, 0, limit)
	accept := func(key string, keep bool) (bool, error) {
		entry, err := s.catalogMgr.Get(ctx, key)
		if err != nil {
			return false, nil
		}

		// Filter by tenant if specified
		if !tenantMayAccess(req.TenantID, entry.TenantID) {
			return false, nil
		}
		if keep {
			objects = append(objects, &ObjectSummary{
				Key:         osTenantStripKey(req.TenantID, entry.Key),
				Size:        entry.Size,
				ContentType: entry.ContentType,
				Version:     entry.Version,
				Status:      string(entry.Status),
				CreatedAt:   entry.CreatedAt,
				ModifiedAt:  entry.ModifiedAt,
			})
		}
		return true, nil
	}
	nextCursor, hasMore, err := pageAuthorized(listPage, cursorAt, limit, result, accept)
	if err != nil {
		return nil, err
	}

	return &ListByTagResponse{
		Objects:    objects,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		TotalCount: result.Total,
		Timestamp:  time.Now().UnixNano(),
	}, nil
}

// pageAuthorized collects one page of up to limit entries the caller may
// access, walking raw catalog pages (first is the page already read from
// the caller's cursor). accept(key, true) checks a key and records it;
// accept(key, false) only checks it, to decide whether more accessible
// entries follow. cursorAt maps a key to the catalog cursor that resumes
// right after it. The returned cursor is cursorAt of the last RETURNED entry, or ""
// when nothing accessible follows: a raw cursor that may name a key the
// tenant filter hid is never handed back.
func pageAuthorized(
	list func(cursor string, n int) (*catalog.ListResult, error),
	cursorAt func(key string) string,
	limit int,
	first *catalog.ListResult,
	accept func(key string, keep bool) (bool, error),
) (string, bool, error) {
	// lastKey is the last entry this page returns. The continuation cursor
	// is that entry's own catalog cursor, derived from the key itself: a
	// second listing could see concurrent writes and name a different
	// (possibly filtered) entry.
	lastKey := ""
	kept := 0
	page := first
	for {
		for _, key := range page.Keys {
			ok, err := accept(key, kept < limit)
			if err != nil {
				return "", false, err
			}
			if !ok {
				continue
			}
			if kept == limit {
				next := ""
				if lastKey != "" {
					next = cursorAt(lastKey)
				}
				if next == "" {
					return "", false, nil
				}
				return next, true, nil
			}
			kept++
			lastKey = key
		}
		if !page.HasMore || page.NextCursor == "" {
			return "", false, nil
		}
		next, err := list(page.NextCursor, limit+1)
		if err != nil {
			return "", false, err
		}
		page = next
	}
}

// tagListCursor maps an object key to the tag-index cursor that resumes a
// ListByTag(tag, value) listing right after that key: the catalog's tag
// cursor is the base64 tag-index key of the last listed entry.
func tagListCursor(tag, value string) func(key string) string {
	return func(key string) string {
		objKey, err := catalog.ParseKey(key)
		if err != nil {
			return ""
		}
		return base64.StdEncoding.EncodeToString(objKey.TagIndexKey(tag, value))
	}
}

// ListByTenant lists objects owned by a specific tenant.
func (s *objectStorageService) ListByTenant(ctx context.Context, req *ListByTenantRequest) (*ListByTenantResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("list_by_tenant").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("list_by_tenant", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.ListByTenant", req.TenantID)
	if err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}

	opts := &catalog.ListOptions{
		Limit:  limit,
		Cursor: req.Cursor,
	}

	// The system tenant is the platform scope: its objects record no tenant.
	var result *catalog.ListResult
	if req.TenantID == "" {
		result, err = s.catalogMgr.ListWithoutTenant(ctx, opts)
	} else {
		result, err = s.catalogMgr.ListByTenant(ctx, req.TenantID, opts)
	}
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("list_by_tenant", "storage_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.ListByTenant", "list objects by tenant", err)
	}

	// Convert to ObjectSummary
	objects := make([]*ObjectSummary, 0, len(result.Keys))
	for _, key := range result.Keys {
		entry, err := s.catalogMgr.Get(ctx, key)
		if err != nil {
			continue
		}

		summary := &ObjectSummary{
			Key:         osTenantStripKey(req.TenantID, entry.Key),
			Size:        entry.Size,
			ContentType: entry.ContentType,
			Version:     entry.Version,
			Status:      string(entry.Status),
			CreatedAt:   entry.CreatedAt,
			ModifiedAt:  entry.ModifiedAt,
		}

		if req.IncludeTags {
			summary.Tags = entry.Tags
		}

		objects = append(objects, summary)
	}

	return &ListByTenantResponse{
		Objects:    objects,
		NextCursor: result.NextCursor,
		HasMore:    result.HasMore,
		TotalCount: result.Total,
		Timestamp:  time.Now().UnixNano(),
	}, nil
}

// =============================================================================
// Copy Operations
// =============================================================================

// CopyObject copies an object to a new location.
func (s *objectStorageService) CopyObject(ctx context.Context, req *CopyObjectRequest) (*CopyObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("copy_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("copy_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.CopyObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.CopyObject", req.SourceKey, req.DestinationKey); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.CopyObject", req.DestinationKey); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Get source object
	getReq := &GetObjectRequest{
		Key:             req.SourceKey,
		IncludeMetadata: true,
	}
	sourceObj, err := s.GetObject(ctx, getReq)
	if err != nil {
		return nil, err
	}

	// Check if destination exists
	exists, _ := s.catalogMgr.Exists(ctx, osTenantScopedKey(req.TenantID, req.DestinationKey))
	if exists && !req.OverwriteExisting {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("copy_object", "already_exists").Inc()
		}
		return nil, api.NewDestinationExistsError("objectstorage.CopyObject")
	}

	// Put to destination
	putReq := &PutObjectRequest{
		Key:           req.DestinationKey,
		Value:         sourceObj.Value,
		ContentType:   sourceObj.ContentType,
		TenantID:      req.TenantID,
		Tags:          sourceObj.Tags,
		TargetBackend: req.TargetBackend,
	}

	if req.TenantID == "" {
		putReq.TenantID = sourceObj.TenantID
	}

	putResp, err := s.PutObject(ctx, putReq)
	if err != nil {
		return nil, err
	}

	return &CopyObjectResponse{
		Key:       putResp.Key,
		ObjectID:  putResp.ObjectID,
		Size:      putResp.Size,
		Checksum:  putResp.Checksum,
		Version:   putResp.Version,
		Backend:   putResp.Backend,
		CreatedAt: putResp.CreatedAt,
	}, nil
}

// =============================================================================
// Replication & Migration Operations
// =============================================================================

// ReplicateObject replicates an object to target backends.
func (s *objectStorageService) ReplicateObject(ctx context.Context, req *ReplicateObjectRequest) (*ReplicateObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("replicate_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("replicate_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.ReplicateObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.ReplicateObject", req.Key); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.ReplicateObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Hold the key shared from the catalog read through the source
	// read: an overwrite waits rather than removing the object read here.
	keyLock := s.keyLock(req.Key)
	keyLock.RLock()
	defer keyLock.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()

	// Get catalog entry
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("replicate_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.ReplicateObject", "object", err)
	}

	// Validate tenant access
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("replicate_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.ReplicateObject")
	}

	// Get source backend
	srcBackend, err := s.backendMgr.GetBackend(entry.PrimaryStore.Store)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("replicate_object", "source_unavailable").Inc()
		}
		return nil, api.NewBackendUnavailableError("objectstorage.ReplicateObject", err)
	}

	// Read object data
	reader, err := srcBackend.GetWithContext(ctx, entry.PrimaryStore.ObjectRef)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("replicate_object", "read_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.ReplicateObject", "read source object", err)
	}
	var buf bytes.Buffer
	_, readErr := buf.ReadFrom(reader)
	if closeErr := reader.Close(); closeErr != nil {
		s.logger.WithError(closeErr).Warn("failed to close reader during replication")
	}
	// A partial read is never copied.
	if readErr != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("replicate_object", "read_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.ReplicateObject", "read source object", readErr)
	}

	// Replicate to each target
	results := make(map[string]*ReplicationResult)
	allSuccess := true

	for _, target := range req.Targets {
		result := &ReplicationResult{
			Target: target,
		}
		replicationStart := time.Now()

		// Skip if already replicated. A copy that is not active cannot be
		// relied on, so it is not a success.
		if entry.HasLocation(target) {
			loc := entry.GetLocation(target)
			result.Success = loc.IsActive()
			if !result.Success {
				result.Error = "existing copy is " + string(loc.Status)
				allSuccess = false
			}
			result.Duration = time.Since(replicationStart).Milliseconds()
			results[target] = result
			continue
		}

		// Get target backend
		targetBackend, err := s.backendMgr.GetBackend(target)
		if err != nil {
			result.Success = false
			result.Error = err.Error()
			result.Duration = time.Since(replicationStart).Milliseconds()
			results[target] = result
			allSuccess = false
			continue
		}

		// Generate new object ref for replica
		replicaRef := s.generateObjectRef(osTenantScopedKey(req.TenantID, req.Key) + ":" + target)

		// Write to target
		if err := targetBackend.PutWithContext(ctx, replicaRef, bytes.NewReader(buf.Bytes())); err != nil {
			result.Success = false
			result.Error = err.Error()
			result.Duration = time.Since(replicationStart).Milliseconds()
			results[target] = result
			allSuccess = false
			continue
		}

		// Add replica location to catalog
		loc := &catalog.StoreLocation{
			Store:      target,
			ObjectRef:  replicaRef,
			StoredSize: int64(buf.Len()),
			Status:     catalog.LocationStatusActive,
			SyncedAt:   time.Now().UnixNano(),
		}

		if err := s.catalogMgr.AddLocation(ctx, osTenantScopedKey(req.TenantID, req.Key), loc); err != nil {
			// The catalog does not name the copy, so nothing can read it. The
			// blob is removed only when the catalog surely kept nothing.
			s.logger.WithFields(map[string]interface{}{
				"key":        req.Key,
				"target":     target,
				"object_ref": replicaRef,
				"error":      err.Error(),
			}).Warn("failed to add replica location to catalog")
			if catalogPutRejected(err) {
				s.discardBackendObject(ctx, targetBackend, replicaRef, "failed to clean up replica after catalog error")
			}
			result.Success = false
			result.Error = err.Error()
			result.Duration = time.Since(replicationStart).Milliseconds()
			results[target] = result
			allSuccess = false
			continue
		}

		result.Success = true
		result.Duration = time.Since(replicationStart).Milliseconds()
		results[target] = result
	}

	status := "completed"
	if !allSuccess {
		status = "partial"
	}

	return &ReplicateObjectResponse{
		Key:       req.Key,
		Status:    status,
		Results:   results,
		Timestamp: time.Now().UnixNano(),
	}, nil
}

// MigrateObject migrates an object to a new backend.
func (s *objectStorageService) MigrateObject(ctx context.Context, req *MigrateObjectRequest) (*MigrateObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("migrate_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("migrate_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.MigrateObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.MigrateObject", req.Key); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.MigrateObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Get catalog entry
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("migrate_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.MigrateObject", "object", err)
	}

	// Validate tenant access
	if req.TenantID != "" && entry.TenantID != req.TenantID {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("migrate_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.MigrateObject")
	}

	source := entry.PrimaryStore

	// The object is already where it should be: its primary is both the source
	// and the target, so there is nothing to copy and nothing to delete.
	if req.TargetBackend == source.Store {
		return &MigrateObjectResponse{
			Key:               req.Key,
			SourceBackend:     source.Store,
			TargetBackend:     req.TargetBackend,
			Success:           true,
			DeletedFromSource: false,
			Timestamp:         time.Now().UnixNano(),
		}, nil
	}

	// Replicate to target first
	replicateReq := &ReplicateObjectRequest{
		Key:         req.Key,
		Targets:     []string{req.TargetBackend},
		TenantID:    req.TenantID,
		Synchronous: true,
	}

	replicated, err := s.ReplicateObject(ctx, replicateReq)
	if err != nil {
		return nil, err
	}
	if err := replicationFailure("objectstorage.MigrateObject", replicated, req.TargetBackend); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("migrate_object", "replication_error").Inc()
		}
		return nil, err
	}

	// Set target as primary
	if err := s.catalogMgr.SetPrimaryStore(ctx, osTenantScopedKey(req.TenantID, req.Key), req.TargetBackend); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("migrate_object", "set_primary_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.MigrateObject", "set new primary store", err)
	}

	deletedFromSource := false

	// Delete from source if requested. A blob the catalog still names is kept.
	if req.DeleteFromSource {
		if err := s.catalogMgr.RemoveLocation(ctx, osTenantScopedKey(req.TenantID, req.Key), source.Store); err != nil {
			s.logger.WithFields(map[string]interface{}{
				"key":    req.Key,
				"source": source.Store,
				"error":  err.Error(),
			}).Warn("failed to remove source location from catalog")
		} else if srcBackend, err := s.backendMgr.GetBackend(source.Store); err == nil {
			if err := srcBackend.DeleteWithContext(ctx, source.ObjectRef); err != nil {
				s.logger.WithFields(map[string]interface{}{
					"key":    req.Key,
					"source": source.Store,
					"error":  err.Error(),
				}).Warn("failed to delete object from source backend")
			} else {
				deletedFromSource = true
			}
		}
	}

	return &MigrateObjectResponse{
		Key:               req.Key,
		SourceBackend:     source.Store,
		TargetBackend:     req.TargetBackend,
		Success:           true,
		DeletedFromSource: deletedFromSource,
		Timestamp:         time.Now().UnixNano(),
	}, nil
}

// =============================================================================
// Archive & Restore Operations
// =============================================================================

// ArchiveObject moves an object to archive storage.
func (s *objectStorageService) ArchiveObject(ctx context.Context, req *ArchiveObjectRequest) (*ArchiveObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("archive_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.ArchiveObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.ArchiveObject", req.Key); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.ArchiveObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Get catalog entry
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.ArchiveObject", "object", err)
	}

	// Check if already archived
	if entry.Status == catalog.StatusArchived {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "already_archived").Inc()
		}
		return nil, api.NewAlreadyArchivedError("objectstorage.ArchiveObject")
	}

	// Validate tenant access
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.ArchiveObject")
	}

	// Determine archive target
	archiveStore := req.TargetStore
	if archiveStore == "" {
		cfg, _ := s.configResolver.ResolveConfig(entry.TenantID, entry.ShardID)
		if cfg != nil && cfg.Archive != nil && cfg.Archive.TargetStore != "" {
			archiveStore = cfg.Archive.TargetStore
		}
	}

	if archiveStore == "" {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "no_archive_store").Inc()
		}
		return nil, api.NewNotConfiguredError("objectstorage.ArchiveObject", "archive store")
	}

	// The primary is not an archive copy of itself.
	if archiveStore == entry.PrimaryStore.Store {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "invalid_input").Inc()
		}
		return nil, api.NewValidationError("objectstorage.ArchiveObject", "archive store is the object's current primary store")
	}

	// Replicate to archive store
	replicateReq := &ReplicateObjectRequest{
		Key:         req.Key,
		Targets:     []string{archiveStore},
		TenantID:    req.TenantID,
		Synchronous: true,
	}

	replicated, err := s.ReplicateObject(ctx, replicateReq)
	if err != nil {
		return nil, err
	}
	if err := replicationFailure("objectstorage.ArchiveObject", replicated, archiveStore); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "replication_error").Inc()
		}
		return nil, err
	}

	// Hold the key exclusively to the end, so no reader of the old primary blob
	// is cut off. ReplicateObject takes the same lock, so it has returned.
	keyLock := s.keyLock(req.Key)
	keyLock.Lock()
	defer keyLock.Unlock()

	// Get the archive location
	entry, catalogErr := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if catalogErr != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "catalog_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.ArchiveObject", "read catalog entry", catalogErr)
	}
	archiveLoc := archiveCopy(entry, archiveStore)
	if archiveLoc == nil {
		return nil, api.NewStorageOperationError("objectstorage.ArchiveObject", "find archive copy",
			&replicaCopyError{store: archiveStore, reason: noActiveCopy})
	}
	// GetObject returns a primary's bytes as they are stored.
	if req.DeleteFromPrimary && archiveLoc.Compressed {
		return nil, api.NewStorageOperationError("objectstorage.ArchiveObject", "find archive copy",
			&replicaCopyError{store: archiveStore, reason: "the copy is compressed and cannot replace the primary"})
	}
	oldPrimary := entry.PrimaryStore

	// Update entry status and set archive store. When the primary blob is to be
	// deleted, the archive copy becomes the primary, so the entry never names a
	// blob that is gone. The updater can run more than once.
	err = s.catalogMgr.Update(ctx, osTenantScopedKey(req.TenantID, req.Key), func(e *catalog.CatalogEntry) error {
		if e.PrimaryStore.Store != oldPrimary.Store || e.PrimaryStore.ObjectRef != oldPrimary.ObjectRef {
			return &replicaCopyError{store: oldPrimary.Store, reason: "the object changed while it was archived"}
		}
		loc := archiveCopy(e, archiveStore)
		if loc == nil {
			return &replicaCopyError{store: archiveStore, reason: noActiveCopy}
		}
		e.ArchiveStore = loc.Clone()
		if req.DeleteFromPrimary {
			e.PrimaryStore = *loc
			e.RemoveReplica(archiveStore)
		}
		e.MarkArchived()
		return nil
	})

	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("archive_object", "update_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.ArchiveObject", "update archive status", err)
	}

	deletedFromPrimary := false

	// Delete the old primary blob if requested: the catalog no longer names it
	if req.DeleteFromPrimary {
		primaryBackend, err := s.backendMgr.GetBackend(oldPrimary.Store)
		if err == nil {
			if err := primaryBackend.DeleteWithContext(ctx, oldPrimary.ObjectRef); err != nil {
				s.logger.WithFields(map[string]interface{}{
					"key":     req.Key,
					"primary": oldPrimary.Store,
					"error":   err.Error(),
				}).Warn("failed to delete object from primary")
			} else {
				deletedFromPrimary = true
			}
		}
	}

	return &ArchiveObjectResponse{
		Key:                req.Key,
		ArchiveStore:       archiveStore,
		Success:            true,
		DeletedFromPrimary: deletedFromPrimary,
		ArchivedAt:         time.Now().UnixNano(),
	}, nil
}

// RestoreObject restores an archived object to active storage.
func (s *objectStorageService) RestoreObject(ctx context.Context, req *RestoreObjectRequest) (*RestoreObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("restore_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.RestoreObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.RestoreObject", req.Key); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.RestoreObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Get catalog entry
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.RestoreObject", "object", err)
	}

	// Check if object is archived
	if entry.Status != catalog.StatusArchived {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "not_archived").Inc()
		}
		return nil, api.NewNotArchivedError("objectstorage.RestoreObject")
	}

	// Validate tenant access
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.RestoreObject")
	}

	// Determine target backend
	targetBackend := req.TargetBackend
	if targetBackend == "" {
		cfg, _ := s.configResolver.ResolveConfig(entry.TenantID, entry.ShardID)
		if cfg != nil {
			targetBackend = cfg.PrimaryBackend
		}
	}

	if targetBackend == "" {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "no_target").Inc()
		}
		return nil, api.NewNoTargetSpecifiedError("objectstorage.RestoreObject", "target backend")
	}

	// Replicate from archive to target
	replicateReq := &ReplicateObjectRequest{
		Key:         req.Key,
		Targets:     []string{targetBackend},
		TenantID:    req.TenantID,
		Synchronous: true,
	}

	replicated, err := s.ReplicateObject(ctx, replicateReq)
	if err != nil {
		return nil, err
	}
	if err := replicationFailure("objectstorage.RestoreObject", replicated, targetBackend); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "replication_error").Inc()
		}
		return nil, err
	}

	// Set restored location as primary
	if err := s.catalogMgr.SetPrimaryStore(ctx, osTenantScopedKey(req.TenantID, req.Key), targetBackend); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "set_primary_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.RestoreObject", "set primary store", err)
	}

	// Update status to active
	err = s.catalogMgr.Update(ctx, osTenantScopedKey(req.TenantID, req.Key), func(e *catalog.CatalogEntry) error {
		e.Status = catalog.StatusActive
		e.ModifiedAt = time.Now().UnixNano()
		e.Version++
		return nil
	})

	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("restore_object", "update_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.RestoreObject", "update status", err)
	}

	return &RestoreObjectResponse{
		Key:        req.Key,
		Backend:    targetBackend,
		Success:    true,
		RestoredAt: time.Now().UnixNano(),
	}, nil
}

// =============================================================================
// Verification Operations
// =============================================================================

// VerifyObject verifies object integrity across storage backends.
func (s *objectStorageService) VerifyObject(ctx context.Context, req *VerifyObjectRequest) (*VerifyObjectResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("verify_object").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("verify_object", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.VerifyObject", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.VerifyObject", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Hold the key shared from the catalog read through the backend
	// read: an overwrite waits rather than removing the object read here.
	keyLock := s.keyLock(req.Key)
	keyLock.RLock()
	defer keyLock.RUnlock()

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Get catalog entry
	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("verify_object", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.VerifyObject", "object", err)
	}

	// Validate tenant access
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("verify_object", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.VerifyObject")
	}

	// Determine stores to verify
	storesToVerify := req.Stores
	if len(storesToVerify) == 0 {
		// Verify all locations
		locations := entry.GetAllLocations()
		storesToVerify = make([]string, len(locations))
		for i, loc := range locations {
			storesToVerify[i] = loc.Store
		}
	}

	results := make(map[string]*VerificationResult)
	allValid := true

	for _, store := range storesToVerify {
		result := &VerificationResult{
			Store: store,
		}

		// Get location for this store
		loc := entry.GetLocation(store)
		if loc == nil {
			result.Valid = false
			result.Error = "location not found in catalog"
			results[store] = result
			allValid = false
			continue
		}

		// Get backend
		backend, err := s.backendMgr.GetBackend(store)
		if err != nil {
			result.Valid = false
			result.Error = fmt.Sprintf("backend unavailable: %v", err)
			results[store] = result
			allValid = false
			continue
		}

		// Read object and verify
		reader, err := backend.GetWithContext(ctx, loc.ObjectRef)
		if err != nil {
			result.Valid = false
			result.Error = fmt.Sprintf("failed to read object: %v", err)
			results[store] = result
			allValid = false
			continue
		}

		var buf bytes.Buffer
		_, err = buf.ReadFrom(reader)
		if closeErr := reader.Close(); closeErr != nil {
			s.logger.WithError(closeErr).Warn("failed to close reader during integrity check")
		}

		if err != nil {
			result.Valid = false
			result.Error = fmt.Sprintf("failed to read object data: %v", err)
			results[store] = result
			allValid = false
			continue
		}

		// Verify size
		result.SizeMatch = int64(buf.Len()) == entry.Size

		// Verify checksum
		computedChecksum := sha256.Sum256(buf.Bytes())
		result.ChecksumMatch = bytes.Equal(computedChecksum[:], entry.Checksum)

		result.Valid = result.SizeMatch && result.ChecksumMatch

		if !result.Valid {
			allValid = false
			if !result.SizeMatch {
				result.Error = fmt.Sprintf("size mismatch: expected %d, got %d", entry.Size, buf.Len())
			} else {
				result.Error = "checksum mismatch"
			}
		}

		results[store] = result
	}

	return &VerifyObjectResponse{
		Key:       req.Key,
		Valid:     allValid,
		Results:   results,
		Repaired:  false,
		Timestamp: time.Now().UnixNano(),
	}, nil
}

// =============================================================================
// Policy Management Operations
// =============================================================================

// SetObjectPolicy sets policies for an object.
func (s *objectStorageService) SetObjectPolicy(ctx context.Context, req *SetObjectPolicyRequest) (*SetObjectPolicyResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("set_object_policy").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("set_object_policy", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.SetObjectPolicy", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.SetObjectPolicy", req.Key); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.SetObjectPolicy", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// A key missing from the caller's namespace is not found, as in the
	// other verbs, rather than an uncoded catalog update error.
	if _, getErr := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key)); getErr != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("set_object_policy", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.SetObjectPolicy", "object", getErr)
	}

	var newVersion uint64

	err = s.catalogMgr.Update(ctx, osTenantScopedKey(req.TenantID, req.Key), func(entry *catalog.CatalogEntry) error {
		// Validate tenant access
		if !tenantMayAccess(req.TenantID, entry.TenantID) {
			return api.NewCrossTenantAccessError("objectstorage.SetObjectPolicy")
		}

		if req.ReplicationPolicy != nil {
			entry.ReplicationPolicy = req.ReplicationPolicy
		}
		if req.ArchivePolicy != nil {
			entry.ArchivePolicy = req.ArchivePolicy
		}
		if req.RetentionPolicy != nil {
			entry.RetentionPolicy = req.RetentionPolicy
		}

		newVersion = entry.Version + 1
		return nil
	})

	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("set_object_policy", "update_error").Inc()
		}
		return nil, err
	}

	return &SetObjectPolicyResponse{
		Key:       req.Key,
		Success:   true,
		Version:   newVersion,
		Timestamp: time.Now().UnixNano(),
	}, nil
}

// GetObjectPolicy retrieves policies for an object.
func (s *objectStorageService) GetObjectPolicy(ctx context.Context, req *GetObjectPolicyRequest) (*GetObjectPolicyResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("get_object_policy").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object_policy", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.GetObjectPolicy", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.GetObjectPolicy", req.Key); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, err := s.catalogMgr.Get(ctx, osTenantScopedKey(req.TenantID, req.Key))
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object_policy", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.GetObjectPolicy", "object", err)
	}

	// Validate tenant access
	if !tenantMayAccess(req.TenantID, entry.TenantID) {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_object_policy", "forbidden").Inc()
		}
		return nil, api.NewCrossTenantAccessError("objectstorage.GetObjectPolicy")
	}

	return &GetObjectPolicyResponse{
		Key:               req.Key,
		ReplicationPolicy: entry.ReplicationPolicy,
		ArchivePolicy:     entry.ArchivePolicy,
		RetentionPolicy:   entry.RetentionPolicy,
		Timestamp:         time.Now().UnixNano(),
	}, nil
}

// =============================================================================
// Backend Management Operations
// =============================================================================

// ListBackends returns available storage backends.
func (s *objectStorageService) ListBackends(ctx context.Context, req *ListBackendsRequest) (*ListBackendsResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("list_backends").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("list_backends", "invalid_input").Inc()
		}
		return nil, err
	}

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	names := s.backendMgr.ListBackends()
	backends := make([]*BackendInfo, 0, len(names))

	for _, name := range names {
		// Filter by type if specified
		cfg, err := s.backendMgr.GetBackendConfig(name)
		if err != nil {
			continue
		}

		if req.FilterByType != "" && cfg.Type != req.FilterByType {
			continue
		}

		info := &BackendInfo{
			Name:    name,
			Type:    cfg.Type,
			Enabled: cfg.Enabled,
			Default: cfg.Default,
			Tier:    string(cfg.Tier),
			Region:  cfg.Region,
		}

		// Get health if requested
		if req.IncludeHealth {
			health, _ := s.backendMgr.CheckHealth(ctx, name)
			if health != nil {
				info.Health = &BackendHealthInfo{
					Healthy:   health.Healthy,
					Latency:   health.Latency.Milliseconds(),
					LastCheck: health.LastCheck.UnixNano(),
					Error:     health.Error,
				}
			}
		}

		backends = append(backends, info)
	}

	return &ListBackendsResponse{
		Backends:  backends,
		Timestamp: time.Now().UnixNano(),
	}, nil
}

// GetBackendHealth returns health status for a backend.
func (s *objectStorageService) GetBackendHealth(ctx context.Context, req *GetBackendHealthRequest) (*GetBackendHealthResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("get_backend_health").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_backend_health", "invalid_input").Inc()
		}
		return nil, err
	}

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	health, err := s.backendMgr.CheckHealth(ctx, req.Name)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_backend_health", "not_found").Inc()
		}
		return nil, api.NewNotFoundWithCauseError("objectstorage.GetBackendHealth", "backend", err)
	}

	return &GetBackendHealthResponse{
		Name:      health.Name,
		Healthy:   health.Healthy,
		Latency:   health.Latency.Milliseconds(),
		LastCheck: health.LastCheck.UnixNano(),
		Status:    health.Status,
		Error:     health.Error,
	}, nil
}

// =============================================================================
// Tenant Management Operations
// =============================================================================

// GetTenantUsage returns storage usage for a tenant.
func (s *objectStorageService) GetTenantUsage(ctx context.Context, req *GetTenantUsageRequest) (*GetTenantUsageResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("get_tenant_usage").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_tenant_usage", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.GetTenantUsage", req.TenantID)
	if err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	usage, err := s.tenantUsage(ctx, req.TenantID)
	if err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_tenant_usage", "storage_error").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.GetTenantUsage", "get tenant usage", err)
	}

	return &GetTenantUsageResponse{
		TenantID:      usage.TenantID,
		ObjectCount:   usage.ObjectCount,
		TotalSize:     usage.TotalSize,
		ActiveCount:   usage.ActiveCount,
		ArchivedCount: usage.ArchivedCount,
		Timestamp:     time.Now().UnixNano(),
	}, nil
}

// tenantUsage returns the usage of the tenant objectStorageTenant resolved,
// where "" is the platform scope, whose objects record no tenant.
func (s *objectStorageService) tenantUsage(ctx context.Context, tenantID string) (*catalog.TenantUsage, error) {
	if tenantID == "" {
		return s.catalogMgr.GetUsageWithoutTenant(ctx)
	}
	return s.catalogMgr.GetTenantUsage(ctx, tenantID)
}

// GetTenantQuotas returns quota settings for a tenant.
func (s *objectStorageService) GetTenantQuotas(ctx context.Context, req *GetTenantQuotasRequest) (*GetTenantQuotasResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("get_tenant_quotas").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("get_tenant_quotas", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.GetTenantQuotas", req.TenantID)
	if err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Get tenant config
	tenantCfg := s.configResolver.GetTenantConfig(req.TenantID)

	var maxStorageBytes, maxObjectSize, maxObjectCount int64
	if tenantCfg != nil {
		maxStorageBytes = tenantCfg.Quotas.MaxStorageBytes
		maxObjectSize = tenantCfg.Quotas.MaxObjectSize
		maxObjectCount = tenantCfg.Quotas.MaxObjectCount
	}

	// Get current usage
	usage, _ := s.tenantUsage(ctx, req.TenantID)
	var usedStorageBytes, usedObjectCount int64
	if usage != nil {
		usedStorageBytes = usage.TotalSize
		usedObjectCount = usage.ObjectCount
	}

	return &GetTenantQuotasResponse{
		TenantID:         req.TenantID,
		MaxStorageBytes:  maxStorageBytes,
		MaxObjectSize:    maxObjectSize,
		MaxObjectCount:   maxObjectCount,
		UsedStorageBytes: usedStorageBytes,
		UsedObjectCount:  usedObjectCount,
		Timestamp:        time.Now().UnixNano(),
	}, nil
}

// SetTenantQuotas sets or updates quotas for a tenant.
func (s *objectStorageService) SetTenantQuotas(ctx context.Context, req *SetTenantQuotasRequest) (*SetTenantQuotasResponse, error) {
	start := time.Now()
	defer func() {
		if s.metrics != nil && s.metrics.operationDuration != nil {
			s.metrics.operationDuration.WithLabelValues("set_tenant_quotas").Observe(time.Since(start).Seconds())
		}
	}()

	// Validate request
	if err := req.Validate(); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("set_tenant_quotas", "invalid_input").Inc()
		}
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.SetTenantQuotas", req.TenantID)
	if err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	if err := s.checkClosed(); err != nil {
		return nil, err
	}

	// Set tenant quotas via config resolver
	quotas := &config.TenantQuotas{
		MaxStorageBytes: req.MaxStorageBytes,
		MaxObjectSize:   req.MaxObjectSize,
		MaxObjectCount:  req.MaxObjectCount,
	}

	if err := s.configResolver.SetTenantQuotas(ctx, req.TenantID, quotas); err != nil {
		if s.metrics != nil && s.metrics.operationErrors != nil {
			s.metrics.operationErrors.WithLabelValues("set_tenant_quotas", "storage").Inc()
		}
		return nil, api.NewStorageOperationError("objectstorage.SetTenantQuotas", "set tenant quotas", err)
	}

	return &SetTenantQuotasResponse{
		TenantID:  req.TenantID,
		UpdatedAt: time.Now().UnixNano(),
	}, nil
}

// =============================================================================
// Batch Operations
// =============================================================================

// BatchPutObjects stores multiple objects in a single operation.
func (s *objectStorageService) BatchPutObjects(ctx context.Context, req *BatchPutObjectsRequest) (*BatchPutObjectsResponse, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.BatchPutObjects", req.TenantID)
	if err != nil {
		return nil, err
	}
	for _, obj := range req.Objects {
		if obj == nil {
			continue
		}
		if err := refuseRegistryKeys(tenantID, "objectStorage.BatchPutObjects", obj.Key); err != nil {
			return nil, err
		}
		if err := refuseStateWrites(ctx, "objectStorage.BatchPutObjects", obj.Key); err != nil {
			return nil, err
		}
	}
	req.TenantID = tenantID

	results := make([]*BatchPutResult, 0, len(req.Objects))
	successCount := 0
	failureCount := 0

	for _, putReq := range req.Objects {
		// Apply tenant override if specified
		if req.TenantID != "" && putReq.TenantID == "" {
			putReq.TenantID = req.TenantID
		}

		resp, err := s.PutObject(ctx, putReq)
		if err != nil {
			failureCount++
			results = append(results, &BatchPutResult{
				Key:     putReq.Key,
				Success: false,
				Error:   err.Error(),
			})

			if !req.ContinueOnError {
				break
			}
			continue
		}

		successCount++
		results = append(results, &BatchPutResult{
			Key:      putReq.Key,
			Success:  true,
			ObjectID: resp.ObjectID,
			Checksum: resp.Checksum,
		})
	}

	return &BatchPutObjectsResponse{
		Results:      results,
		SuccessCount: successCount,
		FailureCount: failureCount,
		Timestamp:    time.Now().UnixNano(),
	}, nil
}

// BatchGetObjects retrieves multiple objects in a single operation.
func (s *objectStorageService) BatchGetObjects(ctx context.Context, req *BatchGetObjectsRequest) (*BatchGetObjectsResponse, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.BatchGetObjects", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.BatchGetObjects", req.Keys...); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	results := make([]*BatchGetResult, 0, len(req.Keys))
	foundCount := 0
	notFoundCount := 0

	for _, key := range req.Keys {
		getReq := &GetObjectRequest{
			Key:             key,
			TenantID:        req.TenantID,
			IncludeMetadata: req.IncludeMetadata,
		}

		resp, err := s.GetObject(ctx, getReq)
		if err != nil {
			notFoundCount++
			results = append(results, &BatchGetResult{
				Key:   key,
				Found: false,
				Error: err.Error(),
			})
			continue
		}

		foundCount++
		results = append(results, &BatchGetResult{
			Key:         key,
			Found:       true,
			Value:       resp.Value,
			ContentType: resp.ContentType,
			Size:        resp.Size,
			Checksum:    resp.Checksum,
			Version:     resp.Version,
			Tags:        resp.Tags,
		})
	}

	return &BatchGetObjectsResponse{
		Results:       results,
		FoundCount:    foundCount,
		NotFoundCount: notFoundCount,
		Timestamp:     time.Now().UnixNano(),
	}, nil
}

// BatchDeleteObjects deletes multiple objects in a single operation.
func (s *objectStorageService) BatchDeleteObjects(ctx context.Context, req *BatchDeleteObjectsRequest) (*BatchDeleteObjectsResponse, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}

	tenantID, err := objectStorageTenant(ctx, "objectStorage.BatchDeleteObjects", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := refuseRegistryKeys(tenantID, "objectStorage.BatchDeleteObjects", req.Keys...); err != nil {
		return nil, err
	}
	if err := refuseStateWrites(ctx, "objectStorage.BatchDeleteObjects", req.Keys...); err != nil {
		return nil, err
	}
	req.TenantID = tenantID

	results := make([]*BatchDeleteResult, 0, len(req.Keys))
	deletedCount := 0
	failureCount := 0

	for _, key := range req.Keys {
		deleteReq := &DeleteObjectRequest{
			Key:      key,
			TenantID: req.TenantID,
		}

		resp, err := s.DeleteObject(ctx, deleteReq)
		if err != nil {
			failureCount++
			results = append(results, &BatchDeleteResult{
				Key:     key,
				Success: false,
				Error:   err.Error(),
			})

			if !req.ContinueOnError {
				break
			}
			continue
		}

		deletedCount++
		results = append(results, &BatchDeleteResult{
			Key:     key,
			Success: true,
			Size:    resp.Size,
		})
	}

	return &BatchDeleteObjectsResponse{
		Results:      results,
		DeletedCount: deletedCount,
		FailureCount: failureCount,
		Timestamp:    time.Now().UnixNano(),
	}, nil
}
