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

package benchmark

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/batch"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cache"
)

const (
	// benchEntityType is the entity type of every key the benchmarks write.
	benchEntityType = "bench"

	// benchTrustDomain is the trust domain of the benchmark server: the first
	// boot refuses to run without one.
	benchTrustDomain = "quicbaas.example.test"

	// populateBatchSize is the number of keys one batch of populate writes.
	populateBatchSize = 100

	// firstNewKey is the first key newKeys gives out. The keys below it are
	// for the benchmarks that call the same keys again and again.
	firstNewKey = 1 << 32

	embeddedReadyTimeout    = 30 * time.Second
	embeddedShutdownTimeout = 30 * time.Second
)

// embeddedServer is a QuicBaaS server in the test process, called through the
// embedded transport of the Go SDK.
type embeddedServer struct {
	client quicbaas.Client
	issued atomic.Uint64
}

// newKeys returns the first of count keys that no earlier call returned.
func (s *embeddedServer) newKeys(count int) uint64 {
	return firstNewKey + s.issued.Add(uint64(count)) - uint64(count)
}

// startEmbeddedServer starts a single-node server on tb.TempDir and returns
// once it accepts a write. The client and the server stop in tb.Cleanup.
func startEmbeddedServer(tb testing.TB) *embeddedServer {
	tb.Helper()

	dir := tb.TempDir()
	cfg := config.EmbeddedConfig()
	cfg.IAM.SPIFFETrustDomain = benchTrustDomain
	cfg.Storage.DataDir = filepath.Join(dir, "data")
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Logging.Level = "error"
	cfg.Server.Embedded = true

	srv, err := server.NewServer(cfg)
	require.NoError(tb, err, "create the embedded server")
	require.NoError(tb, srv.Start(), "start the embedded server")
	tb.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), embeddedShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			tb.Errorf("stop the embedded server: %v", err)
		}
	})

	client, err := quicbaas.NewClient("embedded://local", quicbaas.WithEmbedded(srv.Service()))
	require.NoError(tb, err, "create the embedded client")
	tb.Cleanup(func() {
		if err := client.Close(); err != nil {
			tb.Errorf("close the embedded client: %v", err)
		}
	})

	s := &embeddedServer{client: client}
	require.Eventually(tb, func() bool {
		return s.put(context.Background(), 0, []byte("ready")) == nil
	}, embeddedReadyTimeout, 50*time.Millisecond, "the embedded server accepts no write")
	return s
}

// put stores data under the key id.
func (s *embeddedServer) put(ctx context.Context, id uint64, data []byte) error {
	_, err := s.client.KV().Put(ctx, &service.PutRequest{EntityType: benchEntityType, ID: id, Data: data})
	return err
}

// get reads the key id from the store. A missing key is an error.
func (s *embeddedServer) get(ctx context.Context, id uint64) ([]byte, error) {
	return s.getAt(ctx, id, service.ConsistencyLevelLinearizable)
}

// getCached reads the key id with eventual consistency, the one level at which
// the server answers from its cache. A key the cache lacks comes from the store.
func (s *embeddedServer) getCached(ctx context.Context, id uint64) ([]byte, error) {
	return s.getAt(ctx, id, service.ConsistencyLevelEventual)
}

func (s *embeddedServer) getAt(ctx context.Context, id uint64, level service.ConsistencyLevel) ([]byte, error) {
	resp, err := s.client.KV().Get(ctx, &service.GetRequest{EntityType: benchEntityType, ID: id, Consistency: level})
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// delete removes the key id.
func (s *embeddedServer) delete(ctx context.Context, id uint64) error {
	_, err := s.client.KV().Delete(ctx, &service.DeleteRequest{EntityType: benchEntityType, ID: id})
	return err
}

// putBatch stores data under count keys that start at first, in one call.
func (s *embeddedServer) putBatch(ctx context.Context, first uint64, count int, data []byte) error {
	reqs := make([]*service.PutRequest, count)
	for i := range reqs {
		reqs[i] = &service.PutRequest{EntityType: benchEntityType, ID: first + uint64(i), Data: data}
	}
	_, err := s.client.Batch().Put(ctx, reqs)
	return err
}

// populate stores data under count keys that start at first. It is set-up:
// call it before the timer starts.
func (s *embeddedServer) populate(tb testing.TB, first uint64, count int, data []byte) {
	tb.Helper()
	for done := 0; done < count; done += populateBatchSize {
		size := min(populateBatchSize, count-done)
		require.NoError(tb, s.putBatch(context.Background(), first+uint64(done), size, data), "store the keys after %d", done)
	}
}

// warm reads count keys that start at 0 into the cache. A batch write does not
// add its keys to the cache, so populate alone leaves them out of it.
func (s *embeddedServer) warm(tb testing.TB, count int) {
	tb.Helper()
	for id := range uint64(count) {
		if _, err := s.getCached(context.Background(), id); err != nil {
			tb.Fatalf("read key %d into the cache: %v", id, err)
		}
	}
}

// setCache sets how many entries the cache of the server holds and how long an
// entry added from now on lives.
func (s *embeddedServer) setCache(tb testing.TB, size int, ttl time.Duration) {
	tb.Helper()
	_, err := s.client.Cache().UpdateCacheConfig(context.Background(), &cache.UpdateCacheConfigRequest{L1Size: &size, L1TTL: &ttl})
	require.NoError(tb, err, "set the size and the TTL of the cache")
}

// replace overwrites the key id through an atomic batch, which drops the key
// from the cache of the server. A put would store the new value there.
func (s *embeddedServer) replace(ctx context.Context, id uint64, data []byte) error {
	_, err := s.client.Batch().Execute(ctx, &batch.BatchRequest{Operations: []batch.BatchOperation{
		{Type: batch.OpPut, EntityType: benchEntityType, Key: strconv.FormatUint(id, 10), Value: data},
	}})
	return err
}

// clearCache empties the cache of the server.
func (s *embeddedServer) clearCache(tb testing.TB) {
	tb.Helper()
	_, err := s.client.Cache().ClearCache(context.Background(), &cache.ClearCacheRequest{All: true})
	require.NoError(tb, err, "clear the cache")
}

// cacheStats returns the counters the server keeps of its cache. They count
// from the start of the server.
func (s *embeddedServer) cacheStats(tb testing.TB) *cache.GetCacheStatsResponse {
	tb.Helper()
	stats, err := s.client.Cache().GetCacheStats(context.Background(), &cache.GetCacheStatsRequest{})
	require.NoError(tb, err, "read the cache counters")
	return stats
}

// measureLatency times op b.N times, reports the latencies and returns them.
// A failed call ends the benchmark.
func measureLatency(b *testing.B, op func(i int) error) LatencyStats {
	b.Helper()
	tracker := NewLatencyTracker()
	b.ResetTimer()
	for i := range b.N {
		start := time.Now()
		if err := op(i); err != nil {
			b.Fatalf("operation %d: %v", i, err)
		}
		tracker.Record(time.Since(start))
	}
	b.StopTimer()

	stats := tracker.GetStats()
	reportLatencyStats(b, stats)
	return stats
}

// workersRun is what runWorkers measured.
type workersRun struct {
	throughput ThroughputStats
	latencies  [][]time.Duration // per worker, in the order of its calls
}

func (r workersRun) reportThroughput(b *testing.B) {
	b.Helper()
	reportThroughputStats(b, r.throughput)
}

func (r workersRun) reportLatency(b *testing.B) {
	b.Helper()
	var all []time.Duration
	for _, latencies := range r.latencies {
		all = append(all, latencies...)
	}
	reportLatencyStats(b, calculateLatencyStats(all))
}

// runWorkers times b.N calls of op that workers goroutines share: worker w
// makes the calls w, w+workers, w+2*workers and so on, so a b.N below the
// number of workers still makes b.N calls. opBytes is the size of the values
// one call moves. A failed call ends the benchmark.
func runWorkers(b *testing.B, workers, opBytes int, op func(worker, i int) error) workersRun {
	b.Helper()
	run := workersRun{latencies: make([][]time.Duration, workers)}
	var wg sync.WaitGroup

	b.ResetTimer()
	tracker := NewThroughputTracker()
	for worker := range workers {
		wg.Go(func() {
			latencies := make([]time.Duration, 0, b.N/workers+1)
			for i := worker; i < b.N; i += workers {
				start := time.Now()
				if err := op(worker, i); err != nil {
					b.Errorf("worker %d, operation %d: %v", worker, i, err)
					return
				}
				latencies = append(latencies, time.Since(start))
				tracker.RecordOp(opBytes, true)
			}
			run.latencies[worker] = latencies
		})
	}
	wg.Wait()
	run.throughput = tracker.GetStats()
	b.StopTimer()

	if b.Failed() {
		b.FailNow()
	}
	return run
}

// TestEmbeddedServerServesKeyValueCalls: each call of the helper reaches the
// server, so what one call writes the next one reads.
func TestEmbeddedServerServesKeyValueCalls(t *testing.T) {
	s := startEmbeddedServer(t)
	ctx := context.Background()

	require.NoError(t, s.put(ctx, 1, []byte("first")))
	got, err := s.get(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, []byte("first"), got)

	require.NoError(t, s.put(ctx, 1, []byte("second")))
	got, err = s.get(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, []byte("second"), got, "an update is read back")

	require.NoError(t, s.delete(ctx, 1))
	_, err = s.get(ctx, 1)
	require.Error(t, err, "a deleted key is an error")

	const count = populateBatchSize + 1
	s.populate(t, 0, count, []byte("batch"))
	for _, id := range []uint64{0, populateBatchSize - 1, count - 1} {
		got, err = s.get(ctx, id)
		require.NoError(t, err, "key %d", id)
		require.Equal(t, []byte("batch"), got, "key %d", id)
	}
	_, err = s.get(ctx, count)
	require.Error(t, err, "populate stores no key after the last one")
}

// TestEmbeddedServerCountsCacheReads: a cached read counts as a miss after the
// cache is cleared and as a hit after a write, and a read from the store does
// not count. The cache benchmarks report these counters.
func TestEmbeddedServerCountsCacheReads(t *testing.T) {
	s := startEmbeddedServer(t)
	ctx := context.Background()
	reads := func(read func(context.Context, uint64) ([]byte, error)) (hits, misses uint64) {
		t.Helper()
		before := s.cacheStats(t)
		got, err := read(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, []byte("value"), got)
		after := s.cacheStats(t)
		return after.Hits - before.Hits, after.Misses - before.Misses
	}

	require.NoError(t, s.put(ctx, 1, []byte("value")))
	hits, misses := reads(s.getCached)
	require.Equal(t, []uint64{1, 0}, []uint64{hits, misses}, "a cached read after a write")

	hits, misses = reads(s.get)
	require.Equal(t, []uint64{0, 0}, []uint64{hits, misses}, "a read from the store")

	require.NoError(t, s.replace(ctx, 1, []byte("value")))
	hits, misses = reads(s.getCached)
	require.Equal(t, []uint64{0, 1}, []uint64{hits, misses}, "a cached read after an atomic batch")

	s.clearCache(t)
	hits, misses = reads(s.getCached)
	require.Equal(t, []uint64{0, 1}, []uint64{hits, misses}, "a cached read after the cache is cleared")
}

// TestEmbeddedServerAppliesTheCacheSettings: the size and the TTL that
// setCache sets govern the running cache, so a benchmark that varies them
// measures the values it names.
func TestEmbeddedServerAppliesTheCacheSettings(t *testing.T) {
	const size, numKeys = 10, 25
	s := startEmbeddedServer(t)
	s.populate(t, 0, numKeys, []byte("value"))
	s.clearCache(t)

	s.setCache(t, size, time.Minute)
	before := s.cacheStats(t)
	s.warm(t, numKeys)
	after := s.cacheStats(t)
	require.EqualValues(t, size, after.MaxSize)
	require.EqualValues(t, size, after.Size)
	require.EqualValues(t, numKeys-size, after.Evictions-before.Evictions, "a full cache evicts one entry for each new one")

	s.setCache(t, size, time.Nanosecond)
	s.clearCache(t)
	s.warm(t, 1)
	before = s.cacheStats(t)
	s.warm(t, 1)
	require.EqualValues(t, 1, s.cacheStats(t).Misses-before.Misses, "an expired entry is a miss")
}

// TestEmbeddedServerNewKeysAreNotReused: a benchmark that needs keys nobody
// wrote gets others on each run.
func TestEmbeddedServerNewKeysAreNotReused(t *testing.T) {
	s := &embeddedServer{}
	first := s.newKeys(3)
	require.EqualValues(t, firstNewKey, first)
	require.Equal(t, first+3, s.newKeys(1))
	require.Equal(t, first+4, s.newKeys(1))
}

// TestBenchmarksCallTheServer: a benchmark that times an empty loop still
// prints a latency, so the files that measure the server may neither leave a
// call to be written nor use the stub, which has no operation to call.
func TestBenchmarksCallTheServer(t *testing.T) {
	for _, name := range []string{
		"bench_single_key_test.go",
		"bench_concurrent_test.go",
		"bench_cache_test.go",
	} {
		t.Run(name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments)
			require.NoError(t, err)
			for _, group := range file.Comments {
				require.False(t, strings.Contains(group.Text(), "TODO"), "a call is missing: %s", group.Text())
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if ident, ok := n.(*ast.Ident); ok {
					require.NotEqual(t, "setupBenchmarkServer", ident.Name, "the stub serves no operation")
				}
				return true
			})
		})
	}
}
