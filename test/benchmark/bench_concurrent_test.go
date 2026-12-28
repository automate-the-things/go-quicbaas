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
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// concurrentValueSize is the size, in bytes, of each value of the concurrent
// benchmarks.
const concurrentValueSize = 1024

// BenchmarkConcurrentReads measures read scalability with multiple clients.
func BenchmarkConcurrentReads(b *testing.B) {
	const numKeys = 10000
	s := startEmbeddedServer(b)
	s.populate(b, 0, numKeys, generateTestData(concurrentValueSize))

	for _, concurrency := range []int{1, 10, 50, 100, 500, 1000} {
		b.Run(fmt.Sprintf("Clients-%d", concurrency), func(b *testing.B) {
			run := runWorkers(b, concurrency, concurrentValueSize, func(_, i int) error {
				_, err := s.get(b.Context(), uint64(i%numKeys))
				return err
			})
			run.reportThroughput(b)
			run.reportLatency(b)
			b.ReportMetric(float64(concurrency), "concurrency")
		})
	}
}

// BenchmarkConcurrentWrites measures write scalability with multiple clients.
// Each write stores a new key.
func BenchmarkConcurrentWrites(b *testing.B) {
	s := startEmbeddedServer(b)
	testData := generateTestData(concurrentValueSize)

	for _, concurrency := range []int{1, 10, 50, 100, 500} {
		b.Run(fmt.Sprintf("Clients-%d", concurrency), func(b *testing.B) {
			first := s.newKeys(b.N)
			run := runWorkers(b, concurrency, concurrentValueSize, func(_, i int) error {
				return s.put(b.Context(), first+uint64(i), testData)
			})
			run.reportThroughput(b)
			run.reportLatency(b)
			b.ReportMetric(float64(concurrency), "concurrency")
		})
	}
}

// BenchmarkConcurrentMixed measures reads and writes at the same time.
func BenchmarkConcurrentMixed(b *testing.B) {
	const numKeys = 10000
	s := startEmbeddedServer(b)
	testData := generateTestData(concurrentValueSize)
	s.populate(b, 0, numKeys, testData)

	for _, config := range []struct {
		concurrency int
		readPct     int
	}{
		{10, 70},
		{50, 70},
		{100, 70},
		{10, 90},
		{50, 90},
		{100, 90},
	} {
		b.Run(fmt.Sprintf("C%d-R%d", config.concurrency, config.readPct), func(b *testing.B) {
			first := s.newKeys(b.N)
			run := runWorkers(b, config.concurrency, concurrentValueSize, func(worker, i int) error {
				// The workers start at different points of the pattern, so
				// reads and writes overlap from the start.
				if (worker*37+i/config.concurrency)%100 < config.readPct {
					_, err := s.get(b.Context(), uint64(i%numKeys))
					return err
				}
				return s.put(b.Context(), first+uint64(i), testData)
			})
			run.reportThroughput(b)
			b.ReportMetric(float64(config.concurrency), "concurrency")
		})
	}
}

// BenchmarkScalability measures how the read throughput grows with the number
// of clients. The scale factor and the efficiency compare a client count with
// one client, so they are reported only when the run includes C1.
func BenchmarkScalability(b *testing.B) {
	const numKeys = 10000
	s := startEmbeddedServer(b)
	s.populate(b, 0, numKeys, generateTestData(concurrentValueSize))

	baselineOps := 0.0
	for _, concurrency := range []int{1, 2, 4, 8, 16, 32, 64, 128} {
		b.Run(fmt.Sprintf("C%d", concurrency), func(b *testing.B) {
			run := runWorkers(b, concurrency, concurrentValueSize, func(_, i int) error {
				_, err := s.get(b.Context(), uint64(i%numKeys))
				return err
			})
			run.reportThroughput(b)

			if concurrency == 1 {
				baselineOps = run.throughput.OpsPerSec
			}
			if baselineOps > 0 {
				scaleFactor := run.throughput.OpsPerSec / baselineOps
				b.ReportMetric(scaleFactor, "scale-factor")
				b.ReportMetric(scaleFactor/float64(concurrency)*100, "efficiency-%")
			}
		})
	}
}

// BenchmarkContentionLevels measures 100 clients that overwrite keys of a key
// space that gets smaller: the fewer keys, the more writes of the same key
// overlap.
func BenchmarkContentionLevels(b *testing.B) {
	const (
		concurrency = 100
		maxKeySpace = 100000
	)
	s := startEmbeddedServer(b)
	testData := generateTestData(concurrentValueSize)
	s.populate(b, 0, maxKeySpace, testData)

	for _, level := range []struct {
		name     string
		keySpace int
	}{
		{"NoContention", maxKeySpace},
		{"LowContention", 10000},
		{"MediumContention", 1000},
		{"HighContention", 100},
		{"ExtremeContention", 10},
	} {
		b.Run(level.name, func(b *testing.B) {
			run := runWorkers(b, concurrency, concurrentValueSize, func(_, i int) error {
				return s.put(b.Context(), scatter(i, level.keySpace), testData)
			})
			run.reportThroughput(b)
			run.reportLatency(b)
			b.ReportMetric(float64(level.keySpace), "key-space")
		})
	}
}

// BenchmarkLockContention measures clients that all overwrite the same key at
// the same time and move on to the next of ten keys together.
func BenchmarkLockContention(b *testing.B) {
	const numKeys = 10
	s := startEmbeddedServer(b)
	testData := generateTestData(concurrentValueSize)
	s.populate(b, 0, numKeys, testData)

	for _, concurrency := range []int{1, 10, 50, 100} {
		b.Run(fmt.Sprintf("C%d", concurrency), func(b *testing.B) {
			run := runWorkers(b, concurrency, concurrentValueSize, func(_, i int) error {
				return s.put(b.Context(), uint64(i/concurrency%numKeys), testData)
			})
			run.reportLatency(b)
		})
	}
}

// BenchmarkParallelism measures reads from GOMAXPROCS goroutines.
func BenchmarkParallelism(b *testing.B) {
	const numKeys = 10000
	s := startEmbeddedServer(b)
	s.populate(b, 0, numKeys, generateTestData(concurrentValueSize))

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for i := 0; pb.Next(); i++ {
			if _, err := s.get(b.Context(), uint64(i%numKeys)); err != nil {
				b.Errorf("read %d: %v", i, err)
				return
			}
		}
	})
}

// BenchmarkConcurrentBatch measures 50 clients that each write batches of 100
// new keys. One operation is one batch.
func BenchmarkConcurrentBatch(b *testing.B) {
	const (
		concurrency = 50
		batchSize   = 100
	)
	s := startEmbeddedServer(b)
	testData := generateTestData(concurrentValueSize)
	first := s.newKeys(b.N * batchSize)

	run := runWorkers(b, concurrency, batchSize*concurrentValueSize, func(_, i int) error {
		return s.putBatch(b.Context(), first+uint64(i*batchSize), batchSize, testData)
	})
	run.reportThroughput(b)
	b.ReportMetric(batchSize, "keys/op")
}

// BenchmarkFairness measures whether clients that read at the same time are
// served alike: fairness-cv is the coefficient of variation of their P99
// latencies, and 0 means that all clients see the same P99.
func BenchmarkFairness(b *testing.B) {
	const (
		concurrency = 10
		numKeys     = 1000
	)
	s := startEmbeddedServer(b)
	s.populate(b, 0, numKeys, generateTestData(concurrentValueSize))

	run := runWorkers(b, concurrency, concurrentValueSize, func(_, i int) error {
		_, err := s.get(b.Context(), uint64(i%numKeys))
		return err
	})

	var p99s []time.Duration
	for worker, latencies := range run.latencies {
		if len(latencies) == 0 {
			continue // fewer operations than workers
		}
		stats := calculateLatencyStats(latencies)
		b.Logf("Worker %d: P50=%v, P99=%v", worker, stats.P50, stats.P99)
		p99s = append(p99s, stats.P99)
	}
	b.ReportMetric(coefficientOfVariation(p99s), "fairness-cv")
}

// scatter maps operation i to a key below keySpace that looks chosen at random
// but is the same in each run (the SplitMix64 generator). Workers meet on a key
// by chance, more often the smaller the key space is.
func scatter(i, keySpace int) uint64 {
	z := uint64(i+1) * 0x9E3779B97F4A7C15
	z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
	z = (z ^ z>>27) * 0x94D049BB133111EB
	return (z ^ z>>31) % uint64(keySpace)
}

// coefficientOfVariation returns the standard deviation of values divided by
// their mean, or 0 when there is nothing to compare.
func coefficientOfVariation(values []time.Duration) float64 {
	var sum float64
	for _, v := range values {
		sum += float64(v)
	}
	if sum == 0 {
		return 0
	}
	mean := sum / float64(len(values))
	var squares float64
	for _, v := range values {
		squares += (float64(v) - mean) * (float64(v) - mean)
	}
	return math.Sqrt(squares/float64(len(values))) / mean
}

func TestCoefficientOfVariation(t *testing.T) {
	require.Zero(t, coefficientOfVariation(nil))
	require.Zero(t, coefficientOfVariation([]time.Duration{0, 0}))
	require.Zero(t, coefficientOfVariation([]time.Duration{7, 7, 7}), "equal values do not vary")
	require.InDelta(t, 0.5, coefficientOfVariation([]time.Duration{1, 3}), 1e-9)
}

// TestScatterStaysInTheKeySpace: scatter returns only keys that populate has
// written, and it uses the whole of a small key space.
func TestScatterStaysInTheKeySpace(t *testing.T) {
	for _, keySpace := range []int{10, 100, 1000} {
		seen := map[uint64]bool{}
		for i := range keySpace * 20 {
			id := scatter(i, keySpace)
			require.Less(t, id, uint64(keySpace))
			seen[id] = true
		}
		require.Len(t, seen, keySpace)
	}
}

// TestScatterRepeatsKeysAsChanceDoes: 100 picks out of 100 keys leave about 37
// keys out. A spread that is too even would leave out almost none, and then
// 100 workers on 100 keys would hardly ever meet.
func TestScatterRepeatsKeysAsChanceDoes(t *testing.T) {
	const picks, rounds = 100, 100
	distinct := 0
	for round := range rounds {
		seen := map[uint64]bool{}
		for i := range picks {
			seen[scatter(round*picks+i, picks)] = true
		}
		distinct += len(seen)
	}
	require.InDelta(t, 63.4, float64(distinct)/rounds, 2)
}
