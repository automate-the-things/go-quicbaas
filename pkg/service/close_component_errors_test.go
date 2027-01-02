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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
)

// =============================================================================
// Mock Scheduler Engine for Close Tests
// Implements interfaces.SchedulerEngine with all required methods.
// =============================================================================

type closeTestSchedulerEngine struct {
	stopFn func(ctx context.Context) error
}

func (m *closeTestSchedulerEngine) RegisterHandler(string, scheduler.JobHandler) error {
	return nil
}
func (m *closeTestSchedulerEngine) ScheduleJob(context.Context, *scheduler.Job) error {
	return nil
}
func (m *closeTestSchedulerEngine) GetJobWithTenant(context.Context, uint64, string) (*scheduler.Job, error) {
	return nil, nil
}
func (m *closeTestSchedulerEngine) UpdateJob(context.Context, uint64, string, *scheduler.JobUpdateParams) (*scheduler.Job, error) {
	return nil, nil
}
func (m *closeTestSchedulerEngine) DeleteJob(context.Context, uint64, string, bool) error {
	return nil
}
func (m *closeTestSchedulerEngine) ListJobsWithCursor(context.Context, *scheduler.JobQuery) ([]*scheduler.Job, string, error) {
	return nil, "", nil
}
func (m *closeTestSchedulerEngine) TriggerJob(context.Context, uint64, string) error { return nil }
func (m *closeTestSchedulerEngine) PauseJobWithStatus(context.Context, uint64, string) (scheduler.JobStatus, error) {
	return "", nil
}
func (m *closeTestSchedulerEngine) ResumeJobWithStatus(context.Context, uint64, string) (scheduler.JobStatus, error) {
	return "", nil
}
func (m *closeTestSchedulerEngine) CancelJobWithTenant(context.Context, uint64, string, string) (scheduler.JobStatus, error) {
	return "", nil
}
func (m *closeTestSchedulerEngine) GetJobHistory(context.Context, uint64, string, int) ([]*scheduler.JobExecution, error) {
	return nil, nil
}
func (m *closeTestSchedulerEngine) Stats() *scheduler.SchedulerStats { return nil }
func (m *closeTestSchedulerEngine) IsRunning() bool                  { return false }
func (m *closeTestSchedulerEngine) Start(context.Context) error      { return nil }
func (m *closeTestSchedulerEngine) Stop(ctx context.Context) error {
	if m.stopFn != nil {
		return m.stopFn(ctx)
	}
	return nil
}

// =============================================================================
// Close - Scheduler Stop Error Path
// =============================================================================

func TestQuicBaaS_Close_SchedulerStopError(t *testing.T) {
	log := createTestLogger(t)
	db := &quicBaaS{
		logger: log,
	}

	db.schedulerEngine = &closeTestSchedulerEngine{
		stopFn: func(ctx context.Context) error {
			return stderrors.New("scheduler failed to stop")
		},
	}

	// The failed stop is reported, not only logged.
	err := db.Close()
	assert.ErrorContains(t, err, "scheduler failed to stop")
	assert.True(t, db.closed)
}

// TestQuicBaaS_Close_SchedulerStopTimeout: a scheduler that did not stop in
// time is in the returned error, next to the failure of a later component;
// every component is still closed, and a second Close closes nothing again.
func TestQuicBaaS_Close_SchedulerStopTimeout(t *testing.T) {
	stops := 0
	cacheErr := stderrors.New("cache close failed")
	cacheMock := &closeCountingCache{kvAuthCacheMock: newKVAuthCacheMock(), err: cacheErr}
	db := &quicBaaS{
		logger:       createTestLogger(t),
		cacheManager: cacheMock,
		schedulerEngine: &closeTestSchedulerEngine{
			stopFn: func(context.Context) error {
				stops++
				return context.DeadlineExceeded
			},
		},
	}

	var unclosed *api.ShutdownError
	require.ErrorAs(t, db.Close(), &unclosed)
	require.Len(t, unclosed.Errors, 2)
	assert.ErrorIs(t, unclosed.Errors[0], context.DeadlineExceeded)
	assert.ErrorIs(t, unclosed.Errors[1], cacheErr)

	require.NoError(t, db.Close(), "a second Close has nothing left to close")
	assert.Equal(t, 1, stops)
	assert.Equal(t, 1, cacheMock.closes)
}

// closeCountingCache is a cache whose Close fails; it counts the calls.
// TestQuicBaaS_Close_SchedulerNeverStarted: an engine that never ran left
// nothing running, so Close has no stop to report. The stop is still recorded.
func TestQuicBaaS_Close_SchedulerNeverStarted(t *testing.T) {
	for name, withLogger := range map[string]bool{"logger": true, "nil logger": false} {
		t.Run(name, func(t *testing.T) {
			engine := scheduler.New(rotationSchedulerConfig(), schedulerstorage.NewStorage(kvstore.NewMemory()))
			db := &quicBaaS{schedulerEngine: engine}
			if withLogger {
				db.logger = createTestLogger(t)
			}

			require.NoError(t, db.Close())
			assert.True(t, db.closed)
			assert.Error(t, engine.Start(context.Background()), "a closed service's engine must not start")
		})
	}
}

// TestQuicBaaS_Close_SchedulerAlreadyStopped: an engine its owner stopped
// before Close is not a failed stop.
func TestQuicBaaS_Close_SchedulerAlreadyStopped(t *testing.T) {
	engine := scheduler.New(rotationSchedulerConfig(), schedulerstorage.NewStorage(kvstore.NewMemory()))
	require.NoError(t, engine.Start(context.Background()))
	require.NoError(t, engine.Stop(context.Background()))
	db := &quicBaaS{logger: createTestLogger(t), schedulerEngine: engine}

	require.NoError(t, db.Close())
	assert.True(t, db.closed)
}

// TestQuicBaaS_Close_SchedulerOtherCode: only the "stopped" code is exempt; a
// scheduler error with another code is reported.
func TestQuicBaaS_Close_SchedulerOtherCode(t *testing.T) {
	stopErr := &scheduler.SchedulerError{Code: "OTHER", Op: "Stop", Message: "scheduler is not running"}
	db := &quicBaaS{schedulerEngine: &closeTestSchedulerEngine{
		stopFn: func(context.Context) error { return stopErr },
	}}

	var unclosed *api.ShutdownError
	require.ErrorAs(t, db.Close(), &unclosed)
	require.Len(t, unclosed.Errors, 1)
	assert.ErrorIs(t, unclosed.Errors[0], stopErr)
}

type closeCountingCache struct {
	*kvAuthCacheMock
	err    error
	closes int
}

func (c *closeCountingCache) Close() error {
	c.closes++
	return c.err
}

func TestQuicBaaS_Close_SchedulerStopSuccess(t *testing.T) {
	log := createTestLogger(t)
	db := &quicBaaS{
		logger: log,
	}

	stopped := false
	db.schedulerEngine = &closeTestSchedulerEngine{
		stopFn: func(ctx context.Context) error {
			stopped = true
			return nil
		},
	}

	err := db.Close()
	assert.NoError(t, err)
	assert.True(t, stopped)
	assert.True(t, db.closed)
}

// =============================================================================
// Close - Scheduler stop error with nil logger (warn path)
// =============================================================================

func TestQuicBaaS_Close_SchedulerStopError_NilLogger(t *testing.T) {
	db := &quicBaaS{}

	db.schedulerEngine = &closeTestSchedulerEngine{
		stopFn: func(ctx context.Context) error {
			return stderrors.New("scheduler stop failed without logger")
		},
	}

	// Even with a nil logger, Close reports the error and does not panic.
	err := db.Close()
	assert.ErrorContains(t, err, "scheduler stop failed without logger")
	assert.True(t, db.closed)
}

// =============================================================================
// Close - With cache manager and all nil components
// =============================================================================

func TestQuicBaaS_Close_CacheManagerSuccess(t *testing.T) {
	log := createTestLogger(t)
	cacheMock := newKVAuthCacheMock()
	db := &quicBaaS{
		logger:       log,
		cacheManager: cacheMock,
	}

	err := db.Close()
	assert.NoError(t, err)
	assert.True(t, db.closed)
}
