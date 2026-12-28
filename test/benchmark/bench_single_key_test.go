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
	"fmt"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Performance targets for single-key operations.
const (
	targetReadP99   = 10 * time.Millisecond
	targetWriteP99  = 25 * time.Millisecond
	targetDeleteP99 = 15 * time.Millisecond
)

// singleKeyValueSizes are the value sizes, in bytes, of the read and write
// latency benchmarks.
var singleKeyValueSizes = []int{64, 256, 1024, 4096, 16384}

// BenchmarkReadLatency measures a read from the store with various value sizes.
func BenchmarkReadLatency(b *testing.B) {
	s := startEmbeddedServer(b)
	for _, size := range singleKeyValueSizes {
		b.Run(fmt.Sprintf("ValueSize-%d", size), func(b *testing.B) {
			benchmarkReadLatency(b, s, size)
		})
	}
}

func benchmarkReadLatency(b *testing.B, s *embeddedServer, valueSize int) {
	const numKeys = 1000
	s.populate(b, 0, numKeys, generateTestData(valueSize))

	b.ReportAllocs()
	stats := measureLatency(b, func(i int) error {
		_, err := s.get(b.Context(), uint64(i%numKeys))
		return err
	})
	assertPerformanceTarget(b, stats.P99, targetReadP99, "Read P99")
	measureMemory(b)
}

// BenchmarkReadLatencyConsistency measures the two ways the server reads a
// key: a linearizable read goes to the store, an eventual read of a key that
// was just written comes from the cache.
func BenchmarkReadLatencyConsistency(b *testing.B) {
	s := startEmbeddedServer(b)
	for _, level := range []struct {
		name  string
		value service.ConsistencyLevel
	}{
		{"Linearizable", service.ConsistencyLevelLinearizable},
		{"Eventual", service.ConsistencyLevelEventual},
	} {
		b.Run(level.name, func(b *testing.B) {
			const numKeys = 100
			s.populate(b, 0, numKeys, generateTestData(1024))
			measureLatency(b, func(i int) error {
				_, err := s.getAt(b.Context(), uint64(i%numKeys), level.value)
				return err
			})
		})
	}
}

// BenchmarkWriteLatency measures the write of a new key with various value sizes.
func BenchmarkWriteLatency(b *testing.B) {
	s := startEmbeddedServer(b)
	for _, size := range singleKeyValueSizes {
		b.Run(fmt.Sprintf("ValueSize-%d", size), func(b *testing.B) {
			benchmarkWriteLatency(b, s, size)
		})
	}
}

func benchmarkWriteLatency(b *testing.B, s *embeddedServer, valueSize int) {
	testData := generateTestData(valueSize)
	first := s.newKeys(b.N)

	b.ReportAllocs()
	stats := measureLatency(b, func(i int) error {
		return s.put(b.Context(), first+uint64(i), testData)
	})
	assertPerformanceTarget(b, stats.P99, targetWriteP99, "Write P99")
	measureMemory(b)
}

// BenchmarkDeleteLatency measures the delete of a key that exists.
func BenchmarkDeleteLatency(b *testing.B) {
	s := startEmbeddedServer(b)
	first := s.newKeys(b.N)
	s.populate(b, first, b.N, generateTestData(1024))

	b.ReportAllocs()
	stats := measureLatency(b, func(i int) error {
		return s.delete(b.Context(), first+uint64(i))
	})
	assertPerformanceTarget(b, stats.P99, targetDeleteP99, "Delete P99")
	measureMemory(b)
}

// BenchmarkUpdateLatency measures the overwrite of a key that exists.
func BenchmarkUpdateLatency(b *testing.B) {
	const numKeys = 1000
	s := startEmbeddedServer(b)
	testData := generateTestData(1024)
	s.populate(b, 0, numKeys, testData)

	measureLatency(b, func(i int) error {
		return s.put(b.Context(), uint64(i%numKeys), testData)
	})
}

// BenchmarkColdCacheRead measures an eventual read of a key the cache lacks:
// the lookup in the cache and then the read from the store.
func BenchmarkColdCacheRead(b *testing.B) {
	s := startEmbeddedServer(b)

	// The keys are read in turn and are more than the cache holds, so a key
	// has left the cache again before its next read.
	numKeys := 2 * int(s.cacheStats(b).MaxSize)
	s.populate(b, 0, numKeys, generateTestData(1024))
	s.clearCache(b)
	before := s.cacheStats(b)

	measureLatency(b, func(i int) error {
		_, err := s.getCached(b.Context(), uint64(i%numKeys))
		return err
	})
	if hits := s.cacheStats(b).Hits - before.Hits; hits != 0 {
		b.Fatalf("%d of %d reads came from the cache", hits, b.N)
	}
}

// BenchmarkWarmCacheRead measures an eventual read of a key the cache holds.
func BenchmarkWarmCacheRead(b *testing.B) {
	const numKeys = 100 // fits in the cache
	s := startEmbeddedServer(b)
	s.populate(b, 0, numKeys, generateTestData(1024))
	for id := range uint64(numKeys) {
		if _, err := s.getCached(context.Background(), id); err != nil {
			b.Fatalf("warm the cache with key %d: %v", id, err)
		}
	}
	before := s.cacheStats(b)

	measureLatency(b, func(i int) error {
		_, err := s.getCached(b.Context(), uint64(i%numKeys))
		return err
	})
	if misses := s.cacheStats(b).Misses - before.Misses; misses != 0 {
		b.Fatalf("%d of %d reads did not come from the cache", misses, b.N)
	}
}
