# QuicBaaS Performance Benchmark Suite

Go benchmarks for QuicBaaS operations. What a result describes depends on the
file:

- `bench_single_key_test.go`, `bench_cache_test.go` and
  `bench_concurrent_test.go` start a single-node server in the test process, on
  a temporary directory, and call it through the embedded transport of the Go
  SDK (`embedded_test.go`). The results include the SDK, the service and the
  store. They include no network, no TLS and no replication.
- `bench_batch_test.go`, `bench_throughput_test.go` and
  `bench_transactions_test.go` call an in-memory stub with a fixed delay
  (`setupBenchmarkServer` in `helpers.go`). Their results do not describe a
  server.
- The cache comparison and the gRPC benchmarks need a running server.

## Quick Start

### Run All Benchmarks
```bash
go test -bench=. -benchmem -run='^$' ./test/benchmark/
```

### Run Specific Benchmark
```bash
go test -bench=BenchmarkReadLatency -benchmem -benchtime=10s ./test/benchmark/
```

### Run with CPU Profiling
```bash
go test -bench=. -benchmem -cpuprofile=cpu.prof ./test/benchmark/
go tool pprof cpu.prof
```

### Run with Memory Profiling
```bash
go test -bench=. -benchmem -memprofile=mem.prof ./test/benchmark/
go tool pprof mem.prof
```

## Benchmark Files

Without a build tag:

| File | Benchmarks |
|---|---|
| `bench_single_key_test.go` | `BenchmarkReadLatency`, `BenchmarkReadLatencyConsistency`, `BenchmarkWriteLatency`, `BenchmarkDeleteLatency`, `BenchmarkUpdateLatency`, `BenchmarkColdCacheRead`, `BenchmarkWarmCacheRead` |
| `bench_throughput_test.go` | `BenchmarkSequentialReads`, `BenchmarkSequentialWrites`, `BenchmarkMixedWorkload`, `BenchmarkSustainedThroughput`, `BenchmarkBurstThroughput` and others |
| `bench_batch_test.go` | `BenchmarkBatchWrite`, `BenchmarkBatchRead`, `BenchmarkBatchDelete`, `BenchmarkOptimalBatchSize`, `BenchmarkBatchVsSingle` and others |
| `bench_transactions_test.go` | `BenchmarkTransactionLatency`, `BenchmarkTransactionConflicts`, `BenchmarkTransactionThroughput` and others |
| `bench_cache_test.go` | `BenchmarkCacheHitRate`, `BenchmarkCacheEviction`, `BenchmarkCacheTTL`, `BenchmarkCacheWarmup`, `BenchmarkCacheConcurrency`, `BenchmarkCacheInvalidation` |
| `bench_concurrent_test.go` | `BenchmarkConcurrentReads`, `BenchmarkConcurrentWrites`, `BenchmarkConcurrentMixed`, `BenchmarkScalability`, `BenchmarkContentionLevels`, `BenchmarkLockContention`, `BenchmarkParallelism`, `BenchmarkConcurrentBatch`, `BenchmarkFairness` |
| `bench_vector_test.go` | `BenchmarkDistanceMetrics`. All the others, such as `BenchmarkVectorUpsert` and `BenchmarkVectorSearch`, skip: they need a vector state machine |
| `observability_bench_test.go` | `BenchmarkMetricsCollection`, `BenchmarkTracingOverhead`, `BenchmarkCachePerformance` and others |

With a build tag:

| File | Tag | Benchmarks |
|---|---|---|
| `cache_vs_redis_test.go` | `benchmark` | `BenchmarkCache_*`, see below |
| `grpc_bench_test.go` | `integration` | `BenchmarkPut_GRPC`, `BenchmarkGet_GRPC` |

## Embedded Server Benchmarks

- Keys and values are stored before the timer starts. A failed call ends the
  benchmark.
- The server answers a read from its cache only at the eventual consistency
  level. The cache benchmarks, `BenchmarkColdCacheRead`,
  `BenchmarkWarmCacheRead` and the `Eventual` part of
  `BenchmarkReadLatencyConsistency` read at that level. All other reads are
  linearizable and go to the store.
- Hits, misses and evictions are the counters of the server. In
  `BenchmarkCacheTTL` each miss is an expired entry, so a run that is shorter
  than the TTL has no misses.
- One operation of `BenchmarkConcurrentBatch` is a batch of 100 keys, and one
  of `BenchmarkCacheWarmup` loads 10000 keys.
- The clients of a concurrent benchmark share the operations of the run. With
  fewer operations than clients, as with `-benchtime=1x`, some clients have
  nothing to do and the result says nothing about concurrency.

## Cache Benchmarks

`cache_vs_redis_test.go` runs the same set, get and delete operations against
QuicBaaS and against Redis. On QuicBaaS they are key-value calls of the Go SDK
(`KV().Put`, `KV().Get`, `KV().Delete`), without the TTL that Redis gets. The
backends are a standalone Redis, a Redis Cluster and QuicBaaS with stale and
with consistent reads. The `Sync`, `Async` and `Batch` part of a QuicBaaS
backend name has no effect: the client does not pass it on.

### Running Cache Benchmarks

```bash
# All cache benchmarks
go test -tags benchmark -run='^$' -bench=BenchmarkCache_ -benchmem ./test/benchmark/

# One key
go test -tags benchmark -run='^$' -bench=BenchmarkCache_SingleGet -benchmem ./test/benchmark/

# Batches
go test -tags benchmark -run='^$' -bench=BenchmarkCache_BatchGet -benchmem ./test/benchmark/

# Concurrent reads
go test -tags benchmark -run='^$' -bench=BenchmarkCache_ConcurrentGets -benchmem ./test/benchmark/

# Stale and consistent reads
go test -tags benchmark -run='^$' -bench=BenchmarkCache_ReadModeComparison -benchmem ./test/benchmark/

# Latency percentiles
go test -tags benchmark -run='^$' -bench=BenchmarkCache_LatencyPercentiles -benchmem ./test/benchmark/

# Throughput
go test -tags benchmark -run='^$' -bench=BenchmarkCache_Throughput -benchmem ./test/benchmark/
```

The file also has `BenchmarkCache_SingleSet`, `BenchmarkCache_SingleDelete`,
`BenchmarkCache_SingleSetGet`, `BenchmarkCache_BatchSet`,
`BenchmarkCache_BatchMixed`, `BenchmarkCache_ConcurrentSets`,
`BenchmarkCache_ConcurrentMixed`, `BenchmarkCache_ValueSizes` and
`BenchmarkCache_ReadModeThroughput`.

### Prerequisites

The addresses are fixed in `cache_vs_redis_test.go`:

| Server | Address |
|---|---|
| QuicBaaS gRPC, standalone or a cluster node | `localhost:50051` |
| Redis | `localhost:6379` |
| Redis Cluster | `localhost:7001`, `localhost:7002`, `localhost:7003` |

A cache benchmark skips when its server is absent. The Redis benchmarks run
`FLUSHDB` on the server at these addresses, before and after each run.

The benchmarks send no credentials, so a server that requires them refuses the
key-value calls and the benchmark fails.

The QuicBaaS client uses TLS 1.3. Set `QUICBAAS_CA_FILE` to the PEM file of the
CA that issued the server certificate. Without it, only the system's
certificates are trusted.

`grpc_bench_test.go` reads the address from `QUICBAAS_NODE1_GRPC`, then
`QUICBAAS_NODE1`, then uses `localhost:50051`. It fails when the server is
absent.

To start Redis:
```bash
docker run -d --name redis-bench -p 6379:6379 redis:7-alpine
```

## Comparing Results

### Generate Baseline
```bash
go test -bench=. -benchmem ./test/benchmark/ > baseline.txt
```

### Run Comparison
```bash
go test -bench=. -benchmem ./test/benchmark/ > new.txt
go install golang.org/x/perf/cmd/benchstat@latest
benchstat baseline.txt new.txt
```

## CI/CD Integration

### GitHub Actions
An example step. It needs `benchstat` and a stored `baseline.txt`:
```yaml
- name: Run Benchmarks
  run: |
    go test -bench=. -benchmem -benchtime=5s ./test/benchmark/ | tee bench.txt

- name: Compare with Baseline
  run: |
    benchstat baseline.txt bench.txt
```

### Performance Regression Detection
No benchmark fails because it is slow: a missed target is only logged as a
`WARNING`. To find a regression, compare the results with a baseline.

## Interpreting Results

### Benchmark Output Format
```
BenchmarkReadLatency-8    50000    25000 ns/op    1024 B/op    10 allocs/op
```

- `BenchmarkReadLatency-8` - Test name with GOMAXPROCS
- `50000` - Number of iterations
- `25000 ns/op` - Average time per operation (nanoseconds)
- `1024 B/op` - Bytes allocated per operation
- `10 allocs/op` - Allocations per operation

### Custom Metrics
Many benchmarks report additional metrics:
- `p50-µs` - 50th percentile latency
- `p95-µs` - 95th percentile latency
- `p99-µs` - 99th percentile latency
- `ops/sec` - Operations per second
- `hit-rate-%` - Cache hit rate percentage
- `eviction-rate-%` - Evictions per 100 reads
- `scale-factor` - Throughput compared with one client
- `fairness-cv` - Coefficient of variation of the clients' P99 latencies; 0
  means that all clients see the same P99

## Best Practices

1. **Run on dedicated hardware** - Minimize interference from other processes
2. **Run multiple times** - Results can vary, average multiple runs
3. **Use appropriate benchtime** - Longer runs provide more stable results
4. **Profile before optimizing** - Use CPU/memory profiles to identify bottlenecks
5. **Compare apples to apples** - Use same hardware and configuration for comparisons
6. **Monitor system resources** - CPU, memory, disk I/O during benchmarks

## Troubleshooting

### Benchmarks timeout
Increase timeout:
```bash
go test -bench=. -timeout=30m ./test/benchmark/
```

### High variance in results
Run longer:
```bash
go test -bench=. -benchtime=30s ./test/benchmark/
```

### Out of memory
Reduce batch sizes or use smaller datasets.

## Contributing

When adding new benchmarks:
1. Follow the existing naming convention: `Benchmark<Feature><Test>`
2. Use `b.ResetTimer()` to exclude setup time
3. Report custom metrics with `b.ReportMetric()`
4. Clean up resources in `defer` statements

## License

`AGPL-3.0-only` (version 3 only), or a commercial license. See [LICENSE](../../LICENSE).
