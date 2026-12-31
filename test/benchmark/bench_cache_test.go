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
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cache"
)

// The cache benchmarks read with eventual consistency, the level at which the
// server answers from its cache. Their hits, misses and evictions are the
// counters of the server.
const (
	cacheValueSize = 1024
	cacheSize      = 1000 // entries, unless the benchmark varies the size
	cacheTTL       = 5 * time.Minute
)

// reportCacheUse reports what the cache of s counted since before.
func reportCacheUse(b *testing.B, s *embeddedServer, before *cache.GetCacheStatsResponse) {
	b.Helper()
	after := s.cacheStats(b)
	hits := after.Hits - before.Hits
	misses := after.Misses - before.Misses
	if hits+misses != uint64(b.N) {
		b.Fatalf("the cache counted %d hits and %d misses for %d reads", hits, misses, b.N)
	}
	b.ReportMetric(float64(hits), "hits")
	b.ReportMetric(float64(misses), "misses")
	b.ReportMetric(float64(hits)/float64(b.N)*100, "hit-rate-%")
}

// BenchmarkCacheHitRate measures the hit rate of a cache of 1000 entries under
// different access patterns, once the pattern has filled the cache.
func BenchmarkCacheHitRate(b *testing.B) {
	const maxKeys = 10000
	s := startEmbeddedServer(b)
	s.setCache(b, cacheSize, cacheTTL)
	s.populate(b, 0, maxKeys, generateTestData(cacheValueSize))

	uniform := func(numKeys int) func(int) uint64 {
		return func(i int) uint64 { return scatter(i, numKeys) }
	}
	// 80% of the reads go to 20% of the keys.
	hotspot := func(numKeys int) func(int) uint64 {
		return func(i int) uint64 {
			if i%100 < 80 {
				return scatter(i, numKeys/5)
			}
			return scatter(i, numKeys)
		}
	}
	// The seed is fixed, so each run reads the same keys.
	zipfian := func(numKeys int) func(int) uint64 {
		zipf := rand.NewZipf(rand.New(rand.NewSource(1)), 1.1, 1, uint64(numKeys-1))
		return func(int) uint64 { return zipf.Uint64() }
	}

	for _, workload := range []struct {
		name string
		key  func(i int) uint64
	}{
		{"HotSpot-100", hotspot(100)},
		{"HotSpot-10000", hotspot(maxKeys)},
		{"Uniform-100", uniform(100)},
		{"Uniform-10000", uniform(maxKeys)},
		{"Zipfian-10000", zipfian(maxKeys)},
	} {
		b.Run(workload.name, func(b *testing.B) {
			const fill = 5 * cacheSize
			s.clearCache(b)
			for i := range fill {
				if _, err := s.getCached(b.Context(), workload.key(i)); err != nil {
					b.Fatalf("fill the cache, read %d: %v", i, err)
				}
			}
			before := s.cacheStats(b)

			b.ResetTimer()
			for i := range b.N {
				if _, err := s.getCached(b.Context(), workload.key(fill+i)); err != nil {
					b.Fatalf("read %d: %v", i, err)
				}
			}
			b.StopTimer()
			reportCacheUse(b, s, before)
		})
	}
}

// BenchmarkCacheEviction measures reads that each load a key into a full cache
// and so evict another one, for various cache sizes.
func BenchmarkCacheEviction(b *testing.B) {
	sizes := []int{100, 500, 1000, 5000}
	numKeys := 2 * sizes[len(sizes)-1]
	s := startEmbeddedServer(b)
	s.populate(b, 0, numKeys, generateTestData(cacheValueSize))

	for _, size := range sizes {
		b.Run(fmt.Sprintf("CacheSize-%d", size), func(b *testing.B) {
			s.setCache(b, size, cacheTTL)
			s.clearCache(b)
			s.warm(b, size)
			before := s.cacheStats(b)

			// The keys are read in turn, so the next key is never in the cache.
			run := runWorkers(b, 1, cacheValueSize, func(_, i int) error {
				_, err := s.getCached(b.Context(), uint64((size+i)%numKeys))
				return err
			})
			run.reportThroughput(b)
			evictions := s.cacheStats(b).Evictions - before.Evictions
			b.ReportMetric(float64(evictions), "evictions")
			b.ReportMetric(float64(evictions)/float64(b.N)*100, "eviction-rate-%")
		})
	}
}

// BenchmarkCacheTTL measures reads of 100 cached keys while their entries
// expire. The keys fit in the cache, so each miss is an expired entry; a run
// that is shorter than the TTL has none.
func BenchmarkCacheTTL(b *testing.B) {
	const numKeys = 100
	s := startEmbeddedServer(b)
	s.populate(b, 0, numKeys, generateTestData(cacheValueSize))

	for _, ttl := range []time.Duration{10 * time.Millisecond, 100 * time.Millisecond, time.Second, cacheTTL} {
		b.Run(fmt.Sprintf("TTL-%s", ttl), func(b *testing.B) {
			s.setCache(b, cacheSize, ttl)
			s.clearCache(b)
			s.warm(b, numKeys)
			before := s.cacheStats(b)

			measureLatency(b, func(i int) error {
				_, err := s.getCached(b.Context(), uint64(i%numKeys))
				return err
			})
			reportCacheUse(b, s, before)
		})
	}
}

// BenchmarkCacheWarmup measures how fast reads fill an empty cache. One
// operation loads 10000 keys.
func BenchmarkCacheWarmup(b *testing.B) {
	const numKeys = 10000
	s := startEmbeddedServer(b)
	s.setCache(b, numKeys, cacheTTL)
	s.populate(b, 0, numKeys, generateTestData(cacheValueSize))

	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		s.clearCache(b)
		b.StartTimer()
		s.warm(b, numKeys)
	}
	b.StopTimer()

	if size := s.cacheStats(b).Size; size != numKeys {
		b.Fatalf("the cache holds %d of %d keys after the warm-up", size, numKeys)
	}
	b.ReportMetric(float64(b.N*numKeys)/b.Elapsed().Seconds(), "keys/sec")
}

// BenchmarkCacheConcurrency measures clients that read cached keys at the same
// time.
func BenchmarkCacheConcurrency(b *testing.B) {
	const numKeys = 100
	s := startEmbeddedServer(b)
	s.setCache(b, cacheSize, cacheTTL)
	s.populate(b, 0, numKeys, generateTestData(cacheValueSize))

	for _, concurrency := range []int{1, 10, 50, 100} {
		b.Run(fmt.Sprintf("Concurrency-%d", concurrency), func(b *testing.B) {
			s.warm(b, numKeys)
			before := s.cacheStats(b)
			run := runWorkers(b, concurrency, cacheValueSize, func(_, i int) error {
				_, err := s.getCached(b.Context(), uint64(i%numKeys))
				return err
			})
			run.reportThroughput(b)
			reportCacheUse(b, s, before)
		})
	}
}

// BenchmarkCacheInvalidation measures what a changed key costs its next
// reader. One operation overwrites a cached key in an atomic batch, which drops
// the key from the cache, and reads the key back, which loads it again.
func BenchmarkCacheInvalidation(b *testing.B) {
	const numKeys = 1000
	s := startEmbeddedServer(b)
	s.setCache(b, cacheSize, cacheTTL)
	testData := generateTestData(cacheValueSize)
	s.populate(b, 0, numKeys, testData)
	s.warm(b, numKeys)
	before := s.cacheStats(b)

	measureLatency(b, func(i int) error {
		id := uint64(i % numKeys)
		if err := s.replace(b.Context(), id, testData); err != nil {
			return err
		}
		_, err := s.getCached(b.Context(), id)
		return err
	})
	if misses := s.cacheStats(b).Misses - before.Misses; misses != uint64(b.N) {
		b.Fatalf("%d of %d writes dropped their key from the cache", misses, b.N)
	}
}
