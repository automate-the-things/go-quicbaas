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

package catalog

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// RetentionWorkerName is the standard name for the retention worker.
const RetentionWorkerName = "retention-worker"

const (
	// retentionPageSize is how many entries or pending deletions a scan
	// reads at a time.
	retentionPageSize = 1000
	// retentionPageTimeout bounds the catalog reads of one page.
	retentionPageTimeout = 5 * time.Minute
)

// RetentionTask represents a pending retention enforcement operation.
type RetentionTask struct {
	Key       string
	CreatedAt int64
}

// RetentionWorker enforces retention policies by deleting expired objects.
type RetentionWorker struct {
	*BaseWorker
	catalog  CatalogManager
	backends BackendManager

	// scanInterval is how often to scan for expired entries.
	scanInterval time.Duration
}

// RetentionWorkerConfig extends WorkerConfig with retention-specific settings.
type RetentionWorkerConfig struct {
	*WorkerConfig

	// ScanInterval is how often to scan the catalog for expired entries.
	ScanInterval time.Duration
}

// DefaultRetentionWorkerConfig returns default configuration for retention worker.
func DefaultRetentionWorkerConfig() *RetentionWorkerConfig {
	return &RetentionWorkerConfig{
		WorkerConfig: DefaultWorkerConfig(),
		ScanInterval: time.Hour,
	}
}

// NewRetentionWorker creates a new retention enforcement worker.
func NewRetentionWorker(
	catalog CatalogManager,
	backends BackendManager,
	config *RetentionWorkerConfig,
	logger interfaces.Logger,
) (*RetentionWorker, error) {
	if catalog == nil {
		return nil, ErrCatalogManagerNil
	}
	if backends == nil {
		return nil, ErrBackendManagerNilForWorker
	}

	if config == nil {
		config = DefaultRetentionWorkerConfig()
	}

	base, err := NewBaseWorker(RetentionWorkerName, config.WorkerConfig, logger)
	if err != nil {
		return nil, err
	}

	scanInterval := config.ScanInterval
	if scanInterval <= 0 {
		scanInterval = time.Hour
	}

	return &RetentionWorker{
		BaseWorker:   base,
		catalog:      catalog,
		backends:     backends,
		scanInterval: scanInterval,
	}, nil
}

// Start begins the retention worker's processing loop.
//
// Every goroutine it launches is counted on the wait group before the worker
// is marked running. Stop joins that wait group as soon as it sees a running
// worker, so a counter raised afterwards could be missed by the join and leave
// a scan reading the catalog after the caller believes the worker is done.
func (w *RetentionWorker) Start(ctx context.Context) error {
	goroutines := 1 + w.config.Workers
	w.wg.Add(goroutines)

	if err := w.StartBase(ctx); err != nil {
		w.wg.Add(-goroutines)
		return err
	}

	// Start the scanner goroutine
	go w.scanLoop()

	// Start worker goroutines for processing deletion tasks
	for i := 0; i < w.config.Workers; i++ {
		go w.processLoop(i)
	}

	return nil
}

// Stop gracefully stops the retention worker. It returns only once the scan
// and processing goroutines have returned, so the caller may close the catalog
// store as soon as it does.
func (w *RetentionWorker) Stop() error {
	return w.StopBase()
}

// scanLoop periodically scans the catalog for expired entries.
func (w *RetentionWorker) scanLoop() {
	defer w.wg.Done()

	ticker := time.NewTicker(w.scanInterval)
	defer ticker.Stop()

	// Stop may already have been called between Start marking the worker
	// running and this goroutine being scheduled; skip the initial scan then.
	if !w.ShouldContinue() {
		return
	}

	// Do an initial scan
	w.scanForExpiredEntries()

	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
			w.scanForExpiredEntries()
		}
	}
}

// scanForExpiredEntries finishes the deletions that earlier scans could not,
// then deletes every active entry whose retention has ended.
func (w *RetentionWorker) scanForExpiredEntries() {
	w.finishPendingDeletions()
	if !w.ShouldContinue() {
		return
	}

	expiredCount := 0
	cursor := ""
	for {
		next, expired, ok := w.scanPage(cursor)
		expiredCount += expired
		if !ok {
			return
		}
		if next == "" || !w.ShouldContinue() {
			break
		}
		cursor = next
	}

	if w.logger != nil && expiredCount > 0 {
		w.logger.WithField("expired_count", expiredCount).Info("retention scan completed")
	}
}

// scanPage processes the expired entries of the page of active entries that
// starts after cursor. It returns the cursor of the next page, empty after
// the last one, and the number of expired entries. ok is false when the
// catalog could not be read and the scan must end.
func (w *RetentionWorker) scanPage(cursor string) (next string, expired int, ok bool) {
	ctx, cancel := context.WithTimeout(w.ctx, retentionPageTimeout)
	defer cancel()

	// List the entries with active status. A closed catalog is an ordinary
	// end-of-life condition for a background scan, not a failure to report.
	result, err := w.catalog.ListByStatus(ctx, StatusActive, &ListOptions{Limit: retentionPageSize, Cursor: cursor})
	if err != nil {
		if w.logger != nil && !IsCatalogClosed(err) {
			w.logger.WithError(err).Warn("failed to list entries for retention scan")
		}
		return "", 0, false
	}

	for _, key := range result.Keys {
		if !w.ShouldContinue() {
			break
		}

		entry, err := w.catalog.Get(ctx, key)
		if err != nil {
			// The store closed under the scan: nothing left to read.
			if IsCatalogClosed(err) {
				return "", expired, false
			}
			continue
		}

		if entry.ShouldDelete() {
			// Enqueue directly since we don't have a separate retention queue
			// Process inline using processTask
			task := &RetentionTask{
				Key:       entry.Key,
				CreatedAt: time.Now().UnixNano(),
			}
			w.processTask(w.logger, task)
			expired++
		}
	}

	if !result.HasMore {
		return "", expired, true
	}
	return result.NextCursor, expired, true
}

// finishPendingDeletions deletes the data that is still on record from
// entries removed earlier. A record that cannot be finished yet stays for a
// later scan.
func (w *RetentionWorker) finishPendingDeletions() {
	pdm, ok := w.catalog.(PendingDeletionManager)
	if !ok {
		return
	}

	// PendingDeletions has no cursor, so the records that could not be
	// finished come back with every read. Asking for that many more keeps
	// them from hiding the ones behind them.
	unfinished := make(map[PendingDeletion]struct{})
	for w.ShouldContinue() {
		limit := len(unfinished) + retentionPageSize
		pending, err := w.readPendingDeletions(pdm, limit)
		if err != nil {
			if w.logger != nil && !IsCatalogClosed(err) && !errors.Is(err, ErrPendingDeletionsUnsupported) {
				w.logger.WithError(err).Warn("failed to list pending deletions for retention scan")
			}
			return
		}

		for _, p := range pending {
			if _, seen := unfinished[p]; seen {
				continue
			}
			if !w.ShouldContinue() {
				return
			}
			if !w.finishPendingDeletion(p) {
				unfinished[p] = struct{}{}
			}
		}

		if len(pending) < limit {
			return
		}
	}
}

// readPendingDeletions reads up to limit pending deletions within the time of
// one page.
func (w *RetentionWorker) readPendingDeletions(pdm PendingDeletionManager, limit int) ([]PendingDeletion, error) {
	ctx, cancel := context.WithTimeout(w.ctx, retentionPageTimeout)
	defer cancel()
	return pdm.PendingDeletions(ctx, limit)
}

// finishPendingDeletion runs finishDeletion for p in a task context of its
// own and reports whether p is finished.
func (w *RetentionWorker) finishPendingDeletion(p PendingDeletion) bool {
	ctx, cancel := w.CreateTaskContext()
	defer cancel()
	if err := w.finishDeletion(ctx, p); err != nil {
		w.logUnfinishedDeletion(p, err)
		return false
	}
	return true
}

// processLoop handles tasks that may be enqueued externally.
func (w *RetentionWorker) processLoop(workerID int) {
	defer w.wg.Done()

	// The retention worker primarily uses the scanLoop, but this loop
	// allows for external task enqueueing if needed in the future.
	for w.ShouldContinue() {
		w.Sleep()
	}
}

// processTask processes a single retention task.
func (w *RetentionWorker) processTask(logger interfaces.Logger, task *RetentionTask) {
	w.RecordTaskStart()
	start := time.Now()

	var lastErr error
	for attempt := 0; attempt <= w.config.MaxRetries; attempt++ {
		if attempt > 0 {
			w.RecordTaskRetry()
			delay := w.CalculateRetryDelay(attempt - 1)
			select {
			case <-w.ctx.Done():
				w.RecordTaskFailed()
				return
			case <-time.After(delay):
			}
		}

		err := w.executeRetention(task)
		if err == nil {
			w.RecordTaskComplete(time.Since(start))
			if logger != nil {
				logger.WithFields(map[string]interface{}{
					"key":      task.Key,
					"duration": time.Since(start),
				}).Debug("retention task completed")
			}
			return
		}

		lastErr = err
		if logger != nil {
			logger.WithFields(map[string]interface{}{
				"key":     task.Key,
				"attempt": attempt + 1,
				"error":   err.Error(),
			}).Warn("retention attempt failed")
		}
	}

	w.RecordTaskFailed()
	if logger != nil {
		logger.WithFields(map[string]interface{}{
			"key":   task.Key,
			"error": lastErr.Error(),
		}).Error("retention task failed after retries")
	}
}

// executeRetention performs the actual retention enforcement for a task.
func (w *RetentionWorker) executeRetention(task *RetentionTask) error {
	ctx, cancel := w.CreateTaskContext()
	defer cancel()

	// The entry goes first, so that the data of an object overwritten in the
	// meantime is never touched.
	pending, err := w.removeExpired(ctx, task.Key)
	if err != nil {
		return err
	}

	// The object is removed now. Data that cannot be deleted yet stays on
	// record for a later scan, so it does not fail the task.
	for _, p := range pending {
		if err := w.finishDeletion(ctx, p); err != nil {
			w.logUnfinishedDeletion(p, err)
		}
	}
	return nil
}

// removeExpired removes the entry stored under key if its retention has ended
// and returns the backend objects that are left to delete. A missing entry, or
// one that is not expired, gives none. A catalog that records pending
// deletions decides on the entry stored when the removal commits.
func (w *RetentionWorker) removeExpired(ctx context.Context, key string) ([]PendingDeletion, error) {
	if pdm, ok := w.catalog.(PendingDeletionManager); ok {
		pending, err := pdm.DeleteExpiredRecordingBlobs(ctx, key)
		if err == nil {
			return pending, nil
		}
		if !errors.Is(err, ErrPendingDeletionsUnsupported) {
			return nil, NewRetentionError(key, err)
		}
	}

	entry, err := w.catalog.Get(ctx, key)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil // Already deleted
		}
		return nil, NewTaskProcessingError("retention", key, err)
	}
	if !entry.ShouldDelete() {
		return nil, nil
	}
	if err := w.catalog.Delete(ctx, entry.Key); err != nil {
		return nil, NewRetentionError(key, err)
	}

	locations := entry.GetAllLocations()
	pending := make([]PendingDeletion, 0, len(locations))
	for _, loc := range locations {
		pending = append(pending, PendingDeletion{Key: entry.Key, Store: loc.Store, ObjectRef: loc.ObjectRef})
	}
	return pending, nil
}

// finishDeletion deletes the backend object of p and then clears p's record.
// An error means that the object may still exist and that its record stays.
func (w *RetentionWorker) finishDeletion(ctx context.Context, p PendingDeletion) error {
	backend, err := w.backends.GetBackend(p.Store)
	if err != nil {
		return err
	}

	if err := backend.DeleteWithContext(ctx, p.ObjectRef); err != nil {
		// Some stores report an error for an object they do not hold. Only a
		// listing without the object proves that it is gone.
		keys, listErr := backend.ListWithContext(ctx, p.ObjectRef)
		if listErr != nil || slices.Contains(keys, p.ObjectRef) {
			return NewRetentionError(p.Key, err)
		}
	}

	pdm, ok := w.catalog.(PendingDeletionManager)
	if !ok {
		return nil
	}
	if err := pdm.ClearPendingDeletion(ctx, p); err != nil && !errors.Is(err, ErrPendingDeletionsUnsupported) {
		return err
	}
	return nil
}

// logUnfinishedDeletion warns that the backend object of p is not deleted yet.
func (w *RetentionWorker) logUnfinishedDeletion(p PendingDeletion, err error) {
	if w.logger == nil {
		return
	}
	w.logger.WithFields(map[string]interface{}{
		"key":        p.Key,
		"store":      p.Store,
		"object_ref": p.ObjectRef,
		"error":      err.Error(),
	}).Warn("failed to delete the data of a removed object")
}

// ProcessRetentionTask allows external components to trigger retention for a specific key.
func (w *RetentionWorker) ProcessRetentionTask(key string) error {
	if !w.IsRunning() {
		return NewWorkerNotRunningError(w.name)
	}

	task := &RetentionTask{
		Key:       key,
		CreatedAt: time.Now().UnixNano(),
	}

	w.processTask(w.logger, task)
	return nil
}
