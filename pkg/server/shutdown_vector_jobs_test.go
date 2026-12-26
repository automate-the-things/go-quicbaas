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

//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

package server

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// blockingCompactStorage is a vector storage whose compaction runs until its
// context ends or the test releases it. It records whether it was closed while
// a compaction was still running. The nil embedding makes any other call panic.
type blockingCompactStorage struct {
	interfaces.VectorStorage
	entered chan struct{}
	release chan struct{}

	mu               sync.Mutex
	compacting       bool
	closed           bool
	closedCompacting bool
}

func (s *blockingCompactStorage) ListNamespaces(context.Context) ([]interfaces.VectorNamespaceInfo, error) {
	return nil, nil
}

func (s *blockingCompactStorage) GetNamespaceInfo(_ context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
	return &interfaces.VectorNamespaceInfo{Name: namespace, Dimension: 3}, nil
}

func (s *blockingCompactStorage) GetStats(context.Context, string) (*interfaces.VectorStorageStats, error) {
	return &interfaces.VectorStorageStats{}, nil
}

func (s *blockingCompactStorage) Compact(ctx context.Context, _ string) error {
	s.mu.Lock()
	s.compacting = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.compacting = false
		s.mu.Unlock()
	}()
	close(s.entered)
	select {
	case <-ctx.Done():
	case <-s.release:
	}
	return ctx.Err()
}

func (s *blockingCompactStorage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.closedCompacting = s.compacting
	return nil
}

// TestServer_Shutdown_EndsVectorJobsBeforeStorageCloses checks that an
// accepted asynchronous compaction has ended when Shutdown closes the vector
// storage.
func TestServer_Shutdown_EndsVectorJobsBeforeStorageCloses(t *testing.T) {
	srv := withInMemoryServer(t)
	st := &blockingCompactStorage{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(st.release) })
	svc, err := service.NewVectorService(st, logger.NewAdapter(srv.logger))
	require.NoError(t, err)
	srv.vectorService = svc
	srv.vectorStorage = st

	_, err = svc.CompactNamespace(tenantctx.WithSystem(context.Background()),
		&service.CompactNamespaceRequest{Namespace: "docs", Async: true})
	require.NoError(t, err)
	select {
	case <-st.entered:
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the compaction did not reach the storage")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))

	st.mu.Lock()
	defer st.mu.Unlock()
	assert.True(t, st.closed, "Shutdown closes the vector storage")
	assert.False(t, st.closedCompacting, "the compaction ended before the storage closed")
}

// failingCloseVectorService is a vector service whose Close fails.
type failingCloseVectorService struct {
	service.VectorService
	err error
}

func (f *failingCloseVectorService) Close(context.Context) error { return f.err }

// TestServer_Shutdown_ReportsVectorServiceCloseFailure checks that a failed
// Close of the vector service is part of the shutdown error, and that the
// storage is closed all the same.
func TestServer_Shutdown_ReportsVectorServiceCloseFailure(t *testing.T) {
	srv := withInMemoryServer(t)
	st := &blockingCompactStorage{}
	closeErr := errors.New("vector jobs still running")
	srv.vectorService = &failingCloseVectorService{err: closeErr}
	srv.vectorStorage = st

	err := srv.Shutdown(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), closeErr.Error())
	assert.True(t, st.closed, "a failed Close does not stop the shutdown")
}
