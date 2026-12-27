# QuicBaaS Performance Testing Suite

This directory contains Go benchmarks and a load test tool for QuicBaaS.

## Directory Structure

```
test/performance/
├── cmd/                # Standalone benchmark tools
│   └── pipelined/      # Pipelined load testing tool
├── internal/           # Shared utilities
│   └── stats.go        # Statistics tracking and reporting
├── quicbaas/           # Go benchmarks
│   └── throughput_test.go
└── README.md           # This file
```

## Running Performance Tests

### Prerequisites

1. **QuicBaaS server running:**
   ```bash
   make run-local
   ```
   The tests connect to gRPC at `localhost:50051`, and `make run-local` starts
   the daemon with `--grpc-port 0`. For these tests, start the daemon it built
   with `--grpc-port 50051`. A test skips when no server answers.

2. **CA certificate:** the tests use TLS 1.3. Set `QUICBAAS_CA_FILE` to the PEM
   file of the CA that issued the server certificate. Without it, only the
   system's certificates are trusted.

The benchmarks and the pipelined tool send no token, and the gRPC server refuses
a KV `Put` or `Get` without one. Against such a server the write benchmarks count
every call as failed and report 0 `req/sec`, and `BenchmarkGetThroughput` and
`BenchmarkMixedWorkload` stop while they write their first data.

### Run All QuicBaaS Performance Tests

```bash
make perf-test
```

### Run Specific Test Suites

**QuicBaaS throughput tests:**
```bash
go test -bench=. -benchtime=30s ./test/performance/...
```

**Run with detailed metrics:**
```bash
go test -bench=. -benchtime=30s -benchmem ./test/performance/...
```

### Run Individual Benchmarks

**Write throughput with 100 workers:**
```bash
go test -bench=BenchmarkPutThroughput/100workers_100b -benchtime=30s ./test/performance/...
```

**Batch writes:**
```bash
go test -bench=BenchmarkBatchPutThroughput -benchtime=30s ./test/performance/...
```

**Mixed workload (50% reads, 50% writes):**
```bash
go test -bench=BenchmarkMixedWorkload/50read_50write -benchtime=30s ./test/performance/...
```

## Benchmark Parameters

### Write Modes

QuicBaaS supports multiple write modes for different performance/durability trade-offs:

- **`sync`**: Wait for quorum commit - Highest durability
- **`wal_durable`**: Wait for local WAL write - Balanced performance/durability
- **`batched`**: Batched async writes - Highest throughput

These benchmarks do not set a write mode.

### Test Configurations

Performance tests vary across multiple dimensions:

- **Workers**: 1, 10, 100
- **Value sizes**: 100B, 1KB, 10KB
- **Batch sizes**: 10, 100, 1000
- **Read consistency**: linearizable, eventual
- **Read/write ratios**: 50/50, 90/10, 10/90

## Interpreting Results

### Metrics Reported

- **req/sec**: Successful requests per second; in `BenchmarkBatchPutThroughput`,
  batches per second in which every write succeeded
- **ms/op**, **ms/batch**: Average latency of the successful ones in milliseconds
- **p99_ms**: 99th percentile latency (`BenchmarkPutThroughput`)

## Standalone Load Testing Tools

### Pipelined Load Test

Each worker sends `--pipeline` concurrent `Put` requests and waits for all of
them before it sends the next group:

```bash
cd test/performance/cmd/pipelined
go run main.go \
  --address localhost:50051 \
  --duration 60s \
  --workers 100 \
  --pipeline 100
```

## Best Practices

1. **Warm-up**: Run benchmarks twice, discard first run to warm up connections
2. **Consistent load**: Use `-benchtime` to ensure consistent test duration
3. **Isolation**: Run benchmarks on idle systems for accurate measurements
4. **Multiple runs**: Run each benchmark 3-5 times and average results
5. **Monitoring**: Check Prometheus metrics during benchmarks for system health

## Troubleshooting

### Server Not Available

```
Error: QuicBaaS server not available
```

**Solution**: Start the QuicBaaS server and see [Prerequisites](#prerequisites):
```bash
make run-local
```

### High Latency

If latencies are much higher than expected:

1. Check server CPU/memory usage
2. Verify no other processes competing for resources
3. Check network latency (use localhost for benchmarks)
4. Review Prometheus metrics for bottlenecks

## Contributing

When adding new performance tests:

1. Use consistent naming: `Benchmark<Operation><Variant>`
2. Report all standard metrics (throughput, latency percentiles)
3. Include test configurations as sub-benchmarks
4. Add to this README

## See Also

- [Monitoring Guide](../../docs/observability/user.md)
