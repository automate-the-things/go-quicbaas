// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

//go:build !integration && raft && local && quic && rest && mcp && vector && qrdb_vector && timeseries && rag

package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// insertGate blocks an Insert of one ID until it is released.
type insertGate struct {
	hit     chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *insertGate) open() { g.once.Do(func() { close(g.release) }) }

// gatedIndexFactory wraps the real index factory. Indexes it creates after
// armNext block in Insert on the IDs armed for them; every other call goes
// to the real index.
type gatedIndexFactory struct {
	inner     interfaces.VectorIndexFactory
	mu        sync.Mutex
	armedNext bool
	gates     map[uint64]*insertGate
}

func newGatedIndexFactory() *gatedIndexFactory {
	return &gatedIndexFactory{inner: NewVectorIndexFactory(), gates: make(map[uint64]*insertGate)}
}

func (f *gatedIndexFactory) gate(id uint64) *insertGate {
	g := &insertGate{hit: make(chan struct{}), release: make(chan struct{})}
	f.gates[id] = g
	return g
}

// armNext gates the next index created on an Insert of id.
func (f *gatedIndexFactory) armNext(t *testing.T, id uint64) *insertGate {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armedNext = true
	g := f.gate(id)
	t.Cleanup(g.open)
	return g
}

// arm gates an Insert of id on the gated indexes already created.
func (f *gatedIndexFactory) arm(t *testing.T, id uint64) *insertGate {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := f.gate(id)
	t.Cleanup(g.open)
	return g
}

func (f *gatedIndexFactory) CreateIndex(config *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
	idx, err := f.inner.CreateIndex(config)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	gated := f.armedNext
	f.armedNext = false
	f.mu.Unlock()
	return &gatedIndex{VectorIndex: idx, f: f, gated: gated}, nil
}

type gatedIndex struct {
	interfaces.VectorIndex
	f     *gatedIndexFactory
	gated bool
}

func (g *gatedIndex) Insert(id uint64, vector []float32) error {
	if g.gated {
		g.f.mu.Lock()
		gate := g.f.gates[id]
		delete(g.f.gates, id)
		g.f.mu.Unlock()
		if gate != nil {
			close(gate.hit)
			<-gate.release
		}
	}
	return g.VectorIndex.Insert(id, vector)
}

// newRebuildService builds the real vector service over a real embedded node
// with the given index factory, and creates the flat namespace ns.
func newRebuildService(t *testing.T, factory interfaces.VectorIndexFactory, ns string) (service.VectorService, *nodeVectorStorage) {
	t.Helper()
	srv := newEmbeddedVectorServer(t)
	storage := newNodeVectorStorage(srv.qrdbNode.Client()).(*nodeVectorStorage)
	svc, err := service.NewVectorService(storage, logger.NewAdapter(srv.logger),
		service.WithVectorIndexFactory(factory),
		service.WithVectorSDKProvider(oneClientProvider{srv.qrdbNode.Client()}))
	require.NoError(t, err)
	ctx := tenantctx.WithSystem(context.Background())
	_, err = svc.CreateNamespace(ctx, &service.CreateNamespaceRequest{Namespace: ns, Dimension: 2, DistanceMetric: "cosine", IndexType: "flat"})
	require.NoError(t, err)
	return svc, storage
}

func upsertRange(t *testing.T, svc service.VectorService, ns string, from, to uint64) {
	t.Helper()
	ctx := tenantctx.WithSystem(context.Background())
	for start := from; start <= to; start += 500 {
		var batch []*service.VectorData
		for id := start; id < start+500 && id <= to; id++ {
			batch = append(batch, &service.VectorData{ID: id, Vector: []float32{float32(id), 1}})
		}
		_, err := svc.BatchUpsert(ctx, &service.BatchUpsertRequest{Namespace: ns, Vectors: batch})
		require.NoError(t, err)
	}
}

func waitGate(t *testing.T, g *insertGate, what string) {
	t.Helper()
	select {
	case <-g.hit:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitRebuild(t *testing.T, svc service.VectorService, jobID string) *service.GetRebuildProgressResponse {
	t.Helper()
	ctx := tenantctx.WithSystem(context.Background())
	deadline := time.Now().Add(60 * time.Second)
	for {
		p, err := svc.GetRebuildProgress(ctx, &service.GetRebuildProgressRequest{JobID: jobID})
		require.NoError(t, err)
		if p.Status == "completed" || p.Status == "failed" {
			return p
		}
		require.True(t, time.Now().Before(deadline), "rebuild did not finish, status %q", p.Status)
		time.Sleep(20 * time.Millisecond)
	}
}

func indexCount(t *testing.T, svc service.VectorService, ns string) uint64 {
	t.Helper()
	stats, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &service.GetIndexStatsRequest{Namespace: ns})
	require.NoError(t, err)
	return stats.VectorCount
}

// TestVectorService_RebuildConvergesUnderSustainedWrites: a rebuild
// completes while writes through the service continue, and its index holds
// exactly what storage holds once they stop.
func TestVectorService_RebuildConvergesUnderSustainedWrites(t *testing.T) {
	const ns = "rb-busy"
	svc, storage := newRebuildService(t, NewVectorIndexFactory(), ns)
	ctx := tenantctx.WithSystem(context.Background())
	upsertRange(t, svc, ns, 1, 1500)

	var ops atomic.Int64
	var deleted sync.Map
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for id := uint64(100000); ; id++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := svc.UpsertVector(ctx, &service.UpsertVectorRequest{Namespace: ns, ID: id, Vector: []float32{float32(id), 1}}); err == nil {
				ops.Add(1)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for id := uint64(1); id <= 1500; id++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := svc.DeleteVector(ctx, &service.DeleteVectorRequest{Namespace: ns, ID: id}); err == nil {
				deleted.Store(id, true)
				ops.Add(1)
			}
		}
	}()
	defer func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		wg.Wait()
	}()

	// Let the writers run before the rebuild starts.
	for ops.Load() < 20 {
		time.Sleep(time.Millisecond)
	}
	before := ops.Load()
	_, err := svc.RebuildIndex(ctx, &service.RebuildIndexRequest{Namespace: ns})
	after := ops.Load()
	close(stop)
	wg.Wait()
	require.NoError(t, err, "a rebuild must complete under sustained writes")
	assert.GreaterOrEqual(t, after-before, int64(50), "the writes must overlap the rebuild")

	all, err := storage.ScanAllVectors(ctx, ns, nil)
	require.NoError(t, err)
	assert.Equal(t, uint64(len(all)), indexCount(t, svc, ns))

	checked := 0
	for id := uint64(1); id <= 1500 && checked < 20; id++ {
		if _, ok := deleted.Load(id); !ok {
			continue
		}
		checked++
		res, err := svc.SearchSimilar(ctx, &service.SearchSimilarRequest{Namespace: ns, QueryVector: []float32{float32(id), 1}, K: 1})
		require.NoError(t, err)
		for _, r := range res.Results {
			assert.NotEqual(t, id, r.ID, "deleted vector %d is still in the index", id)
		}
	}
	assert.Equal(t, 20, checked)
}

// TestVectorService_RebuildAfterNamespaceDeleteDoesNotPublish: a rebuild
// that ends after its namespace was deleted fails and publishes nothing, so
// a namespace re-created under the name starts empty.
func TestVectorService_RebuildAfterNamespaceDeleteDoesNotPublish(t *testing.T) {
	const ns = "rb-deleted"
	factory := newGatedIndexFactory()
	svc, _ := newRebuildService(t, factory, ns)
	ctx := tenantctx.WithSystem(context.Background())
	upsertRange(t, svc, ns, 1, 50)

	g := factory.armNext(t, 1)
	resp, err := svc.RebuildIndex(ctx, &service.RebuildIndexRequest{Namespace: ns, Async: true})
	require.NoError(t, err)
	waitGate(t, g, "the rebuild's insert of ID 1")
	_, err = svc.DeleteNamespace(ctx, &service.DeleteNamespaceRequest{Namespace: ns})
	require.NoError(t, err)
	g.open()

	p := waitRebuild(t, svc, resp.JobID)
	assert.Equal(t, "failed", p.Status)

	_, err = svc.CreateNamespace(ctx, &service.CreateNamespaceRequest{Namespace: ns, Dimension: 2, DistanceMetric: "cosine", IndexType: "flat"})
	require.NoError(t, err)
	_, err = svc.UpsertVector(ctx, &service.UpsertVectorRequest{Namespace: ns, ID: 100, Vector: []float32{100, 1}})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), indexCount(t, svc, ns))
}

// TestVectorService_RebuildReplayDoesNotBlockReaders: while a rebuild
// replays the writes made during it, readers of the index are not blocked.
func TestVectorService_RebuildReplayDoesNotBlockReaders(t *testing.T) {
	const ns = "rb-replay"
	factory := newGatedIndexFactory()
	svc, _ := newRebuildService(t, factory, ns)
	ctx := tenantctx.WithSystem(context.Background())
	upsertRange(t, svc, ns, 1, 50)

	g1 := factory.armNext(t, 1)
	resp, err := svc.RebuildIndex(ctx, &service.RebuildIndexRequest{Namespace: ns, Async: true})
	require.NoError(t, err)
	waitGate(t, g1, "the rebuild's insert of ID 1")
	for id := uint64(1001); id <= 1300; id++ {
		_, err = svc.UpsertVector(ctx, &service.UpsertVectorRequest{Namespace: ns, ID: id, Vector: []float32{float32(id), 1}})
		require.NoError(t, err)
	}
	g2 := factory.arm(t, 1001)
	g1.open()
	waitGate(t, g2, "the replay's insert of ID 1001")

	statsDone := make(chan error, 1)
	go func() {
		_, err := svc.GetIndexStats(ctx, &service.GetIndexStatsRequest{Namespace: ns})
		statsDone <- err
	}()
	select {
	case err := <-statsDone:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Error("GetIndexStats blocked while the rebuild replayed its log")
	}
	g2.open()

	p := waitRebuild(t, svc, resp.JobID)
	assert.Equal(t, "completed", p.Status)
	assert.Equal(t, uint64(350), indexCount(t, svc, ns))
}
