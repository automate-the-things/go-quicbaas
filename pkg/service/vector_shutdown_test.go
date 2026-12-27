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
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// vecShutdownWait bounds a wait for an event that must happen. It is only
// reached when the code under test is wrong.
const vecShutdownWait = 10 * time.Second

// vecShutdownKey is a context key whose value a background job must keep.
type vecShutdownKey struct{}

// vecShutdownStorage is a vector storage whose compaction and scan block on
// channels, and which records every job call made after it was closed.
type vecShutdownStorage struct {
	*vecMockStorage
	// entered receives the context of each blocked compaction or scan.
	entered chan context.Context
	// cancelled receives one value when a blocked call sees its context end.
	cancelled chan struct{}
	// release lets the blocked calls return.
	release chan struct{}
	// ignoreCancel makes a blocked call wait for release only, and succeed.
	ignoreCancel bool

	mu       sync.Mutex
	closed   bool
	returned int
	late     []string
}

func newVecShutdownStorage() *vecShutdownStorage {
	st := &vecShutdownStorage{
		vecMockStorage: newVecMockStorage(),
		entered:        make(chan context.Context, 4),
		cancelled:      make(chan struct{}, 4),
		release:        make(chan struct{}),
	}
	info := interfaces.VectorNamespaceInfo{Name: "docs", Dimension: 3, VectorCount: 1, DistanceMetric: "L2"}
	st.getNamespaceInfoFn = func(context.Context, string) (*interfaces.VectorNamespaceInfo, error) {
		found := info
		return &found, nil
	}
	st.getStatsFn = func(context.Context, string) (*interfaces.VectorStorageStats, error) {
		st.record("GetStats")
		return &interfaces.VectorStorageStats{SizeBytes: 1}, nil
	}
	st.compactFn = func(ctx context.Context, _ string) error {
		return st.block(ctx, "Compact")
	}
	st.scanNamespaceFn = func(ctx context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		if err := st.block(ctx, "ScanNamespace"); err != nil {
			return nil, err
		}
		return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}}, nil
	}
	return st
}

// record notes a call that reaches the storage after it was closed.
func (s *vecShutdownStorage) record(call string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		s.late = append(s.late, call)
	}
}

// block holds one call until release is closed. Unless ignoreCancel is set it
// first waits for ctx to end and returns the context's error.
func (s *vecShutdownStorage) block(ctx context.Context, call string) error {
	s.record(call)
	s.entered <- ctx
	var err error
	if !s.ignoreCancel {
		<-ctx.Done()
		err = ctx.Err()
		s.cancelled <- struct{}{}
	}
	<-s.release
	s.record(call)
	s.mu.Lock()
	s.returned++
	s.mu.Unlock()
	return err
}

func (s *vecShutdownStorage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *vecShutdownStorage) returnedCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.returned
}

func (s *vecShutdownStorage) lateCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.late...)
}

// newVecShutdownService builds a service over st whose namespace "docs" has a
// live index, and returns that index.
func newVecShutdownService(t *testing.T, st interfaces.VectorStorage) (*vectorService, interfaces.VectorIndex) {
	t.Helper()
	factory := &vecMockVectorIndexFactory{
		createFn: func(*interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
			return newVecMockVectorIndex(), nil
		},
	}
	created, err := NewVectorService(st, newVecTestLogger(), WithVectorIndexFactory(factory))
	require.NoError(t, err)
	svc, ok := created.(*vectorService)
	require.True(t, ok)
	live := newVecMockVectorIndex()
	svc.indexes[vectorIndexKey("", "docs")] = live
	return svc, live
}

// vecShutdownRecv waits for one value from ch.
func vecShutdownRecv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(vecShutdownWait):
		require.FailNow(t, "timed out waiting for "+what)
		panic("unreachable")
	}
}

// vecShutdownJob names one kind of background job and how to start and read it.
type vecShutdownJob struct {
	name string
	// start issues the operation and returns the ID of its job.
	start func(ctx context.Context, svc *vectorService, async bool) (string, error)
	// state returns whether the job is in progress and its error.
	state func(svc *vectorService, id string) (bool, error)
}

func vecShutdownJobs() []vecShutdownJob {
	return []vecShutdownJob{
		{
			name: "compaction",
			start: func(ctx context.Context, svc *vectorService, async bool) (string, error) {
				resp, err := svc.CompactNamespace(ctx, &CompactNamespaceRequest{Namespace: "docs", Async: async})
				if err != nil {
					return "", err
				}
				return resp.OperationID, nil
			},
			state: func(svc *vectorService, id string) (bool, error) {
				svc.jobMu.RLock()
				job := svc.compactionJobs[id]
				svc.jobMu.RUnlock()
				job.mu.RLock()
				defer job.mu.RUnlock()
				return job.InProgress, job.Error
			},
		},
		{
			name: "index rebuild",
			start: func(ctx context.Context, svc *vectorService, async bool) (string, error) {
				resp, err := svc.RebuildIndex(ctx, &RebuildIndexRequest{Namespace: "docs", Async: async})
				if err != nil {
					return "", err
				}
				return resp.JobID, nil
			},
			state: func(svc *vectorService, id string) (bool, error) {
				svc.jobMu.RLock()
				job := svc.rebuildJobs[id]
				svc.jobMu.RUnlock()
				job.mu.RLock()
				defer job.mu.RUnlock()
				return job.InProgress, job.Error
			},
		},
	}
}

// requireVecClosedError checks for the error every operation of a closed
// vector service returns.
func requireVecClosedError(t *testing.T, err error) {
	t.Helper()
	var qbErr *qbErrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
	var unavailable *api.ServiceUnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, "vector", unavailable.Service)
}

// requireNoVecJobs checks that the service holds no job and no replay log.
func requireNoVecJobs(t *testing.T, svc *vectorService) {
	t.Helper()
	svc.jobMu.RLock()
	assert.Empty(t, svc.compactionJobs)
	assert.Empty(t, svc.rebuildJobs)
	svc.jobMu.RUnlock()
	svc.indexMu.RLock()
	assert.Empty(t, svc.rebuildLogs)
	svc.indexMu.RUnlock()
}

// TestVectorService_Close_WaitsForBackgroundJobs checks that a job outlives
// its request, is cancelled by Close, and has returned before Close returns.
func TestVectorService_Close_WaitsForBackgroundJobs(t *testing.T) {
	for _, kind := range vecShutdownJobs() {
		t.Run(kind.name, func(t *testing.T) {
			st := newVecShutdownStorage()
			svc, live := newVecShutdownService(t, st)

			reqCtx, endRequest := context.WithCancel(
				context.WithValue(tenantctx.WithSystem(context.Background()), vecShutdownKey{}, "kept"))
			defer endRequest()
			id, err := kind.start(reqCtx, svc, true)
			require.NoError(t, err)
			jobCtx := vecShutdownRecv(t, st.entered, "the job to reach the storage")

			endRequest()
			require.NoError(t, jobCtx.Err(), "the end of the request does not cancel the job")
			assert.Equal(t, "kept", jobCtx.Value(vecShutdownKey{}))

			closed := make(chan error, 1)
			go func() { closed <- svc.Close(context.Background()) }()
			vecShutdownRecv(t, st.cancelled, "Close to cancel the job")
			select {
			case <-closed:
				require.FailNow(t, "Close returned while the job was still in the storage")
			default:
			}

			close(st.release)
			require.NoError(t, vecShutdownRecv(t, closed, "Close to return"))
			assert.Equal(t, 1, st.returnedCalls(), "the job has returned when Close returns")
			require.NoError(t, st.Close())

			inProgress, jobErr := kind.state(svc, id)
			assert.False(t, inProgress)
			require.ErrorIs(t, jobErr, context.Canceled)
			assert.Empty(t, st.lateCalls(), "no job call reaches the closed storage")

			svc.indexMu.RLock()
			defer svc.indexMu.RUnlock()
			assert.Same(t, live, svc.indexes[vectorIndexKey("", "docs")], "the previous index stays in use")
			assert.Empty(t, svc.rebuildLogs)
		})
	}
}

// TestVectorService_Close_CancelledJobThatFinishesItsCall checks a job whose
// storage call succeeds although the job was cancelled: it stops there, records
// the cancellation, and a rebuild does not replace the index.
func TestVectorService_Close_CancelledJobThatFinishesItsCall(t *testing.T) {
	for _, kind := range vecShutdownJobs() {
		t.Run(kind.name, func(t *testing.T) {
			st := newVecShutdownStorage()
			st.ignoreCancel = true
			svc, live := newVecShutdownService(t, st)

			id, err := kind.start(tenantctx.WithSystem(context.Background()), svc, true)
			require.NoError(t, err)
			jobCtx := vecShutdownRecv(t, st.entered, "the job to reach the storage")

			closed := make(chan error, 1)
			go func() { closed <- svc.Close(context.Background()) }()
			vecShutdownRecv(t, jobCtx.Done(), "Close to cancel the job")
			close(st.release)
			require.NoError(t, vecShutdownRecv(t, closed, "Close to return"))

			inProgress, jobErr := kind.state(svc, id)
			assert.False(t, inProgress)
			require.ErrorIs(t, jobErr, context.Canceled)
			svc.indexMu.RLock()
			defer svc.indexMu.RUnlock()
			assert.Same(t, live, svc.indexes[vectorIndexKey("", "docs")])
		})
	}
}

// TestVectorService_Close_RefusesNewJobs checks that a closed service refuses
// both operations before it touches the storage or starts anything.
func TestVectorService_Close_RefusesNewJobs(t *testing.T) {
	for _, kind := range vecShutdownJobs() {
		for _, async := range []bool{false, true} {
			name := kind.name + " synchronous"
			if async {
				name = kind.name + " asynchronous"
			}
			t.Run(name, func(t *testing.T) {
				st := newVecShutdownStorage()
				svc, _ := newVecShutdownService(t, st)
				require.NoError(t, svc.Close(context.Background()))
				require.NoError(t, svc.Close(context.Background()), "a second Close is a no-op")
				st.getNamespaceInfoFn = func(context.Context, string) (*interfaces.VectorNamespaceInfo, error) {
					t.Error("a closed service reads the storage")
					return nil, errors.New("closed")
				}

				_, err := kind.start(tenantctx.WithSystem(context.Background()), svc, async)
				requireVecClosedError(t, err)
				requireNoVecJobs(t, svc)
				assert.Empty(t, st.entered)
			})
		}
	}
}

// TestVectorService_Close_RefusesJobOfRequestInFlight checks a request that
// was accepted before Close and reaches its job start after it.
func TestVectorService_Close_RefusesJobOfRequestInFlight(t *testing.T) {
	for _, kind := range vecShutdownJobs() {
		t.Run(kind.name, func(t *testing.T) {
			st := newVecShutdownStorage()
			svc, _ := newVecShutdownService(t, st)
			reading := make(chan struct{})
			resume := make(chan struct{})
			st.getNamespaceInfoFn = func(context.Context, string) (*interfaces.VectorNamespaceInfo, error) {
				close(reading)
				<-resume
				return &interfaces.VectorNamespaceInfo{Name: "docs", Dimension: 3}, nil
			}

			refused := make(chan error, 1)
			go func() {
				_, err := kind.start(tenantctx.WithSystem(context.Background()), svc, true)
				refused <- err
			}()
			vecShutdownRecv(t, reading, "the request to read the namespace")
			require.NoError(t, svc.Close(context.Background()))
			close(resume)

			requireVecClosedError(t, vecShutdownRecv(t, refused, "the request to return"))
			requireNoVecJobs(t, svc)
			assert.Empty(t, st.entered)
		})
	}
}

// TestVectorService_Close_ReturnsWhenItsContextEnds checks that a job which
// ignores its cancellation cannot hold Close past its context, and that a
// later Close waits for it again.
func TestVectorService_Close_ReturnsWhenItsContextEnds(t *testing.T) {
	for _, kind := range vecShutdownJobs() {
		t.Run(kind.name, func(t *testing.T) {
			st := newVecShutdownStorage()
			st.ignoreCancel = true
			svc, _ := newVecShutdownService(t, st)
			_, err := kind.start(tenantctx.WithSystem(context.Background()), svc, true)
			require.NoError(t, err)
			vecShutdownRecv(t, st.entered, "the job to reach the storage")

			ended, end := context.WithCancel(context.Background())
			end()
			err = svc.Close(ended)
			var qbErr *qbErrors.QBError
			require.ErrorAs(t, err, &qbErr)
			assert.Equal(t, qbErrors.ErrTimeout, qbErr.Code)
			require.ErrorIs(t, err, context.Canceled)

			close(st.release)
			require.NoError(t, svc.Close(context.Background()))
			assert.Equal(t, 1, st.returnedCalls())
			require.NoError(t, svc.Close(ended), "no job is left to wait for")
		})
	}
}

// TestVectorService_Close_RacingRequests checks that every request racing with
// Close is either refused, or its job ends before Close returns.
func TestVectorService_Close_RacingRequests(t *testing.T) {
	st := newVecShutdownStorage()
	st.compactFn = func(context.Context, string) error {
		st.record("Compact")
		return nil
	}
	st.scanNamespaceFn = func(context.Context, string, *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		st.record("ScanNamespace")
		return nil, nil
	}
	svc, _ := newVecShutdownService(t, st)

	const callers, requests = 8, 25
	errs := make(chan error, 2*callers*requests)
	started := make(chan struct{}, 2*callers)
	var wg sync.WaitGroup
	for _, kind := range vecShutdownJobs() {
		for range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range requests {
					_, err := kind.start(tenantctx.WithSystem(context.Background()), svc, true)
					errs <- err
					if i == 0 {
						started <- struct{}{}
					}
				}
			}()
		}
	}
	vecShutdownRecv(t, started, "the first request")
	require.NoError(t, svc.Close(context.Background()))
	require.NoError(t, st.Close())
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			requireVecClosedError(t, err)
		}
	}
	assert.Empty(t, st.lateCalls(), "no job call reaches the closed storage")
}
